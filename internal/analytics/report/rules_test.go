package report_test

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

var t0 = time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)

func valid(kind report.Kind) report.Event {
	e := report.Event{Kind: kind, EventID: "e1", At: t0, OccurredAt: t0, NodeID: "node-1", Window: "30d"}
	switch kind {
	case report.KindScorecardUpdated:
		e.Grade, e.OnTimeHandoverRate, e.LateAckRate, e.RejectRate, e.ExpiryRate, e.PromiseKeptRate = "B", 0.96, 0.02, 0.01, 0.004, 0.95
		e.FeedFreshnessP95Minutes, e.Observations = 38, 1874
	case report.KindTierChanged:
		e.Window, e.Tier, e.Eligible, e.Metric, e.Value, e.Threshold = "7d", "SAME_DAY", false, "onTimeHandoverRate", 0.88, 0.9
	case report.KindThresholdBreached:
		e.Window, e.Metric, e.Value, e.Threshold = "7d", "rejectRate", 0.08, 0.05
	}
	return e
}

func TestKindsListsTheThreeProjectedFacts(t *testing.T) {
	want := []report.Kind{"NodeScorecardUpdated", "NodeTierEligibilityChanged", "NodeThresholdBreached"}
	if got := report.Kinds(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Kinds() = %v, want %v", got, want)
	}
}

func TestEveryKindValidatesWhenComplete(t *testing.T) {
	for _, k := range report.Kinds() {
		if err := valid(k).Validate(); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
}

func TestValidateNamesTheFirstMissingField(t *testing.T) {
	long := strings.Repeat("n", 129)
	cases := []struct {
		name string
		kind report.Kind
		mut  func(*report.Event)
	}{
		{"id", report.KindScorecardUpdated, func(e *report.Event) { e.EventID = "" }},
		{"time", report.KindScorecardUpdated, func(e *report.Event) { e.At = time.Time{} }},
		{"node_id", report.KindScorecardUpdated, func(e *report.Event) { e.NodeID = "" }},
		{"node_id", report.KindScorecardUpdated, func(e *report.Event) { e.NodeID = long }},
		{"the business instant", report.KindScorecardUpdated, func(e *report.Event) { e.OccurredAt = time.Time{} }},
		{"a known window", report.KindScorecardUpdated, func(e *report.Event) { e.Window = "90d" }},
		{"grade", report.KindScorecardUpdated, func(e *report.Event) { e.Grade = "" }},
		{"onTimeHandoverRate in [0,1]", report.KindScorecardUpdated, func(e *report.Event) { e.OnTimeHandoverRate = 1.2 }},
		{"lateAckRate in [0,1]", report.KindScorecardUpdated, func(e *report.Event) { e.LateAckRate = -0.1 }},
		{"rejectRate in [0,1]", report.KindScorecardUpdated, func(e *report.Event) { e.RejectRate = math.NaN() }},
		{"expiryRate in [0,1]", report.KindScorecardUpdated, func(e *report.Event) { e.ExpiryRate = math.Inf(1) }},
		{"promiseKeptRate in [0,1]", report.KindScorecardUpdated, func(e *report.Event) { e.PromiseKeptRate = 2 }},
		{"feedFreshnessP95Minutes", report.KindScorecardUpdated, func(e *report.Event) { e.FeedFreshnessP95Minutes = -1 }},
		{"observations", report.KindScorecardUpdated, func(e *report.Event) { e.Observations = -1 }},
		{"a known window", report.KindTierChanged, func(e *report.Event) { e.Window = "" }},
		{"tier", report.KindTierChanged, func(e *report.Event) { e.Tier = "" }},
		{"metric", report.KindTierChanged, func(e *report.Event) { e.Metric = "" }},
		{"value", report.KindTierChanged, func(e *report.Event) { e.Value = math.NaN() }},
		{"threshold", report.KindTierChanged, func(e *report.Event) { e.Threshold = -1 }},
		{"metric", report.KindThresholdBreached, func(e *report.Event) { e.Metric = "" }},
		{"value", report.KindThresholdBreached, func(e *report.Event) { e.Value = -0.5 }},
		{"threshold", report.KindThresholdBreached, func(e *report.Event) { e.Threshold = math.Inf(-1) }},
		{"a known window", report.KindThresholdBreached, func(e *report.Event) { e.Window = "1d" }},
	}
	for _, c := range cases {
		e := valid(c.kind)
		c.mut(&e)
		err := e.Validate()
		if !errors.Is(err, report.ErrInvalidEvent) || !strings.Contains(err.Error(), c.name+" is required") {
			t.Errorf("%s with %s: err = %v", c.kind, c.name, err)
		}
	}
	e := valid(report.KindScorecardUpdated)
	e.Kind = "Other"
	if err := e.Validate(); !errors.Is(err, report.ErrInvalidEvent) {
		t.Errorf("unknown kind accepted: %v", err)
	}
}

func TestValidateAcceptsTheBoundaries(t *testing.T) {
	e := valid(report.KindScorecardUpdated)
	e.OnTimeHandoverRate, e.LateAckRate, e.RejectRate, e.ExpiryRate, e.PromiseKeptRate = 0, 1, 0, 1, 0
	e.FeedFreshnessP95Minutes, e.Observations, e.Window, e.NodeID = 0, 0, "7d", strings.Repeat("n", 128)
	if err := e.Validate(); err != nil {
		t.Fatalf("boundaries rejected: %v", err)
	}
	b := valid(report.KindThresholdBreached)
	b.Value, b.Threshold = 0, 0
	if err := b.Validate(); err != nil {
		t.Fatalf("zero breach rejected: %v", err)
	}
	b.Value = 1500 // feedFreshnessP95Minutes is in minutes, not a rate
	if err := b.Validate(); err != nil {
		t.Fatalf("a minutes breach rejected: %v", err)
	}
}

func TestNormalizersKeepTheVocabulary(t *testing.T) {
	for _, g := range []string{"A", "B", "C", "D", "PROVISIONAL"} {
		must(t, report.NormalizeGrade(g) == g, "grade %s not kept", g)
	}
	for _, tier := range []string{"SAME_DAY", "NEXT_DAY"} {
		must(t, report.NormalizeTier(tier) == tier, "tier %s not kept", tier)
	}
	for _, m := range []string{"onTimeHandoverRate", "lateAckRate", "rejectRate", "expiryRate", "promiseKeptRate", "feedFreshnessP95Minutes"} {
		must(t, report.NormalizeMetric(m) == m, "metric %s not kept", m)
	}
}

func TestNormalizersFoldTheRest(t *testing.T) {
	u := report.UnrecognisedValue()
	must(t, u == "UNRECOGNISED", "unrecognised = %q", u)
	must(t, report.NormalizeGrade("E") == u && report.NormalizeGrade("") == u && report.NormalizeGrade("a") == u, "an unknown grade must be UNRECOGNISED")
	must(t, report.NormalizeTier("SAME_HOUR") == u && report.NormalizeMetric("customerName") == u, "an unknown tier or metric must be UNRECOGNISED")
}

func TestWindowsAndTiers(t *testing.T) {
	must(t, reflect.DeepEqual(report.Windows(), []string{"7d", "30d"}), "windows = %v", report.Windows())
	must(t, report.ValidWindow("7d") && report.ValidWindow("30d") && !report.ValidWindow("1d"), "ValidWindow")
	must(t, reflect.DeepEqual(report.Tiers(), []string{"SAME_DAY", "NEXT_DAY"}), "tiers = %v", report.Tiers())
}
