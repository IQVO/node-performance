package report_test

import (
	"testing"
	"time"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

func gradeCount(r report.MixRow, grade string) int {
	for _, g := range r.ByGrade {
		if g.Grade == grade {
			return g.Nodes
		}
	}
	return -1
}

// today is 2026-11-08 (range_test.go's now).
func TestGradeMixCarriesEachNodesGradeForwardAcrossDays(t *testing.T) {
	in := []report.ScorecardDay{
		sd("n1", "30d", 3, "B", 0.95), // carry-in (before the range)
		sd("n2", "30d", 5, "PROVISIONAL", 1),
		sd("n2", "30d", 7, "C", 0.9),
		sd("n3", "7d", 5, "A", 0.99), // another window: never counted
	}
	got := report.GradeMix(in, report.Range{From: day(4), To: day(9)}, now)
	if len(got) != 5 {
		t.Fatalf("rows = %d: %+v", len(got), got)
	}
	want := []struct {
		day       int
		nodes     int
		b, c, p   int
		shareNil  bool
		shareWant float64
	}{
		{4, 1, 1, 0, 0, false, 0},
		{5, 2, 1, 0, 1, false, 0.5},
		{6, 2, 1, 0, 1, false, 0.5},
		{7, 2, 1, 1, 0, false, 0},
		{8, 2, 1, 1, 0, false, 0},
	}
	for i, w := range want {
		r := got[i]
		if !r.Day.Equal(day(w.day)) || r.Nodes != w.nodes || gradeCount(r, "B") != w.b || gradeCount(r, "C") != w.c || gradeCount(r, "PROVISIONAL") != w.p {
			t.Errorf("row %d = %+v, want day %d nodes %d B%d C%d P%d", i, r, w.day, w.nodes, w.b, w.c, w.p)
		}
		if r.ProvisionalShare == nil || *r.ProvisionalShare != w.shareWant {
			t.Errorf("row %d provisional share = %v, want %v", i, r.ProvisionalShare, w.shareWant)
		}
		if len(r.ByGrade) != 6 || r.ByGrade[0].Grade != "A" || r.ByGrade[4].Grade != "PROVISIONAL" || r.ByGrade[5].Grade != "UNRECOGNISED" {
			t.Errorf("row %d by grade order: %+v", i, r.ByGrade)
		}
	}
}

func TestGradeMixSkipsDaysBeforeAnyNodeAndFutureDaysAndOutOfRangeRows(t *testing.T) {
	in := []report.ScorecardDay{sd("n1", "30d", 6, "A", 0.99), sd("n1", "30d", 12, "D", 0.5)}
	got := report.GradeMix(in, report.Range{From: day(4), To: day(15)}, now)
	if len(got) != 3 || !got[0].Day.Equal(day(6)) || !got[2].Day.Equal(day(8)) {
		t.Fatalf("rows = %+v", got)
	}
	// a row dated after the range or after today never leaks into a day
	if gradeCount(got[2], "D") != 0 || gradeCount(got[2], "A") != 1 {
		t.Fatalf("future row leaked: %+v", got[2])
	}
	if got := report.GradeMix(nil, report.Range{From: day(4), To: day(9)}, now); got == nil || len(got) != 0 {
		t.Fatalf("empty = %#v", got)
	}
}

func TestGradeMixLastRowOfTheDayWinsAndUnknownGradesAreCounted(t *testing.T) {
	a := sd("n1", "30d", 5, "A", 1)
	b := sd("n1", "30d", 5, "Z", 1) // same node and day, later in the slice: wins; Z is not a grade
	got := report.GradeMix([]report.ScorecardDay{a, b}, report.Range{From: day(5), To: day(6)}, now)
	if len(got) != 1 || gradeCount(got[0], "UNRECOGNISED") != 1 || gradeCount(got[0], "A") != 0 || got[0].Nodes != 1 {
		t.Fatalf("rows = %+v", got)
	}
}

func TestGradeMixTodayIsIncludedWhateverTheHour(t *testing.T) {
	early := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC) // the boundary: today starts exactly now
	got := report.GradeMix([]report.ScorecardDay{sd("n1", "30d", 8, "A", 1)}, report.Range{From: day(8), To: day(9)}, early)
	if len(got) != 1 {
		t.Fatalf("today dropped: %+v", got)
	}
}
