package scorecard

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/node-performance/internal/domain/shared"
)

func genObservation(t *rapid.T, label string) Observation {
	kinds := []Kind{KindAckAccepted, KindAckRejected, KindAckExpired, KindHandover, KindPromiseKept, KindPromiseBroken, KindFeedApplied}
	return Observation{
		SourceEventID: rapid.StringMatching(`[a-z0-9]{1,6}`).Draw(t, label+"Id"),
		Kind:          rapid.SampledFrom(kinds).Draw(t, label+"Kind"),
		At:            base.Add(time.Duration(rapid.IntRange(0, 20_000).Draw(t, label+"Min")) * time.Minute),
		Late:          rapid.Bool().Draw(t, label+"Late"),
		OnTime:        rapid.Bool().Draw(t, label+"OnTime"),
	}
}

// TestComputeProp: Compute agrees with the counting reference, is independent of the order
// of its input, and always satisfies the Metrics invariants (rates in [0,1]).
func TestComputeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		list := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) Observation { return genObservation(t, "o") }), 0, 80).Draw(t, "list")
		got := Compute(list)
		if _, err := NewMetrics(got); err != nil {
			t.Fatalf("Compute produced invalid metrics %+v: %v", got, err)
		}
		if want := refMetrics(append([]Observation(nil), list...)); got != want {
			t.Fatalf("Compute = %+v, want %+v", got, want)
		}
		shuffled := rapid.Permutation(list).Draw(t, "shuffled")
		if again := Compute(shuffled); again != got {
			t.Fatalf("Compute depends on the order: %+v vs %+v", got, again)
		}
	})
}

// rank orders the grades best (0) to worst (3).
func rank(g Grade) int { return strings.Index("ABCD", string(g)) }

func genRate(t *rapid.T, label string) float64 {
	// Mostly the bars themselves and their neighbours: that is where grading is decided.
	edges := []float64{0, 0.01, 0.03, 0.05, 0.9, 0.94, 0.95, 0.97, 0.98, 1}
	if rapid.Bool().Draw(t, label+"Edge") {
		return rapid.SampledFrom(edges).Draw(t, label)
	}
	return rapid.Float64Range(0, 1).Draw(t, label)
}

func genMetrics(t *rapid.T, label string) Metrics {
	return Metrics{
		OnTimeHandoverRate: genRate(t, label+"OnTime"), LateAckRate: genRate(t, label+"Late"),
		RejectRate: genRate(t, label+"Reject"), ExpiryRate: genRate(t, label+"Expiry"),
		PromiseKeptRate:         genRate(t, label+"Kept"),
		FeedFreshnessP95Minutes: rapid.IntRange(0, 600).Draw(t, label+"Fresh"),
		Observations:            rapid.IntRange(0, 120).Draw(t, label+"Obs"),
	}
}

// TestGradeForProp: below MinObservations there is no grade (and only then); the grade is the
// documented one; and a metric moving in its good direction never worsens the grade.
func TestGradeForProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		m := genMetrics(t, "m")
		g, err := GradeFor(m)
		if m.Observations < MinObservations {
			if !errors.Is(err, ErrInsufficientObservations) || g != "" {
				t.Fatalf("GradeFor(%d observations) = %q, %v", m.Observations, g, err)
			}
			return
		}
		if err != nil || g != refGrade(m) {
			t.Fatalf("GradeFor(%+v) = %q, %v, want %q", m, g, err, refGrade(m))
		}
		better := m
		better.OnTimeHandoverRate = math.Min(1, m.OnTimeHandoverRate+rapid.Float64Range(0, 0.2).Draw(t, "dOnTime"))
		better.PromiseKeptRate = math.Min(1, m.PromiseKeptRate+rapid.Float64Range(0, 0.2).Draw(t, "dKept"))
		better.LateAckRate = math.Max(0, m.LateAckRate-rapid.Float64Range(0, 0.2).Draw(t, "dLate"))
		gb, err := GradeFor(better)
		if err != nil || rank(gb) > rank(g) {
			t.Fatalf("improving %+v to %+v worsened the grade %s -> %s (%v)", m, better, g, gb, err)
		}
	})
}

