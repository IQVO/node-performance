package analyticsstore_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

// store is what both twins implement: the writer and the reader port.
type store interface {
	report.Projection
	report.Reader
}

// runContract is THE contract of the analytical store (ADR 0014). It runs
// against MemoryStore (memory_test.go) and against real Postgres
// (postgres_integration_test.go); newStore returns an EMPTY store.
func runContract(t *testing.T, newStore func(t *testing.T) store) {
	t.Run("an empty store answers empty, non-nil aggregates", func(t *testing.T) { contractEmpty(t, newStore(t)) })
	t.Run("a replayed id is a no-op", func(t *testing.T) { contractReplay(t, newStore(t)) })
	t.Run("the last scorecard of each node, window and day", func(t *testing.T) { contractScorecardDays(t, newStore(t)) })
	t.Run("scorecards come with the carry-in on request", func(t *testing.T) { contractCarryIn(t, newStore(t)) })
	t.Run("tier flips per day, tier and direction", func(t *testing.T) { contractTierFlips(t, newStore(t)) })
	t.Run("the tier standing now and the known nodes", func(t *testing.T) { contractTierNow(t, newStore(t)) })
	t.Run("breaches per day, metric and node", func(t *testing.T) { contractBreaches(t, newStore(t)) })
	t.Run("the freshness basis is the newest CloudEvents time", func(t *testing.T) { contractLastEvent(t, newStore(t)) })
	t.Run("an invalid fact is rejected and leaves nothing", func(t *testing.T) { contractRejected(t, newStore(t)) })
}

var (
	ctx       = context.Background()
	nov3      = time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	nov4      = nov3.Add(24 * time.Hour)
	fullRange = report.Range{From: nov3, To: nov3.Add(48 * time.Hour)}
	allNodes  = report.Query{Range: fullRange}
)

// seeder applies facts; every event gets a fresh id and a CloudEvents time one
// minute after its business instant (the breach's instant IS its CloudEvents time).
type seeder struct {
	t   *testing.T
	s   store
	seq int
}

func (d *seeder) apply(e report.Event) {
	d.t.Helper()
	d.seq++
	e.EventID = fmt.Sprintf("evt-%d", d.seq)
	e.At = e.OccurredAt.Add(time.Minute)
	if e.NodeID == "" {
		e.NodeID = "n1"
	}
	if applied, err := d.s.Apply(ctx, e); err != nil || !applied {
		d.t.Fatalf("apply %s %s: applied=%v err=%v", e.Kind, e.EventID, applied, err)
	}
}

func (d *seeder) scorecard(node, window, grade string, ontime float64, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindScorecardUpdated, NodeID: node, Window: window, Grade: grade, OccurredAt: at,
		OnTimeHandoverRate: ontime, LateAckRate: 0.02, RejectRate: 0.01, ExpiryRate: 0.004, PromiseKeptRate: 0.95,
		FeedFreshnessP95Minutes: 38, Observations: 100})
}

func (d *seeder) tier(node, tier string, eligible bool, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindTierChanged, NodeID: node, Window: "7d", Tier: tier, Eligible: eligible,
		Metric: "onTimeHandoverRate", Value: 0.88, Threshold: 0.9, OccurredAt: at})
}

func (d *seeder) breach(node, metric string, at time.Time) {
	d.t.Helper()
	d.apply(report.Event{Kind: report.KindThresholdBreached, NodeID: node, Window: "7d", Metric: metric, Value: 0.08, Threshold: 0.05, OccurredAt: at})
}

func scoreQuery(window string, carry bool) report.ScorecardQuery {
	return report.ScorecardQuery{Query: allNodes, Window: window, CarryIn: carry}
}

// must reports a failed expectation without adding a branch to the caller.
func must(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}

