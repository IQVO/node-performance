package report_test

import (
	"reflect"
	"testing"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

func TestBreachRowsPerDayAndMetricWithTheTopFiveNodes(t *testing.T) {
	var in []report.BreachDay
	for i, n := range []string{"n1", "n2", "n3", "n4", "n5", "n6", "n7"} {
		in = append(in, report.BreachDay{Day: day(5), Metric: "rejectRate", NodeID: n, Count: 10 - i}) // 10 9 8 7 6 5 4
	}
	in = append(in,
		report.BreachDay{Day: day(5), Metric: "lateAckRate", NodeID: "n2", Count: 1},
		report.BreachDay{Day: day(4), Metric: "rejectRate", NodeID: "n1", Count: 2},
		report.BreachDay{Day: day(5), Metric: "lateAckRate", NodeID: "n3", Count: 2},
	)
	got := report.BreachRows(in)
	if len(got) != 3 {
		t.Fatalf("rows = %+v", got)
	}
	must(t, got[0].Day.Equal(day(4)) && got[1].Metric == "lateAckRate" && got[2].Metric == "rejectRate", "order: %+v", got)
	l := got[1]
	must(t, l.Breaches == 3 && l.NodesAffected == 2 && l.BreachesOther == 0, "lateAckRate = %+v", l)
	must(t, reflect.DeepEqual(l.TopNodes, []report.KindCount{{Kind: "n3", Count: 2}, {Kind: "n2", Count: 1}}), "lateAckRate nodes = %+v", l.TopNodes)
	r := got[2]
	must(t, r.Breaches == 49 && r.NodesAffected == 7 && r.BreachesOther == 9, "rejectRate = %+v", r)
	must(t, len(r.TopNodes) == 5 && r.TopNodes[0].Kind == "n1" && r.TopNodes[4].Kind == "n5", "rejectRate nodes = %+v", r.TopNodes)
}

func TestBreachRowsEmptyIsNeverNil(t *testing.T) {
	if got := report.BreachRows(nil); got == nil || len(got) != 0 {
		t.Fatalf("empty = %#v", got)
	}
}

func TestBreachRowsSameNodeTwiceInOneGroupAddsUp(t *testing.T) {
	got := report.BreachRows([]report.BreachDay{
		{Day: day(5), Metric: "rejectRate", NodeID: "n1", Count: 1},
		{Day: day(5), Metric: "rejectRate", NodeID: "n1", Count: 2},
	})
	if len(got) != 1 || got[0].Breaches != 3 || got[0].NodesAffected != 1 || got[0].TopNodes[0].Count != 3 {
		t.Fatalf("rows = %+v", got)
	}
}