// TestAckIsLateProp: an acknowledgement is late from 90% of the ack window on (always at or
// after ackBy), never late at the issue instant of a real window, and lateness is monotone in time.
func TestAckIsLateProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		issued := base.Add(time.Duration(rapid.IntRange(0, 1000).Draw(t, "issued")) * time.Second)
		ackBy := issued.Add(time.Duration(rapid.IntRange(-100, 100_000).Draw(t, "window")) * time.Second)
		a := issued.Add(time.Duration(rapid.IntRange(-1000, 200_000).Draw(t, "a")) * time.Second)
		b := a.Add(time.Duration(rapid.IntRange(0, 200_000).Draw(t, "gap")) * time.Second)
		if !ackBy.After(a) && !AckIsLate(issued, ackBy, a) {
			t.Fatalf("an acknowledgement at %v, not before ackBy %v, is not late", a, ackBy)
		}
		if AckIsLate(issued, ackBy, a) && !AckIsLate(issued, ackBy, b) {
			t.Fatalf("late at %v but not at the later %v", a, b)
		}
		if ackBy.After(issued) && AckIsLate(issued, ackBy, issued) && ackBy.Sub(issued) >= 10*time.Nanosecond {
			t.Fatalf("late at the issue instant of a %v window", ackBy.Sub(issued))
		}
		// The late part is the last tenth of the window, to the nanosecond.
		window := max(ackBy.Sub(issued), 0)
		want := !a.Before(ackBy.Add(-window / 10))
		if got := AckIsLate(issued, ackBy, a); got != want {
			t.Fatalf("AckIsLate = %t, want %t (window %v, at %v)", got, want, window, a.Sub(issued))
		}
	})
}

// TestObservationConstructorsProp: the judgement each constructor attaches is the documented one.
func TestObservationConstructorsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		at := base.Add(time.Duration(rapid.IntRange(0, 10_000).Draw(t, "at")) * time.Minute)
		ref := base.Add(time.Duration(rapid.IntRange(0, 10_000).Draw(t, "ref")) * time.Minute)
		h, err := NewHandover("h", at, ref)
		if err != nil || h.OnTime != !at.After(ref) || h.Kind != KindHandover {
			t.Fatalf("NewHandover(%v, %v) = %+v, %v", at, ref, h, err)
		}
		e, err := NewExpiry("e", ref)
		if err != nil || !e.Late || e.Kind != KindAckExpired || !e.At.Equal(ref) {
			t.Fatalf("NewExpiry = %+v, %v", e, err)
		}
		kind := rapid.SampledFrom([]Kind{KindAckAccepted, KindAckRejected}).Draw(t, "kind")
		a, err := NewAcknowledgement("a", kind, at, base, ref)
		if err != nil || a.Late != AckIsLate(base, ref, at) || a.Kind != kind {
			t.Fatalf("NewAcknowledgement = %+v, %v", a, err)
		}
		if _, err := NewAcknowledgement("a", KindHandover, at, base, ref); !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("an acknowledgement of kind HANDOVER = %v, want a validation error", err)
		}
	})
}

// TestBreachesProp: a breach is exactly a healthy-to-unhealthy move: none when nothing
// moves, none on a recovery, one per crossed bound in table order.
func TestBreachesProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		prev, next := genMetrics(t, "p"), genMetrics(t, "n")
		if got := Breaches(prev, prev); len(got) != 0 {
			t.Fatalf("Breaches(m, m) = %+v", got)
		}
		var names []MetricName
		for _, b := range Breaches(prev, next) {
			names = append(names, b.Metric)
		}
		want := refBreaches(prev, next)
		if len(names) != len(want) {
			t.Fatalf("Breaches = %v, want %v", names, want)
		}
		for i := range want {
			if names[i] != want[i] {
				t.Fatalf("Breaches = %v, want %v", names, want)
			}
		}
		for _, back := range Breaches(next, prev) {
			for _, b := range Breaches(prev, next) {
				if b.Metric == back.Metric {
					t.Fatalf("%s breached in both directions", b.Metric)
				}
			}
		}
	})
}