func contractEmpty(t *testing.T, s store) {
	days, err := s.ScorecardDays(ctx, scoreQuery("", true))
	must(t, err == nil && days != nil && len(days) == 0, "ScorecardDays = %#v, %v", days, err)
	flips, err := s.TierFlips(ctx, report.TierQuery{Query: allNodes})
	must(t, err == nil && flips != nil && len(flips) == 0, "TierFlips = %#v, %v", flips, err)
	now, err := s.TierNow(ctx, "")
	must(t, err == nil && now != nil && len(now) == 0, "TierNow = %#v, %v", now, err)
	n, err := s.KnownNodes(ctx, "")
	must(t, err == nil && n == 0, "KnownNodes = %d, %v", n, err)
	br, err := s.Breaches(ctx, report.BreachQuery{Query: allNodes})
	must(t, err == nil && br != nil && len(br) == 0, "Breaches = %#v, %v", br, err)
	at, err := s.LastEventAt(ctx)
	must(t, err == nil && at == nil, "LastEventAt = %v, %v", at, err)
}

func contractReplay(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.scorecard("n1", "30d", "B", 0.96, nov3.Add(time.Hour))
	e := report.Event{Kind: report.KindScorecardUpdated, EventID: "evt-1", NodeID: "n1", Window: "30d", Grade: "C",
		At: nov3.Add(2 * time.Hour), OccurredAt: nov3.Add(2 * time.Hour)}
	if applied, err := s.Apply(ctx, e); err != nil || applied {
		t.Fatalf("a replayed id: applied=%v err=%v", applied, err)
	}
	got, _ := s.ScorecardDays(ctx, scoreQuery("", false))
	if len(got) != 1 || got[0].Grade != "B" || got[0].Updates != 1 {
		t.Fatalf("the replay changed the model: %+v", got)
	}
}

func contractScorecardDays(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.scorecard("n1", "30d", "B", 0.95, nov3.Add(1*time.Hour))
	d.scorecard("n1", "30d", "A", 0.99, nov3.Add(5*time.Hour)) // the last of nov 3
	d.scorecard("n1", "30d", "B", 0.94, nov3.Add(3*time.Hour))
	d.scorecard("n1", "7d", "C", 0.90, nov3.Add(2*time.Hour))
	d.scorecard("n1", "30d", "Z", 0.80, nov4.Add(time.Hour)) // an unknown grade is stored UNRECOGNISED
	d.scorecard("n2", "30d", "D", 0.50, nov4.Add(2*time.Hour))
	d.scorecard("n4", "30d", "A", 0.99, nov3.Add(-time.Second))             // before the range
	d.scorecard("n4", "30d", "B", 0.99, nov3.Add(48*time.Hour))             // exactly the end: excluded
	d.scorecard("n4", "30d", "C", 0.99, nov3.Add(48*time.Hour-time.Second)) // the last second: included
	got, err := s.ScorecardDays(ctx, scoreQuery("", false))
	if err != nil || len(got) != 5 {
		t.Fatalf("rows = %d: %+v, %v", len(got), got, err)
	}
	checkLastOfDay(t, got[0])
	must(t, got[1].Grade == "UNRECOGNISED" && got[1].Day.Equal(nov4) && got[1].Updates == 1, "unknown grade: %+v", got[1])
	must(t, got[2].Window == "7d" && got[2].Grade == "C" && got[3].NodeID == "n2", "order node, window, day: %+v", got)
	must(t, got[4].NodeID == "n4" && got[4].Grade == "C" && got[4].Day.Equal(nov4), "range bounds are [from, to): %+v", got[4])
	only7, _ := s.ScorecardDays(ctx, scoreQuery("7d", false))
	must(t, len(only7) == 1 && only7[0].Window == "7d", "window filter: %+v", only7)
	q := scoreQuery("", false)
	q.NodeID = "n2"
	only2, _ := s.ScorecardDays(ctx, q)
	must(t, len(only2) == 1 && only2[0].NodeID == "n2", "node filter: %+v", only2)
}

