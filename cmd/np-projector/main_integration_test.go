//go:build integration

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	inboundkafka "github.com/claudioed/node-performance/internal/adapters/inbound/kafka"
	"github.com/claudioed/node-performance/internal/adapters/outbound/analyticsstore"
	outboundkafka "github.com/claudioed/node-performance/internal/adapters/outbound/kafka"
	"github.com/claudioed/node-performance/internal/domain/scorecard"
	"github.com/claudioed/node-performance/internal/domain/shared"
	"github.com/claudioed/node-performance/internal/testing/kafkatest"
	"github.com/claudioed/node-performance/internal/testing/pgtest"
)

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().String()
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The real entry point: env -> embedded analytical migrations on an EMPTY
// database -> /readyz -> the consumer projects the two events the real outbox
// encoder wrote to the real events and analytics topics -> a cancelled context
// drains to a clean exit.
func TestProjectorBootsMigratesProjectsAndStopsCleanly(t *testing.T) {
	url := pgtest.EmptyURL(t)
	brokers := kafkatest.Brokers(t)
	kafkatest.CreateTopic(t, inboundkafka.OwnEventsTopic)
	kafkatest.CreateTopic(t, inboundkafka.OwnAnalyticsTopic)
	at := time.Date(2026, 11, 3, 11, 0, 0, 0, time.UTC)
	ids := []string{"evt-itest-1", "evt-itest-2"}
	enc := &outboundkafka.Encoder{NewID: func() string { id := ids[0]; ids = ids[1:]; return id }}
	w := &kafkago.Writer{Addr: kafkago.TCP(brokers...), RequiredAcks: kafkago.RequireAll}
	defer func() { _ = w.Close() }()
	for _, ev := range []shared.Event{
		scorecard.NodeScorecardUpdated{Header: shared.Header{Version: 1, At: at}, NodeID: "node-itest", Window: scorecard.Window30d, State: scorecard.StateGraded,
			Grade: scorecard.GradeB, Metrics: scorecard.Metrics{OnTimeHandoverRate: 0.96, LateAckRate: 0.02, RejectRate: 0.01, ExpiryRate: 0.004, PromiseKeptRate: 0.95, FeedFreshnessP95Minutes: 38, Observations: 120}, ComputedAt: at},
		scorecard.NodeThresholdBreached{Header: shared.Header{Version: 2, At: at}, NodeID: "node-itest", Window: scorecard.Window7d, Metric: scorecard.MetricOnTimeHandoverRate, Value: 0.88, Threshold: 0.9},
	} {
		m, err := enc.Encode(ev)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.WriteMessages(context.Background(), kafkago.Message{Topic: m.Topic, Key: m.Key, Value: m.Value}); err != nil {
			t.Fatal(err)
		}
	}

	addr := freeAddr(t)
	env := map[string]string{"ANALYTICS_DATABASE_URL": url, "KAFKA_BROKERS": brokers[0], "ADMIN_ADDR": addr, "LOG_LEVEL": "error",
		"ANALYTICS_CONSUMER_GROUP": fmt.Sprintf("np-projector-itest-%d", time.Now().UnixNano())}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, func(k string) string { return env[k] }) }()
	t.Cleanup(cancel)

	waitUntil(t, "/readyz 200", func() bool {
		resp, err := http.Get("http://" + addr + "/readyz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	pool, err := analyticsstore.NewPool(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	waitUntil(t, "both facts projected", func() bool {
		var scorecards, breaches int
		err := pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM scorecard_observations WHERE node_id = 'node-itest' AND grade = 'B'),
			(SELECT count(*) FROM threshold_breaches WHERE node_id = 'node-itest')`).Scan(&scorecards, &breaches)
		return err == nil && scorecards == 1 && breaches == 1
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("a cancelled projector must drain cleanly, got %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the projector did not stop")
	}
}