// TestIdentifiersProp: a window and a node id survive the scorecardId round trip, and the
// parsers accept exactly the documented alphabets.
func TestIdentifiersProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		w := rapid.SampledFrom(Windows()).Draw(t, "window")
		if got, err := ParseWindow(string(w)); err != nil || got != w || got.Duration() <= 0 {
			t.Fatalf("ParseWindow(%q) = %q, %v", w, got, err)
		}
		node, err := NewNodeID(rapid.StringMatching(`[A-Za-z0-9][A-Za-z0-9._-]{0,63}`).Draw(t, "node"))
		if err != nil {
			t.Fatalf("NewNodeID refused a valid id: %v", err)
		}
		id := ScorecardID(node, w)
		n, win, ok := strings.Cut(id, ":")
		if !ok || NodeID(n) != node || Window(win) != w {
			t.Fatalf("scorecardId %q does not split back into %q and %q", id, node, w)
		}
		if _, err := NewNodeID(string(node) + ":x"); !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("a node id with ':' was accepted")
		}
		other := rapid.String().Draw(t, "other")
		if _, err := ParseWindow(other); (err == nil) != (other == "7d" || other == "30d") {
			t.Fatalf("ParseWindow(%q) = %v", other, err)
		}
	})
}

// TestInstantProp: the stored form of an instant is UTC, on a microsecond, within a microsecond
// below the original, and stable under repetition.
func TestInstantProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		in := time.Unix(rapid.Int64Range(1_500_000_000, 2_500_000_000).Draw(t, "s"), rapid.Int64Range(0, 999_999_999).Draw(t, "ns"))
		out := shared.Instant(in)
		if out.Location() != time.UTC || out.Nanosecond()%1000 != 0 || shared.Instant(out) != out {
			t.Fatalf("Instant(%v) = %v is not a stable UTC microsecond", in, out)
		}
		if d := in.Sub(out); d < 0 || d >= time.Microsecond {
			t.Fatalf("Instant(%v) = %v moved it by %v", in, out, d)
		}
	})
}

func genInbound(t *rapid.T, now time.Time) []InboundObservation {
	return rapid.SliceOfN(rapid.Custom(func(t *rapid.T) InboundObservation {
		total := rapid.IntRange(0, 12).Draw(t, "total")
		return InboundObservation{
			ReceivedAt: now.Add(-time.Duration(rapid.IntRange(0, 35*24*60).Draw(t, "ago")) * time.Minute),
			Minutes:    rapid.IntRange(0, 5000).Draw(t, "minutes"), CartonsTotal: total,
			CartonsReceived: rapid.IntRange(0, total).Draw(t, "received"),
		}
	}), 0, 40).Draw(t, "list")
}

// inWindowMinutes are the timeliness samples a window must use, sorted.
func inWindowMinutes(list []InboundObservation, now time.Time, w Window) []int {
	var minutes []int
	for _, o := range list {
		if o.ReceivedAt.After(now.Add(-w.Duration())) {
			minutes = append(minutes, o.Minutes)
		}
	}
	sort.Ints(minutes)
	return minutes
}

// TestComputeInboundProp: the inbound metrics only read what is inside the window, the p95 is
// the nearest-rank one, the accuracy is a rate, and the 30d view never knows less than the 7d one.
func TestComputeInboundProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		now := base.Add(40 * 24 * time.Hour)
		list := genInbound(t, now)
		for _, w := range Windows() {
			minutes := inWindowMinutes(list, now, w)
			got := ComputeInbound(list, now, w)
			if (got.TimelinessP95Minutes == nil) != (len(minutes) == 0) {
				t.Fatalf("%s: p95 presence %v with %d samples", w, got.TimelinessP95Minutes, len(minutes))
			}
			if got.TimelinessP95Minutes != nil && *got.TimelinessP95Minutes != refP95(minutes) {
				t.Fatalf("%s: p95 %d, want %d of %v", w, *got.TimelinessP95Minutes, refP95(minutes), minutes)
			}
			if got.AccuracyRate != nil && (*got.AccuracyRate < 0 || *got.AccuracyRate > 1) {
				t.Fatalf("%s: accuracy %v outside [0,1]", w, *got.AccuracyRate)
			}
		}
		if s, l := ComputeInbound(list, now, Window7d), ComputeInbound(list, now, Window30d); s.TimelinessP95Minutes != nil && l.TimelinessP95Minutes == nil {
			t.Fatalf("the 7d window has data the 30d window lacks")
		}
	})
}

