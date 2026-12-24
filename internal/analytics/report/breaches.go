package report

import (
	"cmp"
	"slices"
	"time"
)

// BreachRow is one UTC day of one metric in the threshold-breach report.
type BreachRow struct {
	Day           time.Time
	Metric        string
	Breaches      int
	NodesAffected int
	// TopNodes lists at most MaxTopNodes nodes, most breaches first (ties by
	// node id); BreachesOther counts the breaches of the nodes left out.
	TopNodes      []KindCount
	BreachesOther int
}

// BreachRows folds the per-node counts into rows ordered by day then metric
// (the asyncapi's order, an unknown metric last). The result is never nil.
func BreachRows(days []BreachDay) []BreachRow {
	type key struct {
		day    int64
		metric string
	}
	type group struct {
		day    time.Time
		byNode map[string]int
	}
	acc := map[key]*group{}
	for _, b := range days {
		k := key{b.Day.Unix(), b.Metric}
		if acc[k] == nil {
			acc[k] = &group{day: b.Day.UTC(), byNode: map[string]int{}}
		}
		acc[k].byNode[b.NodeID] += b.Count
	}
	out := make([]BreachRow, 0, len(acc))
	for k, g := range acc {
		counts := make([]KindCount, 0, len(g.byNode))
		total := 0
		for node, n := range g.byNode {
			counts = append(counts, KindCount{Kind: node, Count: n})
			total += n
		}
		top, other := BoundKinds(counts, MaxTopNodes())
		out = append(out, BreachRow{Day: g.day, Metric: k.metric, Breaches: total, NodesAffected: len(counts), TopNodes: top, BreachesOther: other})
	}
	slices.SortFunc(out, func(a, b BreachRow) int {
		return cmp.Or(a.Day.Compare(b.Day), cmp.Compare(rank(a.Metric, Metrics()), rank(b.Metric, Metrics())), cmp.Compare(a.Metric, b.Metric))
	})
	return out
}