// checkLastOfDay holds the first row of contractScorecardDays: n1, 30d, nov 3.
func checkLastOfDay(t *testing.T, a report.ScorecardDay) {
	t.Helper()
	must(t, a.NodeID == "n1" && a.Window == "30d" && a.Day.Equal(nov3) && a.Grade == "A" && a.Updates == 3 && a.Day.Location() == time.UTC, "last of the day: %+v", a)
	must(t, a.OnTimeHandoverRate == 0.99 && a.LateAckRate == 0.02 && a.RejectRate == 0.01 && a.ExpiryRate == 0.004 && a.PromiseKeptRate == 0.95, "rates: %+v", a)
	must(t, a.FeedFreshnessP95Minutes == 38 && a.Observations == 100 && a.ComputedAt.Equal(nov3.Add(5*time.Hour)), "counts: %+v", a)
}

func contractCarryIn(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.scorecard("n1", "30d", "C", 0.90, nov3.Add(-72*time.Hour))
	d.scorecard("n1", "30d", "B", 0.95, nov3.Add(-30*time.Hour)) // the newest before the range
	d.scorecard("n2", "30d", "A", 0.99, nov3.Add(-48*time.Hour))
	d.scorecard("n1", "30d", "A", 0.99, nov3.Add(time.Hour))
	got, err := s.ScorecardDays(ctx, scoreQuery("30d", true))
	if err != nil || len(got) != 3 {
		t.Fatalf("rows = %+v, %v", got, err)
	}
	must(t, got[0].NodeID == "n1" && got[0].Grade == "B" && got[0].Updates == 0 && got[0].Day.Equal(nov3.Add(-48*time.Hour)), "carry-in of n1: %+v", got[0])
	must(t, got[1].NodeID == "n1" && got[1].Grade == "A" && got[1].Updates == 1 && got[2].NodeID == "n2" && got[2].Updates == 0, "rows: %+v", got)
	without, _ := s.ScorecardDays(ctx, scoreQuery("30d", false))
	must(t, len(without) == 1, "no carry-in unless asked: %+v", without)
	q := scoreQuery("30d", true)
	q.NodeID = "n2"
	one, _ := s.ScorecardDays(ctx, q)
	must(t, len(one) == 1 && one[0].NodeID == "n2", "carry-in honours the node filter: %+v", one)
	none, _ := s.ScorecardDays(ctx, scoreQuery("7d", true))
	must(t, len(none) == 0, "carry-in honours the window filter: %+v", none)
}

