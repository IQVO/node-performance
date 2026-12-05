package report

import (
	"cmp"
	"slices"
	"time"
)

// GradeCount is the nodes holding one grade.
type GradeCount struct {
	Grade string
	Nodes int
}

// MixRow is one UTC day of the grade mix of the 30d window: how many nodes
// held each grade at the end of the day.
type MixRow struct {
	Day   time.Time
	Nodes int
	// ByGrade always lists A, B, C, D, PROVISIONAL and UNRECOGNISED, in that
	// order, zero counts included.
	ByGrade []GradeCount
	// ProvisionalShare is the PROVISIONAL nodes over Nodes; Nodes is never 0 in
	// a row, so it is never nil from this builder.
	ProvisionalShare *float64
}

// mixWindow is the window the mix reports: consumers use the 30d scorecard.
func mixWindow() string { return "30d" }

// GradeMix counts, for each day of rg up to today (UTC), the nodes by the
// grade of their newest 30d scorecard on or before that day: a node that did
// not change that day keeps its grade (the carry-in rows seed it). A day with
// no node known yet has no row. Of two rows of one node and day, the later in
// the slice wins. The result is never nil.
func GradeMix(days []ScorecardDay, rg Range, now time.Time) []MixRow {
	byNode := map[string][]ScorecardDay{}
	for _, d := range days {
		if d.Window == mixWindow() {
			byNode[d.NodeID] = append(byNode[d.NodeID], d)
		}
	}
	for _, rows := range byNode {
		slices.SortStableFunc(rows, func(a, b ScorecardDay) int { return cmp.Compare(a.Day.Unix(), b.Day.Unix()) })
	}
	out := []MixRow{}
	for day := rg.From; day.Before(rg.To) && !day.After(now.UTC()); day = day.Add(dayLength()) {
		counts := map[string]int{}
		nodes := 0
		for _, rows := range byNode {
			if g, ok := gradeOn(rows, day); ok {
				counts[NormalizeGrade(g)]++
				nodes++
			}
		}
		if nodes > 0 {
			out = append(out, mixRow(day, nodes, counts))
		}
	}
	return out
}

// gradeOn is the grade of the last row (rows are sorted by day) dated on or
// before day.
func gradeOn(rows []ScorecardDay, day time.Time) (string, bool) {
	grade, found := "", false
	for _, r := range rows {
		if r.Day.After(day) {
			break
		}
		grade, found = r.Grade, true
	}
	return grade, found
}

func mixRow(day time.Time, nodes int, counts map[string]int) MixRow {
	grades := append(Grades(), UnrecognisedValue())
	by := make([]GradeCount, 0, len(grades))
	for _, g := range grades {
		by = append(by, GradeCount{Grade: g, Nodes: counts[g]})
	}
	share := float64(counts["PROVISIONAL"]) / float64(nodes)
	return MixRow{Day: day, Nodes: nodes, ByGrade: by, ProvisionalShare: &share}
}
