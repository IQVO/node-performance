package scorecard

import (
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/node-performance/internal/domain/shared"
)

// ---- an independent reference of the grading rules (ADR 0002, 0013) ------------------
//
// The model below is written from the documented rules, not from the aggregate's code:
// counts over the observations still in the window, the Grading policy bars, the alert
// table and the FastTierEligibility hysteresis. The aggregate must agree with it after
// every random sequence of RecordObservation / Recompute calls.

func refRate(num, den int, best float64) float64 {
	if den == 0 {
		return best
	}
	return float64(num) / float64(den)
}

// refP95 is the nearest-rank 95th percentile: the smallest rank r with r/n >= 0.95.
func refP95(sorted []int) int {
	for r := 1; r <= len(sorted); r++ {
		if 100*r >= 95*len(sorted) {
			return sorted[r-1]
		}
	}
	return 0
}

func refFreshness(feeds []time.Time) int {
	if len(feeds) < 2 {
		return 0
	}
	sort.Slice(feeds, func(i, j int) bool { return feeds[i].Before(feeds[j]) })
	gaps := make([]int, 0, len(feeds)-1)
	for i := 1; i < len(feeds); i++ {
		gaps = append(gaps, int(feeds[i].Sub(feeds[i-1]).Minutes()))
	}
	sort.Ints(gaps)
	return refP95(gaps)
}

type refCounts struct {
	handovers, onTime, acks, late, rejected, expired, kept, broken int
	feeds                                                          []time.Time
}