func contractTierFlips(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.tier("n1", "SAME_DAY", false, nov3.Add(time.Hour))
	d.tier("n1", "NEXT_DAY", false, nov3.Add(time.Hour))
	d.tier("n2", "SAME_DAY", false, nov3.Add(2*time.Hour))
	d.tier("n1", "SAME_DAY", true, nov4.Add(time.Hour))
	d.tier("n1", "HOURLY", true, nov4.Add(time.Hour)) // an unknown tier is stored UNRECOGNISED
	d.tier("n1", "SAME_DAY", false, nov3.Add(-time.Second))
	got, err := s.TierFlips(ctx, report.TierQuery{Query: allNodes})
	if err != nil {
		t.Fatal(err)
	}
	want := []report.TierDay{
		{Day: nov3, Tier: "NEXT_DAY", Eligible: false, Flips: 1},
		{Day: nov3, Tier: "SAME_DAY", Eligible: false, Flips: 2},
		{Day: nov4, Tier: "SAME_DAY", Eligible: true, Flips: 1},
		{Day: nov4, Tier: "UNRECOGNISED", Eligible: true, Flips: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("flips = %+v\nwant   %+v", got, want)
	}
	q := report.TierQuery{Query: allNodes, Tier: "SAME_DAY"}
	q.NodeID = "n1"
	one, _ := s.TierFlips(ctx, q)
	if len(one) != 2 || one[0].Flips != 1 || one[1].Eligible != true {
		t.Errorf("tier and node filter: %+v", one)
	}
}

func contractTierNow(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.scorecard("n1", "30d", "A", 1, nov3)
	d.scorecard("n2", "30d", "A", 1, nov3)
	d.scorecard("n2", "7d", "A", 1, nov3.Add(time.Hour)) // the same node twice is one node
	d.tier("n3", "SAME_DAY", false, nov3)                // known from a flip alone
	d.tier("n1", "SAME_DAY", false, nov3.Add(time.Hour))
	d.tier("n1", "SAME_DAY", true, nov3.Add(2*time.Hour)) // reinstated: the newest flip wins
	d.tier("n2", "SAME_DAY", false, nov3.Add(time.Hour))
	d.tier("n2", "NEXT_DAY", false, nov3.Add(time.Hour))
	d.tier("n3", "NEXT_DAY", false, nov3.Add(3*time.Hour))
	d.tier("n3", "NEXT_DAY", true, nov3.Add(2*time.Hour)) // older than the suspension above
	got, err := s.TierNow(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []report.TierNow{{Tier: "NEXT_DAY", Ineligible: 2}, {Tier: "SAME_DAY", Ineligible: 2}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("now = %+v, want %+v", got, want)
	}
	if n, err := s.KnownNodes(ctx, ""); err != nil || n != 3 {
		t.Fatalf("known = %d, %v", n, err)
	}
	one, _ := s.TierNow(ctx, "n2")
	if !reflect.DeepEqual(one, []report.TierNow{{Tier: "NEXT_DAY", Ineligible: 1}, {Tier: "SAME_DAY", Ineligible: 1}}) {
		t.Errorf("node filter: %+v", one)
	}
	if n, _ := s.KnownNodes(ctx, "n2"); n != 1 {
		t.Errorf("known of n2 = %d", n)
	}
	if n, _ := s.KnownNodes(ctx, "nobody"); n != 0 {
		t.Errorf("known of nobody = %d", n)
	}
}

func contractBreaches(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.breach("n1", "rejectRate", nov3.Add(time.Hour))
	d.breach("n1", "rejectRate", nov3.Add(2*time.Hour))
	d.breach("n2", "rejectRate", nov3.Add(2*time.Hour))
	d.breach("n1", "lateAckRate", nov4.Add(time.Hour))
	d.breach("n1", "customerName", nov4.Add(time.Hour)) // an unknown metric is stored UNRECOGNISED
	d.breach("n1", "rejectRate", nov3.Add(-time.Second))
	d.breach("n1", "rejectRate", nov3.Add(48*time.Hour))
	got, err := s.Breaches(ctx, report.BreachQuery{Query: allNodes})
	if err != nil {
		t.Fatal(err)
	}
	want := []report.BreachDay{
		{Day: nov3, Metric: "rejectRate", NodeID: "n1", Count: 2},
		{Day: nov3, Metric: "rejectRate", NodeID: "n2", Count: 1},
		{Day: nov4, Metric: "UNRECOGNISED", NodeID: "n1", Count: 1},
		{Day: nov4, Metric: "lateAckRate", NodeID: "n1", Count: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("breaches = %+v\nwant     %+v", got, want)
	}
	q := report.BreachQuery{Query: allNodes, Metric: "rejectRate"}
	q.NodeID = "n2"
	if one, _ := s.Breaches(ctx, q); len(one) != 1 || one[0].NodeID != "n2" {
		t.Errorf("metric and node filter: %+v", one)
	}
}

func contractLastEvent(t *testing.T, s store) {
	d := &seeder{t: t, s: s}
	d.scorecard("n1", "30d", "B", 1, nov3.Add(5*time.Hour))
	d.breach("n1", "rejectRate", nov3.Add(2*time.Hour))
	at, err := s.LastEventAt(ctx)
	if err != nil || at == nil || !at.Equal(nov3.Add(5*time.Hour+time.Minute)) || at.Location() != time.UTC {
		t.Fatalf("LastEventAt = %v, %v", at, err)
	}
}

func contractRejected(t *testing.T, s store) {
	bad := report.Event{Kind: report.KindScorecardUpdated, EventID: "bad", NodeID: "n1", Window: "90d", Grade: "A", At: nov3, OccurredAt: nov3}
	if applied, err := s.Apply(ctx, bad); applied || !isRejected(err) {
		t.Fatalf("applied=%v err=%v; want ErrRejected", applied, err)
	}
	good := bad
	good.Window = "30d"
	if applied, err := s.Apply(ctx, good); err != nil || !applied {
		t.Fatalf("a rejected id must not be remembered: applied=%v err=%v", applied, err)
	}
}
