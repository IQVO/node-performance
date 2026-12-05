package report_test

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

func day(d int) time.Time { return utcDay(2026, 11, d) }

func sd(node, window string, d int, grade string, ontime float64) report.ScorecardDay {
	return report.ScorecardDay{
		NodeID: node, Window: window, Day: day(d), Grade: grade,
		OnTimeHandoverRate: ontime, LateAckRate: 0.02, RejectRate: 0.01, ExpiryRate: 0.004, PromiseKeptRate: 0.95,
		FeedFreshnessP95Minutes: 38, Observations: 100, Updates: 3, ComputedAt: day(d).Add(14 * time.Hour),
	}
}

func rg(from, to int) report.Range { return report.Range{From: day(from), To: day(to + 1)} }

func TestHistoryOneRowPerNodeWindowDayWithThePreviousGrade(t *testing.T) {
	in := []report.ScorecardDay{
		sd("n2", "30d", 5, "C", 0.9),
		sd("n1", "30d", 6, "A", 0.99),
		sd("n1", "7d", 5, "B", 0.96),
		sd("n1", "30d", 4, "B", 0.95), // carry-in: before the range
		sd("n1", "30d", 5, "B", 0.96),
	}
	got := report.History(in, rg(5, 7))
	if len(got) != 4 {
		t.Fatalf("rows = %d, want 4 (the carry-in is not a row): %+v", len(got), got)
	}
	order := []struct {
		node, window string
		day          int
		prev         *string
	}{{"n1", "7d", 5, nil}, {"n1", "30d", 5, ptr("B")}, {"n1", "30d", 6, ptr("B")}, {"n2", "30d", 5, nil}}
	for i, w := range order {
		r := got[i]
		must(t, r.NodeID == w.node && r.Window == w.window && r.Day.Equal(day(w.day)), "row %d = %s %s %s, want %s %s day %d", i, r.NodeID, r.Window, r.Day, w.node, w.window, w.day)
		must(t, reflect.DeepEqual(r.PreviousGrade, w.prev), "row %d previous grade = %v, want %v", i, r.PreviousGrade, w.prev)
	}
	must(t, got[2].Grade == "A" && got[2].GradeChanged && !got[1].GradeChanged && !got[0].GradeChanged, "grade drift: %+v", got)
}

func ptr[T any](v T) *T { return &v }

func TestHistoryCarriesTheFiguresOfTheLastScorecardOfTheDay(t *testing.T) {
	r := report.History([]report.ScorecardDay{sd("n1", "30d", 5, "B", 0.96)}, rg(5, 5))[0]
	must(t, r.OnTimeHandoverRate != nil && *r.OnTimeHandoverRate == 0.96, "onTime = %v", r.OnTimeHandoverRate)
	must(t, *r.LateAckRate == 0.02 && *r.RejectRate == 0.01 && *r.ExpiryRate == 0.004 && *r.PromiseKeptRate == 0.95, "rates: %+v", r)
	must(t, r.FeedFreshnessP95Minutes == 38 && r.Observations == 100 && r.Updates == 3, "counts: %+v", r)
	must(t, r.ComputedAt.Equal(day(5).Add(14*time.Hour)), "computedAt = %s", r.ComputedAt)
}

func TestHistoryProvisionalFlagAndNonFiniteRatesAreNull(t *testing.T) {
	p := sd("n1", "30d", 5, "PROVISIONAL", 1)
	bad := sd("n1", "7d", 5, "A", math.NaN())
	bad.RejectRate = math.Inf(1)
	got := report.History([]report.ScorecardDay{p, bad}, rg(5, 5))
	if len(got) != 2 {
		t.Fatalf("rows = %d", len(got))
	}
	if !got[1].Provisional || got[0].Provisional {
		t.Errorf("provisional flags: %+v", got)
	}
	if got[0].OnTimeHandoverRate != nil || got[0].RejectRate != nil || got[0].LateAckRate == nil {
		t.Errorf("a NaN or Inf rate must be null, the others kept: %+v", got[0])
	}
}

func TestHistoryDropsRowsOutsideTheRangeAndIsNeverNil(t *testing.T) {
	if got := report.History(nil, rg(5, 6)); got == nil || len(got) != 0 {
		t.Fatalf("empty = %#v", got)
	}
	got := report.History([]report.ScorecardDay{sd("n1", "7d", 9, "A", 1), sd("n1", "7d", 6, "A", 1)}, rg(5, 8))
	if len(got) != 1 || !got[0].Day.Equal(day(6)) {
		t.Fatalf("rows = %+v", got)
	}
	// the day AFTER the range end is excluded, the last included day kept
	if got := report.History([]report.ScorecardDay{sd("n1", "7d", 8, "A", 1)}, rg(5, 8)); len(got) != 1 {
		t.Fatalf("last day dropped: %+v", got)
	}
	if got := report.History([]report.ScorecardDay{sd("n1", "7d", 5, "A", 1)}, rg(5, 8)); len(got) != 1 {
		t.Fatalf("first day dropped: %+v", got)
	}
}

func TestHistoryUnknownWindowSortsAfterTheKnownOnes(t *testing.T) {
	got := report.History([]report.ScorecardDay{sd("n1", "90d", 5, "A", 1), sd("n1", "30d", 5, "A", 1), sd("n1", "7d", 5, "A", 1)}, rg(5, 5))
	if got[0].Window != "7d" || got[1].Window != "30d" || got[2].Window != "90d" {
		t.Fatalf("order: %v %v %v", got[0].Window, got[1].Window, got[2].Window)
	}
}