func (c *refCounts) add(o Observation) {
	switch o.Kind {
	case KindHandover:
		c.handovers++
		c.onTime += b2i(o.OnTime)
	case KindAckAccepted, KindAckRejected, KindAckExpired:
		c.acks++
		c.late += b2i(o.Late)
		c.rejected += b2i(o.Kind == KindAckRejected)
		c.expired += b2i(o.Kind == KindAckExpired)
	case KindPromiseKept:
		c.kept++
	case KindPromiseBroken:
		c.broken++
	case KindFeedApplied:
		c.feeds = append(c.feeds, o.At)
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func refMetrics(list []Observation) Metrics {
	var c refCounts
	for _, o := range list {
		c.add(o)
	}
	return Metrics{
		OnTimeHandoverRate: refRate(c.onTime, c.handovers, 1), LateAckRate: refRate(c.late, c.acks, 0),
		RejectRate: refRate(c.rejected, c.acks, 0), ExpiryRate: refRate(c.expired, c.acks, 0),
		PromiseKeptRate:         refRate(c.kept, c.kept+c.broken, 1),
		FeedFreshnessP95Minutes: refFreshness(c.feeds), Observations: len(list),
	}
}

// refGrade is the Grading policy: A needs 98/97/1, B 95/94/3, C 90/90/5, otherwise D.
func refGrade(m Metrics) Grade {
	switch {
	case m.OnTimeHandoverRate >= 0.98 && m.PromiseKeptRate >= 0.97 && m.LateAckRate <= 0.01:
		return GradeA
	case m.OnTimeHandoverRate >= 0.95 && m.PromiseKeptRate >= 0.94 && m.LateAckRate <= 0.03:
		return GradeB
	case m.OnTimeHandoverRate >= 0.90 && m.PromiseKeptRate >= 0.90 && m.LateAckRate <= 0.05:
		return GradeC
	}
	return GradeD
}

// refBreaches lists, in table order, the metrics that went from the healthy to the
// unhealthy side of their alert bound.
func refBreaches(prev, next Metrics) []MetricName {
	type row struct {
		name   MetricName
		get    func(Metrics) float64
		bound  float64
		higher bool
	}
	table := []row{
		{MetricOnTimeHandoverRate, func(m Metrics) float64 { return m.OnTimeHandoverRate }, 0.90, true},
		{MetricPromiseKeptRate, func(m Metrics) float64 { return m.PromiseKeptRate }, 0.90, true},
		{MetricLateAckRate, func(m Metrics) float64 { return m.LateAckRate }, 0.05, false},
		{MetricRejectRate, func(m Metrics) float64 { return m.RejectRate }, 0.10, false},
		{MetricExpiryRate, func(m Metrics) float64 { return m.ExpiryRate }, 0.05, false},
		{MetricFeedFreshnessP95, func(m Metrics) float64 { return float64(m.FeedFreshnessP95Minutes) }, 240, false},
	}
	var out []MetricName
	for _, r := range table {
		healthy := func(v float64) bool { return (r.higher && v >= r.bound) || (!r.higher && v <= r.bound) }
		if healthy(r.get(prev)) && !healthy(r.get(next)) {
			out = append(out, r.name)
		}
	}
	return out
}

// refTier is the FastTierEligibility reference: suspended below 0.90, reinstated after
// 0.95 or better on three distinct UTC days in a row; below 0.95 resets the streak.
type refTier struct {
	suspended bool
	streak    int
	day       time.Time
}

func utcMidnight(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// step applies one recompute; flip is 0 (none), 1 (suspended) or 2 (reinstated).
func (r *refTier) step(graded bool, rate float64, now time.Time) (flip int) {
	switch {
	case !graded:
		return 0
	case !r.suspended && rate < 0.90:
		*r = refTier{suspended: true}
		return 1
	case !r.suspended:
		return 0
	case rate < 0.95:
		*r = refTier{suspended: true}
		return 0
	}
	today := utcMidnight(now)
	switch {
	case !today.After(r.day):
		return 0
	case r.streak+1 >= 3:
		*r = refTier{}
		return 2
	}
	*r = refTier{suspended: true, streak: r.streak + 1, day: today}
	return 0
}

// ---- the harness ---------------------------------------------------------------------

type scorecardHarness struct {
	window  Window
	s       *NodeScorecard
	model   map[string]Observation // what the aggregate must hold, by source event id
	clock   time.Time
	seq     int
	version int64
	dirty   bool
	// the last published result
	state   State
	grade   Grade
	metrics Metrics
	tier    refTier
}

func (h *scorecardHarness) drawObservation(t *rapid.T, good bool) Observation {
	kinds := []Kind{KindAckAccepted, KindAckRejected, KindAckExpired, KindHandover, KindPromiseKept, KindPromiseBroken, KindFeedApplied}
	h.seq++
	o := Observation{
		SourceEventID: fmt.Sprintf("evt-%d", h.seq),
		Kind:          rapid.SampledFrom(kinds).Draw(t, "kind"),
		At:            h.clock.Add(time.Duration(rapid.IntRange(-3*24*60, 60).Draw(t, "ageMin"))*time.Minute + time.Duration(rapid.IntRange(0, 999_999_999).Draw(t, "ns"))),
		Late:          rapid.Bool().Draw(t, "late"),
		OnTime:        rapid.Bool().Draw(t, "onTime"),
	}
	if rapid.IntRange(0, 4).Draw(t, "old") == 0 {
		o.At = o.At.Add(-time.Duration(rapid.IntRange(0, 35*24*60).Draw(t, "olderMin")) * time.Minute)
	}
	if good {
		o.Kind = rapid.SampledFrom([]Kind{KindHandover, KindPromiseKept, KindAckAccepted, KindFeedApplied}).Draw(t, "goodKind")
		o.Late, o.OnTime = false, true
	}
	return o
}

// record counts a batch of observations, some of them duplicates or invalid.
func (h *scorecardHarness) record(t *rapid.T) {
	good := rapid.Bool().Draw(t, "good")
	n := rapid.IntRange(1, 30).Draw(t, "n")
	for i := 0; i < n; i++ {
		switch rapid.IntRange(0, 11).Draw(t, "flavour") {
		case 0:
			h.recordDuplicate(t)
		case 1:
			h.recordInvalid(t)
		default:
			h.recordFresh(t, h.drawObservation(t, good))
		}
	}
}

// ratioBatch records handovers at an exact on-time ratio sitting on a policy bar (0.90 or
// 0.95, exactly representable as 9/10 or 19/20) padded with kept promises to reach the
// grading minimum, so the boundary rules are decided by what the aggregate does at the bar.
func (h *scorecardHarness) ratioBatch(t *rapid.T) {
	total := rapid.SampledFrom([]int{10, 20, 40}).Draw(t, "handovers")
	onTime := total * rapid.SampledFrom([]int{90, 95}).Draw(t, "pct") / 100
	for i := 0; i < total; i++ {
		h.seq++
		o := Observation{SourceEventID: fmt.Sprintf("evt-%d", h.seq), Kind: KindHandover, At: h.clock.Add(-time.Duration(i) * time.Minute), OnTime: i < onTime}
		h.recordFresh(t, o)
	}
	for i := total; i < MinObservations; i++ {
		h.seq++
		h.recordFresh(t, Observation{SourceEventID: fmt.Sprintf("evt-%d", h.seq), Kind: KindPromiseKept, At: h.clock.Add(-time.Duration(i) * time.Minute)})
	}
}

func (h *scorecardHarness) recordFresh(t *rapid.T, o Observation) {
	if err := h.s.RecordObservation(o); err != nil {
		t.Fatalf("RecordObservation(%+v) = %v", o, err)
	}
	o.At = shared.Instant(o.At)
	h.model[o.SourceEventID] = o
	h.version++
	h.dirty = true
}

func (h *scorecardHarness) recordDuplicate(t *rapid.T) {
	if len(h.model) == 0 {
		return
	}
	ids := make([]string, 0, len(h.model))
	for id := range h.model {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	dup := h.model[rapid.SampledFrom(ids).Draw(t, "dupOf")]
	dup.At = dup.At.Add(time.Hour) // a different payload under the same id is still a duplicate
	if err := h.s.RecordObservation(dup); !errors.Is(err, ErrDuplicateObservation) {
		t.Fatalf("recording %q twice = %v, want ErrDuplicateObservation", dup.SourceEventID, err)
	}
}

func (h *scorecardHarness) recordInvalid(t *rapid.T) {
	o := h.drawObservation(t, false)
	switch rapid.IntRange(0, 3).Draw(t, "break") {
	case 0:
		o.SourceEventID = ""
	case 1:
		o.Kind = "NOPE"
	case 2:
		o.At = time.Time{}
	default:
		o.SourceEventID = " padded "
	}
	if err := h.s.RecordObservation(o); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("RecordObservation(%+v) = %v, want a validation error", o, err)
	}
}

// recompute advances the clock and checks every outcome of Recompute against the reference.
func (h *scorecardHarness) recompute(t *rapid.T) {
	h.recomputeAfter(t, rapid.IntRange(0, 3).Draw(t, "advance"))
}

// goodDay records a day of on-time handovers and recomputes on the next UTC day: repeated, it
// is what takes a suspended node through the three days of its reinstatement streak.
func (h *scorecardHarness) goodDay(t *rapid.T) {
	for i := 0; i < 60; i++ {
		h.seq++
		h.recordFresh(t, Observation{SourceEventID: fmt.Sprintf("evt-%d", h.seq), Kind: KindHandover, OnTime: true, At: h.clock.Add(-time.Duration(i) * time.Minute)})
	}
	h.recomputeAfter(t, 3)
}

func (h *scorecardHarness) recomputeAfter(t *rapid.T, advance int) {
	switch advance {
	case 0: // the same instant again
	case 1:
		h.clock = h.clock.Add(time.Duration(rapid.IntRange(1, 120).Draw(t, "min")) * time.Minute)
	case 2:
		h.clock = h.clock.Add(time.Duration(rapid.IntRange(1, 15*24*60).Draw(t, "bigMin")) * time.Minute)
	default: // the next UTC day, so a reinstatement streak can build
		h.clock = utcMidnight(h.clock).Add(24*time.Hour + time.Duration(rapid.IntRange(0, 600).Draw(t, "dayMin"))*time.Minute)
	}
	now := shared.Instant(h.clock)
	from := now.Add(-h.window.Duration())
	kept := make([]Observation, 0, len(h.model))
	for id, o := range h.model {
		if o.At.After(from) {
			kept = append(kept, o)
		} else {
			delete(h.model, id)
		}
	}
	want := refMetrics(kept)
	events := h.s.Recompute(h.clock)
	h.version++
	h.dirty = false
	h.checkRecompute(t, events, want, now)
	// A second recompute at the same instant changes nothing and says nothing.
	if again := h.s.Recompute(h.clock); len(again) != 0 {
		t.Fatalf("recomputing twice at %v raised %d events: %+v", now, len(again), again)
	}
	h.version++
	if h.s.Metrics() != want {
		t.Fatalf("second recompute changed the metrics: %+v -> %+v", want, h.s.Metrics())
	}
}

func (h *scorecardHarness) checkRecompute(t *rapid.T, events []shared.Event, want Metrics, now time.Time) {
	if got := h.s.Metrics(); got != want {
		t.Fatalf("metrics = %+v, want %+v", got, want)
	}
	wantState, wantGrade := StateProvisional, Grade("")
	if want.Observations >= MinObservations {
		wantState, wantGrade = StateGraded, refGrade(want)
	}
	if h.s.State() != wantState || h.s.Grade() != wantGrade {
		t.Fatalf("state/grade = %s/%q with %d observations, want %s/%q (%+v)", h.s.State(), h.s.Grade(), want.Observations, wantState, wantGrade, want)
	}
	if !h.s.ComputedAt().Equal(now) {
		t.Fatalf("computedAt = %v, want %v", h.s.ComputedAt(), now)
	}
	if h.s.DueForRecompute(now) {
		t.Fatalf("still due for a recompute right after one at %v", now)
	}
	h.checkEvents(t, events, wantState, wantGrade, want)
	h.state, h.grade, h.metrics = wantState, wantGrade, want
}

// expectedKinds is the event sequence a recompute must raise: the update (unless
// PROVISIONAL stays PROVISIONAL or nothing changed), the breaches between two GRADED
// states, then two tier events on a flip of the 7d scorecard.
func (h *scorecardHarness) checkEvents(t *rapid.T, events []shared.Event, state State, grade Grade, m Metrics) {
	var wantNames []string
	updated := (h.state != StateProvisional || state != StateProvisional) &&
		(h.state != state || h.grade != grade || h.metrics != m)
	if updated {
		wantNames = append(wantNames, "NodeScorecardUpdated")
		if h.state == StateGraded && state == StateGraded {
			for _, name := range refBreaches(h.metrics, m) {
				wantNames = append(wantNames, "NodeThresholdBreached:"+string(name))
			}
		}
	}
	if h.window == Window7d {
		if flip := h.tier.step(state == StateGraded, m.OnTimeHandoverRate, h.clock); flip != 0 {
			wantNames = append(wantNames, fmt.Sprintf("NodeTierEligibilityChanged:SAME_DAY:%t", flip == 2), fmt.Sprintf("NodeTierEligibilityChanged:NEXT_DAY:%t", flip == 2))
		}
	}
	var got []string
	for _, e := range events {
		got = append(got, h.describe(t, e, state, grade, m))
	}
	if fmt.Sprint(got) != fmt.Sprint(wantNames) {
		t.Fatalf("events = %v, want %v (prev %s/%s %+v -> %s/%s %+v)", got, wantNames, h.state, h.grade, h.metrics, state, grade, m)
	}
}

// describe names one event and checks the fields every event of this scorecard carries.
func (h *scorecardHarness) describe(t *rapid.T, e shared.Event, state State, grade Grade, m Metrics) string {
	if e.SubjectID() != h.s.ID() || e.AggregateVersion() != h.s.Version() || !e.OccurredAt().Equal(h.s.ComputedAt()) {
		t.Fatalf("event %T has subject %q version %d at %v, scorecard is %q v%d at %v", e, e.SubjectID(), e.AggregateVersion(), e.OccurredAt(), h.s.ID(), h.s.Version(), h.s.ComputedAt())
	}
	switch ev := e.(type) {
	case NodeScorecardUpdated:
		if ev.State != state || ev.Grade != grade || ev.Metrics != m || ev.Window != h.window {
			t.Fatalf("NodeScorecardUpdated %+v does not carry the result %s/%s %+v", ev, state, grade, m)
		}
		return "NodeScorecardUpdated"
	case NodeThresholdBreached:
		return "NodeThresholdBreached:" + string(ev.Metric)
	case NodeTierEligibilityChanged:
		if ev.Window != Window7d || !ev.ChangedAt.Equal(h.s.ComputedAt()) {
			t.Fatalf("tier event %+v is not a 7d event at the recompute instant", ev)
		}
		return fmt.Sprintf("NodeTierEligibilityChanged:%s:%t", ev.Tier, ev.Eligible)
	}
	t.Fatalf("unexpected event %T", e)
	return ""
}

// check holds after every step.
func (h *scorecardHarness) check(t *rapid.T) {
	s := h.s
	if s.ObservationCount() != len(h.model) {
		t.Fatalf("holds %d observations, model %d", s.ObservationCount(), len(h.model))
	}
	if s.Version() != h.version {
		t.Fatalf("version %d, want %d", s.Version(), h.version)
	}
	switch s.State() {
	case StateGraded:
		if !s.Grade().Valid() || s.Metrics().Observations < MinObservations || s.GradeLabel() != string(s.Grade()) {
			t.Fatalf("GRADED scorecard with grade %q, metrics %+v", s.Grade(), s.Metrics())
		}
	default:
		if s.Grade() != "" || s.GradeLabel() != string(StateProvisional) {
			t.Fatalf("PROVISIONAL scorecard with grade %q (label %q)", s.Grade(), s.GradeLabel())
		}
	}
	if _, err := NewMetrics(s.Metrics()); err != nil {
		t.Fatalf("held metrics are invalid: %v", err)
	}
	if h.dirty && !s.DueForRecompute(h.clock) {
		t.Fatalf("observations were recorded since the last recompute but it is not due")
	}
	h.checkExpiry(t)
	h.checkTier(t)
	h.checkRoundTrip(t)
}

func (h *scorecardHarness) checkExpiry(t *rapid.T) {
	var oldest time.Time
	for _, o := range h.model {
		if oldest.IsZero() || o.At.Before(oldest) {
			oldest = o.At
		}
	}
	got, ok := h.s.ExpiresAt()
	if ok != !oldest.IsZero() || (ok && !got.Equal(oldest.Add(h.window.Duration()))) {
		t.Fatalf("ExpiresAt = %v,%t, oldest observation %v", got, ok, oldest)
	}
	if ok && !h.s.DueForRecompute(got) {
		t.Fatalf("not due at the instant the oldest observation expires (%v)", got)
	}
}

func (h *scorecardHarness) checkTier(t *rapid.T) {
	f := h.s.FastTier()
	if h.window != Window7d {
		if f != (FastTierState{}) {
			t.Fatalf("the %s scorecard holds a fast tier state %+v", h.window, f)
		}
		return
	}
	if f.Suspended != h.tier.suspended || f.Streak != h.tier.streak || !f.StreakDay.Equal(h.tier.day) || f.Eligible() == f.Suspended {
		t.Fatalf("fast tier = %+v, want suspended=%t streak=%d day=%v", f, h.tier.suspended, h.tier.streak, h.tier.day)
	}
}

// checkRoundTrip: the persisted form always restores, and restores to the same persisted form.
func (h *scorecardHarness) checkRoundTrip(t *rapid.T) {
	snap := h.s.Snapshot()
	again, err := Restore(snap)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) = %v", err)
	}
	got := again.Snapshot()
	if len(got.Observations) != len(snap.Observations) {
		t.Fatalf("snapshot holds %d observations, restored %d", len(snap.Observations), len(got.Observations))
	}
	for i := range got.Observations {
		if got.Observations[i] != snap.Observations[i] {
			t.Fatalf("observation %d changed across a restore: %+v -> %+v", i, snap.Observations[i], got.Observations[i])
		}
	}
	snap.Observations, got.Observations = nil, nil
	if a, b := fmt.Sprintf("%+v", snap), fmt.Sprintf("%+v", got); a != b {
		t.Fatalf("snapshot changed across a restore:\n%s\n%s", a, b)
	}
	for i := 1; i < len(snap.Observations); i++ {
		prev, cur := snap.Observations[i-1], snap.Observations[i]
		if cur.At.Before(prev.At) || (cur.At.Equal(prev.At) && cur.SourceEventID < prev.SourceEventID) {
			t.Fatalf("snapshot observations not ordered by instant then id at %d", i)
		}
	}
}

// TestScorecardModelProp drives one scorecard of a random window through random batches of
// observations (fresh, duplicate, invalid) and recomputes at advancing instants, and checks
// every result against the independent reference above.
func TestScorecardModelProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := rapid.SampledFrom(Windows()).Draw(t, "window")
		h := &scorecardHarness{window: w, model: map[string]Observation{}, clock: base, state: StateProvisional, metrics: EmptyMetrics()}
		first := h.drawObservation(t, false)
		first.At = h.clock
		node, err := NewNodeID("node-prop")
		if err != nil {
			t.Fatalf("node id: %v", err)
		}
		h.s, err = Open(node, w, first)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		first.At = shared.Instant(first.At)
		h.model[first.SourceEventID], h.version, h.dirty = first, 1, true
		t.Repeat(map[string]func(*rapid.T){"record": h.record, "ratioBatch": h.ratioBatch, "goodDay": h.goodDay, "recompute": h.recompute, "": h.check})
	})
}