// TestJoinInboundProp: a receipt never takes negative time (clock skew is clamped to zero),
// and the duration is whole minutes.
func TestJoinInboundProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		shipped := base.Add(time.Duration(rapid.IntRange(-5000, 5000).Draw(t, "shipped")) * time.Second)
		received := base.Add(time.Duration(rapid.IntRange(-5000, 5000).Draw(t, "received")) * time.Second)
		o := JoinInbound(InboundReceipt{ReceivedAt: received}, shipped)
		want := max(int(received.Sub(shipped)/time.Minute), 0)
		if o.Minutes != want || o.Minutes < 0 {
			t.Fatalf("JoinInbound minutes = %d, want %d", o.Minutes, want)
		}
	})
}

// coherentSnapshot draws a snapshot that satisfies every invariant of a persisted scorecard.
func coherentSnapshot(t *rapid.T) Snapshot {
	w := rapid.SampledFrom(Windows()).Draw(t, "w")
	snap := Snapshot{NodeID: "n1", Window: w, State: StateProvisional, Metrics: EmptyMetrics(), Version: int64(rapid.IntRange(1, 9).Draw(t, "v")), ComputedAt: base,
		Dirty: rapid.Bool().Draw(t, "dirty")}
	if rapid.Bool().Draw(t, "graded") {
		snap.State, snap.Grade = StateGraded, rapid.SampledFrom([]Grade{GradeA, GradeB, GradeC, GradeD}).Draw(t, "grade")
		snap.Metrics.Observations = rapid.IntRange(MinObservations, 90).Draw(t, "obs")
	}
	if w == Window7d {
		switch rapid.IntRange(0, 2).Draw(t, "tier") {
		case 1:
			snap.FastTier = FastTierState{Suspended: true}
		case 2:
			snap.FastTier = FastTierState{Suspended: true, Streak: rapid.IntRange(1, 2).Draw(t, "streak"), StreakDay: base}
		}
	}
	for i := 0; i < rapid.IntRange(0, 3).Draw(t, "n"); i++ {
		o := genObservation(t, "snap")
		o.SourceEventID += string(rune('a' + i)) // unique within the snapshot
		snap.Observations = append(snap.Observations, o)
	}
	return snap
}

// breakers each violate exactly one invariant of a persisted scorecard.
var breakers = []func(*Snapshot){
	func(s *Snapshot) { s.NodeID = "" },
	func(s *Snapshot) { s.NodeID = "a:b" },
	func(s *Snapshot) { s.Window = "1d" },
	func(s *Snapshot) { s.Version = 0 },
	func(s *Snapshot) { s.State = "X" },
	func(s *Snapshot) { s.State, s.Grade, s.Metrics.Observations = StateGraded, "", MinObservations },
	func(s *Snapshot) { s.State, s.Grade, s.Metrics.Observations = StateGraded, GradeA, MinObservations-1 },
	func(s *Snapshot) { s.State, s.Grade = StateProvisional, GradeA },
	func(s *Snapshot) { s.Metrics.RejectRate = 1.5 },
	func(s *Snapshot) { s.Metrics.LateAckRate = math.NaN() },
	func(s *Snapshot) { s.Metrics.Observations = -1 },
	func(s *Snapshot) { s.FastTier = FastTierState{Suspended: true, Streak: -1} },
	func(s *Snapshot) {
		s.Window, s.FastTier = Window7d, FastTierState{Suspended: true, Streak: reinstateAfterDays, StreakDay: base}
	},
	func(s *Snapshot) { s.Window, s.FastTier = Window7d, FastTierState{Streak: 1, StreakDay: base} },
	func(s *Snapshot) { s.Window, s.FastTier = Window7d, FastTierState{Suspended: true, StreakDay: base} },
	func(s *Snapshot) { s.Window, s.FastTier = Window30d, FastTierState{Suspended: true} },
	func(s *Snapshot) {
		s.Observations = append(s.Observations, Observation{SourceEventID: "dup", Kind: KindHandover, At: base}, Observation{SourceEventID: "dup", Kind: KindHandover, At: base})
	},
	func(s *Snapshot) {
		s.Observations = append(s.Observations, Observation{SourceEventID: "bad", Kind: "NOPE", At: base})
	},
}

