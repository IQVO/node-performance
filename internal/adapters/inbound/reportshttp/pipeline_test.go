package reportshttp_test

// The whole read side, in memory, over the REAL bytes: the outbox encoder of
// this service writes the three published facts, the projector's consumer
// decodes them into the analytical twin, and the real reports router answers
// from it. A drift between the encoder's payload and the consumer's decoder
// (the mirror in analytics_decode.go) fails here, not in production.

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	inboundkafka "github.com/claudioed/node-performance/internal/adapters/inbound/kafka"
	"github.com/claudioed/node-performance/internal/adapters/inbound/reportshttp"
	"github.com/claudioed/node-performance/internal/adapters/outbound/analyticsstore"
	outboundkafka "github.com/claudioed/node-performance/internal/adapters/outbound/kafka"
	"github.com/claudioed/node-performance/internal/domain/scorecard"
	"github.com/claudioed/node-performance/internal/domain/shared"
)

func TestEncoderConsumerAndReportsAgreeOnTheThreeFacts(t *testing.T) {
	store := analyticsstore.NewMemoryStore()
	consumer := &inboundkafka.AnalyticsConsumer{Projection: store, DLQ: dropDLQ{t}, Topics: inboundkafka.OwnTopics(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	at := time.Date(2026, 11, 3, 11, 0, 0, 0, time.UTC)
	n := 0
	enc := &outboundkafka.Encoder{NewID: func() string { n++; return "evt-" + string(rune('a'+n)) }}
	graded := scorecard.Metrics{OnTimeHandoverRate: 0.962, LateAckRate: 0.021, RejectRate: 0.012, ExpiryRate: 0.004, PromiseKeptRate: 0.951, FeedFreshnessP95Minutes: 38, Observations: 1874}
	for _, ev := range []shared.Event{
		scorecard.NodeScorecardUpdated{Header: shared.Header{Version: 1, At: at}, NodeID: "node-1", Window: scorecard.Window30d, State: scorecard.StateGraded, Grade: scorecard.GradeB, Metrics: graded, ComputedAt: at},
		scorecard.NodeTierEligibilityChanged{Header: shared.Header{Version: 2, At: at}, NodeID: "node-1", Tier: scorecard.TierSameDay, Eligible: false,
			Metric: scorecard.MetricOnTimeHandoverRate, Value: 0.88, Threshold: 0.9, Window: scorecard.Window7d, ChangedAt: at},
		scorecard.NodeThresholdBreached{Header: shared.Header{Version: 3, At: at}, NodeID: "node-1", Window: scorecard.Window7d, Metric: scorecard.MetricOnTimeHandoverRate, Value: 0.88, Threshold: 0.9},
	} {
		m, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		if err := consumer.HandleMessage(context.Background(), kafkago.Message{Topic: m.Topic, Key: m.Key, Value: m.Value}); err != nil {
			t.Fatalf("%s: %v", ev.EventName(), err)
		}
	}

	srv := &reportshttp.Server{Reader: store, Now: func() time.Time { return at.Add(time.Hour) }}
	target := "?from=2026-11-03&to=2026-11-03"
	_, _, hist := serve(t, srv, http.MethodGet, "/reports/scorecard-history"+target)
	row := hist["rows"].([]any)[0].(map[string]any)
	if row["grade"] != "B" || row["rejectRate"] != 0.012 || row["observations"] != 1874.0 || row["window"] != "30d" {
		t.Fatalf("scorecard-history row = %v", row)
	}
	_, _, mix := serve(t, srv, http.MethodGet, "/reports/grade-mix"+target)
	if r := mix["rows"].([]any)[0].(map[string]any); r["nodes"] != 1.0 {
		t.Fatalf("grade-mix row = %v", r)
	}
	_, _, tiers := serve(t, srv, http.MethodGet, "/reports/tier-eligibility"+target)
	if r := tiers["rows"].([]any)[0].(map[string]any); r["tier"] != "SAME_DAY" || r["suspended"] != 1.0 {
		t.Fatalf("tier-eligibility row = %v", r)
	}
	_, _, breaches := serve(t, srv, http.MethodGet, "/reports/threshold-breaches"+target)
	if r := breaches["rows"].([]any)[0].(map[string]any); r["metric"] != "onTimeHandoverRate" || r["breaches"] != 1.0 {
		t.Fatalf("threshold-breaches row = %v", r)
	}
	_, _, fresh := serve(t, srv, http.MethodGet, "/reports/freshness")
	if fresh["asOf"] != "2026-11-03T11:00:00Z" || fresh["lagSeconds"] != 3600.0 {
		t.Fatalf("freshness = %v", fresh)
	}
}

// dropDLQ fails the test on any dead letter: every fact the service publishes
// must be projectable.
type dropDLQ struct{ t *testing.T }

func (d dropDLQ) WriteMessages(_ context.Context, msgs ...kafkago.Message) error {
	d.t.Errorf("a published fact was dead-lettered: %v", msgs[0].Headers)
	return nil
}
func (d dropDLQ) Close() error { return nil }
