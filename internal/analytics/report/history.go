package report

import (
	"cmp"
	"slices"
	"time"
)

// HistoryRow is one UTC day of one node and window in the scorecard history:
// the LAST scorecard of the day (the aggregate keeps only the latest), so grade
// drift is visible. A rate that is not a finite number is nil.
type HistoryRow struct {
	NodeID      string
	Window      string
	Day         time.Time
	Grade       string
	Provisional bool
	// PreviousGrade is the grade of the row before this one in the same node
	// and window (the carry-in included); nil for the first. GradeChanged says
	// the two differ.
	PreviousGrade           *string
	GradeChanged            bool
	OnTimeHandoverRate      *float64
	LateAckRate             *float64
	RejectRate              *float64
	ExpiryRate              *float64
	PromiseKeptRate         *float64
	FeedFreshnessP95Minutes int
	Observations            int
	Updates                 int
	ComputedAt              time.Time
}

// History builds the rows for the days of rg, ordered by node, window (7d,
// 30d) and day. Input rows before rg.From only seed PreviousGrade; rows from
// rg.To on are ignored. The result is never nil.
func History(days []ScorecardDay, rg Range) []HistoryRow {
	sorted := slices.Clone(days)
	slices.SortStableFunc(sorted, func(a, b ScorecardDay) int {
		return cmp.Or(cmp.Compare(a.NodeID, b.NodeID), cmp.Compare(rank(a.Window, Windows()), rank(b.Window, Windows())),
			cmp.Compare(a.Window, b.Window), a.Day.Compare(b.Day))
	})
	out := []HistoryRow{}
	var prev *ScorecardDay
	for i := range sorted {
		d := &sorted[i]
		if prev != nil && (prev.NodeID != d.NodeID || prev.Window != d.Window) {
			prev = nil
		}
		if d.Day.Compare(rg.To) < 0 {
			if d.Day.Compare(rg.From) >= 0 {
				out = append(out, historyRow(*d, prev))
			}
			prev = d
		}
	}
	return out
}

func historyRow(d ScorecardDay, prev *ScorecardDay) HistoryRow {
	r := HistoryRow{
		NodeID: d.NodeID, Window: d.Window, Day: d.Day.UTC(), Grade: d.Grade, Provisional: d.Grade == "PROVISIONAL",
		OnTimeHandoverRate: finite(d.OnTimeHandoverRate), LateAckRate: finite(d.LateAckRate), RejectRate: finite(d.RejectRate),
		ExpiryRate: finite(d.ExpiryRate), PromiseKeptRate: finite(d.PromiseKeptRate),
		FeedFreshnessP95Minutes: d.FeedFreshnessP95Minutes, Observations: d.Observations, Updates: d.Updates, ComputedAt: d.ComputedAt.UTC(),
	}
	if prev != nil {
		g := prev.Grade
		r.PreviousGrade = &g
		r.GradeChanged = g != d.Grade
	}
	return r
}
