package scorecard

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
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

// refBreach is one expected NodeThresholdBreached: the metric, its new value and the bound.
type refBreach struct {
	name         MetricName
	value, bound float64
}

func (b refBreach) String() string {
	return fmt.Sprintf("NodeThresholdBreached:%s:%v:%v", b.name, b.value, b.bound)
}

// refBreaches lists, in table order, the metrics that went from the healthy to the
// unhealthy side of their alert bound.
func refBreaches(prev, next Metrics) []refBreach {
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
	var out []refBreach
	for _, r := range table {
		healthy := func(v float64) bool { return (r.higher && v >= r.bound) || (!r.higher && v <= r.bound) }
		if healthy(r.get(prev)) && !healthy(r.get(next)) {
			out = append(out, refBreach{name: r.name, value: r.get(next), bound: r.bound})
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

// scorecardNode is the node of every model run.
const scorecardNode NodeID = "node-prop"

type scorecardHarness struct {
	window  Window
	s       *NodeScorecard
	cov     *modelCoverage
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
	checks  int // invariant checks run so far
}

// sameSnapshot reports whether two persisted forms are identical, field by field (every
// instant is UTC on both sides, so a deep comparison is exact).
func sameSnapshot(a, b Snapshot) bool { return reflect.DeepEqual(a, b) }

// refusalView is what a refused command must leave as it was: the version, the number of
// observations, whether a recompute is due, and the observation held under id.
type refusalView struct {
	version int64
	count   int
	due     bool
	held    Observation
}

func (h *scorecardHarness) refusalView(id string) refusalView {
	v := refusalView{version: h.s.Version(), count: h.s.ObservationCount(), due: h.s.DueForRecompute(h.clock)}
	for _, o := range h.s.Snapshot().Observations {
		if o.SourceEventID == id {
			v.held = o
		}
	}
	return v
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

// badDay records a day of late handovers and late acknowledgements and recomputes: it is
// what moves a GRADED scorecard to D, breaches its alert bounds and suspends the node.
func (h *scorecardHarness) badDay(t *rapid.T) {
	n := rapid.IntRange(5, 20).Draw(t, "badN")
	for i := 0; i < n; i++ {
		h.seq++
		kind := rapid.SampledFrom([]Kind{KindHandover, KindAckAccepted, KindAckExpired, KindAckRejected, KindPromiseBroken}).Draw(t, "badKind")
		h.recordFresh(t, Observation{SourceEventID: fmt.Sprintf("evt-%d", h.seq), Kind: kind, Late: true, At: h.clock.Add(-time.Duration(i) * time.Minute)})
	}
	h.recomputeAfter(t, rapid.IntRange(0, 1).Draw(t, "badAdvance"))
}

// advance runs the next step of the fast-tier lifecycle through the same checked commands:
// a PROVISIONAL scorecard gets a graded day, an eligible GRADED one a bad day (suspension),
// a suspended one a good day (the reinstatement streak). Uniform draws reach a full
// three-day reinstatement in a few runs only; this makes it common at 100 checks.
func (h *scorecardHarness) advance(t *rapid.T) {
	switch {
	case h.state != StateGraded:
		h.ratioBatch(t)
		h.recomputeAfter(t, 1)
	case h.window == Window7d && h.tier.suspended:
		h.goodDay(t)
	case h.window == Window7d:
		h.badDay(t)
	default:
		if rapid.Bool().Draw(t, "goodOrBad") {
			h.goodDay(t)
		} else {
			h.badDay(t)
		}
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
	h.cov.ran("ok:record")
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
	dup.Kind = rapid.SampledFrom([]Kind{dup.Kind, KindPromiseKept, KindHandover}).Draw(t, "dupKind")
	before := h.refusalView(dup.SourceEventID)
	if err := h.s.RecordObservation(dup); !errors.Is(err, ErrDuplicateObservation) {
		t.Fatalf("recording %q twice = %v, want ErrDuplicateObservation", dup.SourceEventID, err)
	}
	if after := h.refusalView(dup.SourceEventID); after != before || after.held != h.model[dup.SourceEventID] {
		t.Fatalf("a refused duplicate changed the scorecard: %+v -> %+v (model %+v)", before, after, h.model[dup.SourceEventID])
	}
	h.cov.ran("refused:duplicate")
}

func (h *scorecardHarness) recordInvalid(t *rapid.T) {
	o := h.drawObservation(t, false)
	switch rapid.IntRange(0, 4).Draw(t, "break") {
	case 0:
		o.SourceEventID = ""
	case 1:
		o.Kind = "NOPE"
	case 2:
		o.At = time.Time{}
	case 3:
		o.SourceEventID = strings.Repeat("e", MaxSourceEventID+1)
	default:
		o.SourceEventID = " padded "
	}
	before := h.refusalView(o.SourceEventID)
	if err := h.s.RecordObservation(o); !errors.Is(err, shared.ErrValidation) {
		t.Fatalf("RecordObservation(%+v) = %v, want a validation error", o, err)
	}
	if after := h.refusalView(o.SourceEventID); after != before || after.held != (Observation{}) {
		t.Fatalf("a refused observation changed the scorecard: %+v -> %+v", before, after)
	}
	h.cov.ran("refused:invalid")
}

// openInvalid: Open refuses a bad node, a bad window or a bad first observation with a
// validation error (never a corrupt-snapshot one) and returns no scorecard.
func (h *scorecardHarness) openInvalid(t *rapid.T) {
	o := h.drawObservation(t, false)
	node, w := scorecardNode, h.window
	switch rapid.IntRange(0, 4).Draw(t, "openBreak") {
	case 0:
		node = "a:b"
	case 1:
		node = ""
	case 2:
		w = "1d"
	case 3:
		o.Kind = "NOPE"
	default:
		o.SourceEventID = ""
	}
	sc, err := Open(node, w, o)
	if !errors.Is(err, shared.ErrValidation) || errors.Is(err, shared.ErrInvalidSnapshot) || sc != nil {
		t.Fatalf("Open(%q, %q, %+v) = %v, %v; want a validation error and no scorecard", node, w, o, sc, err)
	}
	h.cov.ran("refused:open")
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
	dropped := 0
	for id, o := range h.model {
		if o.At.After(from) {
			kept = append(kept, o)
		} else {
			delete(h.model, id)
			dropped++
			h.cov.ran("drop:expired")
		}
	}
	want := refMetrics(kept)
	// Due exactly when something was recorded since the last recompute or left the window.
	if got, wantDue := h.s.DueForRecompute(now), h.dirty || dropped > 0; got != wantDue {
		t.Fatalf("DueForRecompute(%v) = %t, want %t (dirty %t, %d expired)", now, got, wantDue, h.dirty, dropped)
	}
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
	h.cov.ran("ok:recompute")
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
	h.checkEvents(t, events, wantState, wantGrade, want, now)
	h.state, h.grade, h.metrics = wantState, wantGrade, want
}

// expectedEvents is the event sequence a recompute must raise: the update (unless
// PROVISIONAL stays PROVISIONAL or nothing changed), the breaches between two GRADED
// states with their value and bound, then two tier events on a flip of the 7d scorecard.
func (h *scorecardHarness) expectedEvents(state State, grade Grade, m Metrics) []string {
	var want []string
	updated := (h.state != StateProvisional || state != StateProvisional) &&
		(h.state != state || h.grade != grade || h.metrics != m)
	if updated {
		want = append(want, "NodeScorecardUpdated")
		h.cov.ran("event:updated")
		if h.state == StateGraded && state == StateGraded {
			for _, b := range refBreaches(h.metrics, m) {
				want = append(want, b.String())
				h.cov.ran("event:breach")
			}
		}
	}
	if h.window != Window7d {
		return want
	}
	flip := h.tier.step(state == StateGraded, m.OnTimeHandoverRate, h.clock)
	if flip == 0 {
		return want
	}
	threshold, label := 0.90, "event:suspend"
	if flip == 2 {
		threshold, label = 0.95, "event:reinstate"
	}
	h.cov.ran(label)
	for _, tier := range []Tier{TierSameDay, TierNextDay} {
		want = append(want, fmt.Sprintf("NodeTierEligibilityChanged:%s:%t:%v:%v", tier, flip == 2, m.OnTimeHandoverRate, threshold))
	}
	return want
}

func (h *scorecardHarness) checkEvents(t *rapid.T, events []shared.Event, state State, grade Grade, m Metrics, now time.Time) {
	want := h.expectedEvents(state, grade, m)
	var got []string
	for _, e := range events {
		got = append(got, h.describe(t, e, state, grade, m, now))
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v (prev %s/%s %+v -> %s/%s %+v)", got, want, h.state, h.grade, h.metrics, state, grade, m)
	}
}

// describe names one event with its payload values and checks the fields every event of
// this scorecard carries against the model (node, window, version, instant).
func (h *scorecardHarness) describe(t *rapid.T, e shared.Event, state State, grade Grade, m Metrics, now time.Time) string {
	wantID := ScorecardID(scorecardNode, h.window)
	if e.SubjectID() != wantID || e.AggregateVersion() != h.version || !e.OccurredAt().Equal(now) {
		t.Fatalf("event %T has subject %q version %d at %v, want %q v%d at %v", e, e.SubjectID(), e.AggregateVersion(), e.OccurredAt(), wantID, h.version, now)
	}
	switch ev := e.(type) {
	case NodeScorecardUpdated:
		want := NodeScorecardUpdated{Header: shared.Header{Version: h.version, At: now}, NodeID: scorecardNode, Window: h.window, State: state, Grade: grade, Metrics: m, ComputedAt: now}
		if ev != want {
			t.Fatalf("NodeScorecardUpdated = %+v, want %+v", ev, want)
		}
		return "NodeScorecardUpdated"
	case NodeThresholdBreached:
		if ev.NodeID != scorecardNode || ev.Window != h.window {
			t.Fatalf("breach %+v names another scorecard", ev)
		}
		return refBreach{name: ev.Metric, value: ev.Value, bound: ev.Threshold}.String()
	case NodeTierEligibilityChanged:
		if ev.NodeID != scorecardNode || ev.Window != Window7d || ev.Metric != MetricOnTimeHandoverRate || !ev.ChangedAt.Equal(now) {
			t.Fatalf("tier event %+v is not a 7d on-time-rate event of %s at the recompute instant", ev, scorecardNode)
		}
		return fmt.Sprintf("NodeTierEligibilityChanged:%s:%t:%v:%v", ev.Tier, ev.Eligible, ev.Value, ev.Threshold)
	}
	t.Fatalf("unexpected event %T", e)
	return ""
}

// stateLabel is the model state for the coverage count: PROVISIONAL or GRADED:<grade>.
func (h *scorecardHarness) stateLabel() string {
	if h.state == StateGraded {
		return "GRADED:" + string(h.grade)
	}
	return string(h.state)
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
	if s.NodeID() != scorecardNode || s.Window() != h.window || s.ID() != ScorecardID(scorecardNode, h.window) {
		t.Fatalf("identity %q/%q/%q, want %q/%q", s.NodeID(), s.Window(), s.ID(), scorecardNode, h.window)
	}
	h.checkState(t)
	if h.dirty && !s.DueForRecompute(h.clock) {
		t.Fatalf("observations were recorded since the last recompute but it is not due")
	}
	snap := s.Snapshot()
	h.checkObservations(t, snap)
	h.checkExpiry(t)
	h.checkTier(t)
	h.checkRoundTrip(t, snap)
}

// checkState: the state, grade and metrics are the model's, and well formed.
func (h *scorecardHarness) checkState(t *rapid.T) {
	s := h.s
	if s.State() != h.state || s.Grade() != h.grade || s.Metrics() != h.metrics {
		t.Fatalf("state %s/%q %+v, model %s/%q %+v", s.State(), s.Grade(), s.Metrics(), h.state, h.grade, h.metrics)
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
}

// checkObservations: the persisted observations are exactly the model's, in UTC.
func (h *scorecardHarness) checkObservations(t *rapid.T, snap Snapshot) {
	for _, o := range snap.Observations {
		if want, ok := h.model[o.SourceEventID]; !ok || o != want {
			t.Fatalf("holds observation %+v, model %+v (known %t)", o, want, ok)
		}
	}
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
	if ok && !h.dirty && h.s.DueForRecompute(got.Add(-time.Microsecond)) {
		t.Fatalf("due a microsecond before the oldest observation expires (%v) with nothing recorded", got)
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
	if h.tier.suspended {
		h.cov.ran(fmt.Sprintf("tier:suspended:streak%d", h.tier.streak))
	}
}

// checkRoundTrip: the persisted form always restores, to the same persisted form; the
// same state with every instant in another zone restores to the UTC form; and neither a
// snapshot nor a restored scorecard shares its observation slice with the other side.
func (h *scorecardHarness) checkRoundTrip(t *rapid.T, want Snapshot) {
	snap, zoned := want, want
	snap.Observations, zoned.Observations = slices.Clone(want.Observations), slices.Clone(want.Observations)
	again, err := Restore(snap)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) = %v", err)
	}
	if got := again.Snapshot(); !sameSnapshot(got, want) {
		t.Fatalf("snapshot changed across a restore:\n%+v\n%+v", want, got)
	}
	for i := 1; i < len(snap.Observations); i++ {
		prev, cur := snap.Observations[i-1], snap.Observations[i]
		if cur.At.Before(prev.At) || (cur.At.Equal(prev.At) && cur.SourceEventID < prev.SourceEventID) {
			t.Fatalf("snapshot observations not ordered by instant then id at %d", i)
		}
	}
	h.cov.ran("ok:roundtrip")
	h.checks++
	if h.checks%4 != 1 {
		// The aliasing and re-zoning checks below cost three more sorted snapshots; one
		// check in four is enough for them (every run has 5-80 steps) and keeps the
		// package fast under gremlins, which re-runs it once per mutant.
		return
	}
	if len(snap.Observations) > 0 {
		snap.Observations[0].Kind, snap.Observations[0].SourceEventID = "MUTATED", "mutated"
		if !sameSnapshot(again.Snapshot(), want) {
			t.Fatalf("writing into a snapshot's observations changed a scorecard")
		}
	}
	loc := time.FixedZone("prop", -3*60*60)
	rezone := func(t time.Time) time.Time {
		if t.IsZero() {
			return t
		}
		return t.In(loc)
	}
	zoned.ComputedAt = rezone(zoned.ComputedAt)
	zoned.FastTier.StreakDay = rezone(zoned.FastTier.StreakDay)
	for i := range zoned.Observations {
		zoned.Observations[i].At = rezone(zoned.Observations[i].At)
	}
	rezoned, err := Restore(zoned)
	if err != nil {
		t.Fatalf("Restore(a re-zoned snapshot) = %v", err)
	}
	if got := rezoned.Snapshot(); !sameSnapshot(got, want) {
		t.Fatalf("a re-zoned snapshot restored to another state:\n%+v\n%+v", want, got)
	}
	h.cov.ran("ok:rezone")
}

// runScorecardModel drives one scorecard of a random window through random batches of
// observations (fresh, duplicate, invalid), refused Opens, good and bad days and recomputes
// at advancing instants, and checks every result against the independent reference above.
func runScorecardModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		w := rapid.SampledFrom(Windows()).Draw(t, "window")
		h := &scorecardHarness{window: w, cov: cov, model: map[string]Observation{}, clock: base, state: StateProvisional, metrics: EmptyMetrics()}
		first := h.drawObservation(t, false)
		first.At = h.clock
		var err error
		h.s, err = Open(scorecardNode, w, first)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		first.At = shared.Instant(first.At)
		h.model[first.SourceEventID], h.version, h.dirty = first, 1, true
		cov.repeat(t, map[string]func(*rapid.T){
			"record": h.record, "ratioBatch": h.ratioBatch, "goodDay": h.goodDay, "badDay": h.badDay,
			"openInvalid": h.openInvalid, "recompute": h.recompute, "advance": h.advance,
		}, h.check, h.stateLabel)
	})
}

// TestScorecardModelProp is the model-based test of the NodeScorecard aggregate.
func TestScorecardModelProp(t *testing.T) { runScorecardModel(t, nil) }

// TestScorecardModelPropCoverage: the generators reach every command outcome (accepted and
// refused), every event kind, every grade and both steps of a reinstatement streak. It runs
// at rapid's default 100 checks (gremlins runs it so).
func TestScorecardModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runScorecardModel(t, cov)
	cov.require(t,
		[]string{
			"ok:record", "ok:recompute", "ok:roundtrip", "ok:rezone", "refused:duplicate", "refused:invalid", "refused:open",
			"drop:expired", "event:updated", "event:breach", "event:suspend", "event:reinstate",
			"tier:suspended:streak0", "tier:suspended:streak1", "tier:suspended:streak2",
		},
		[]string{string(StateProvisional), "GRADED:A", "GRADED:B", "GRADED:C", "GRADED:D"},
	)
}