// TestRestoreProp: a coherent snapshot always restores into a scorecard whose own snapshot is
// the same; a snapshot that breaks exactly one invariant is always refused as corrupt (never a
// bare error, never a panic, never accepted).
func TestRestoreProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		snap := coherentSnapshot(t)
		which := rapid.IntRange(-1, len(breakers)-1).Draw(t, "breaker")
		if which >= 0 {
			breakers[which](&snap)
		}
		s, err := Restore(snap)
		if which >= 0 {
			if !errors.Is(err, shared.ErrInvalidSnapshot) {
				t.Fatalf("breaker %d: Restore = %v, want ErrInvalidSnapshot", which, err)
			}
			return
		}
		if err != nil {
			t.Fatalf("a coherent snapshot was refused: %v", err)
		}
		if a, b := fmt.Sprintf("%+v", s.Snapshot()), fmt.Sprintf("%+v", snap); len(s.Snapshot().Observations) != len(snap.Observations) || s.Version() != snap.Version || s.State() != snap.State || s.Grade() != snap.Grade {
			t.Fatalf("restore changed the scorecard:\n%s\n%s", a, b)
		}
		again, err := Restore(s.Snapshot())
		if err != nil || fmt.Sprintf("%+v", again.Snapshot()) != fmt.Sprintf("%+v", s.Snapshot()) {
			t.Fatalf("a restored scorecard does not restore to itself: %v", err)
		}
	})
}

// TestFastTierAssessProp drives the FastTierEligibility policy alone, with rates ON the
// 0.90 and 0.95 bars and a day clock, against the reference: suspension below 0.90 (the bar
// itself keeps the node), reinstatement only at 0.95 or better on three distinct days.
func TestFastTierAssessProp(t *testing.T) {
	rates := []float64{0, 0.8999999, 0.9, 0.9499999, 0.95, 0.96, 1}
	rapid.Check(t, func(t *rapid.T) {
		f, ref := FastTierState{}, refTier{}
		now := base
		steps := rapid.IntRange(1, 25).Draw(t, "steps")
		for i := 0; i < steps; i++ {
			now = now.Add(time.Duration(rapid.IntRange(0, 40*60).Draw(t, "dMin")) * time.Minute)
			rate := rapid.SampledFrom(rates).Draw(t, "rate")
			graded := rapid.IntRange(0, 5).Draw(t, "graded") != 0
			state := StateProvisional
			if graded {
				state = StateGraded
			}
			var flip *tierFlip
			f, flip = f.assess(state, rate, now)
			want := ref.step(graded, rate, now)
			if (flip != nil) != (want != 0) || (flip != nil && flip.eligible != (want == 2)) {
				t.Fatalf("step %d rate %v graded %t: flip %+v, want %d", i, rate, graded, flip, want)
			}
			if f.Suspended != ref.suspended || f.Streak != ref.streak || !f.StreakDay.Equal(ref.day) {
				t.Fatalf("step %d: state %+v, want %+v", i, f, ref)
			}
			if err := f.validate(Window7d); err != nil {
				t.Fatalf("assess produced a state Restore would refuse: %+v: %v", f, err)
			}
		}
	})
}
