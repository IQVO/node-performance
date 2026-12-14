//go:build integration

package kafka

// A consumer group that joins while its topic does not exist yet must pick the
// topic up once it appears, without a restart (ADR 0016). Every consumer shape
// of this repo starts BEFORE its topics exist (the broker is described in
// topic_wait_broker_integration_test.go); the topics and one valid event per
// consumer appear ~3 s later; each effect must land.

import (
	"context"
	"errors"
	"testing"
	"time"
)

// runLate starts run, which must return the context error once stopped, and
// stops it again on cleanup.
func runLate(ctx context.Context, t *testing.T, name string, run func(context.Context) error) {
	t.Helper()
	runCtx, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- run(runCtx) }()
	t.Cleanup(func() {
		stop()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("%s stopped with %v, want a clean stop", name, err)
			}
		case <-time.After(15 * time.Second):
			t.Errorf("%s did not stop after cancellation", name)
		}
	})
}

// TestConsumersPickUpTopicsCreatedAfterStart is the red-first evidence for the
// six OLTP consumers NewConsumers builds (one reader each, one topic each).
func TestConsumersPickUpTopicsCreatedAfterStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	brokers := startBrokerNoAutoCreate(ctx, t)
	r := newRig()
	groups := Groups{VendorConnectivity: "late-g1", ShippingAndTracking: "late-g2", DeliveryPromise: "late-g3", OfferAvailability: "late-g4", NodeTopology: "late-g5", SellerInbound: "late-g6"}
	consumers := NewConsumers(brokers, groups, r.intake, nil)
	for _, c := range consumers {
		c.Retry = RetryPolicy{Initial: 10 * time.Millisecond, Max: 50 * time.Millisecond}
		t.Cleanup(func() { _ = c.Close() })
		runLate(ctx, t, c.Name, c.Run)
	}

	time.Sleep(3 * time.Second) // every consumer has joined (or is waiting): none of the six topics exists
	for _, c := range consumers {
		createTopicAndWaitForLeader(ctx, t, brokers[0], c.Topic)
	}
	// The shipping event needs its purchase order: it goes after the vendor
	// consumer has applied the issue (a handover before it is transient).
	po := map[string]any{"poNumber": "po-1", "nodeId": "n1", "requiredShipBy": at(1800), "ackBy": at(600)}
	for _, m := range []struct {
		topic, id, typ string
		data           any
	}{
		{VendorConnectivityTopic, "late-1", TypePurchaseOrderIssued, po},
		{DeliveryPromiseTopic, "late-2", TypePromiseKept, map[string]any{"nodeId": "n1", "deliveredAt": at(5)}},
		{OfferAvailabilityTopic, "late-3", TypeInventoryFeedApplied, map[string]any{"nodeId": "n1", "appliedAt": at(7)}},
		{NodeTopologyTopic, "late-4", TypeNodeRegistered, map[string]any{"nodeId": "n1"}},
		{SellerInboundTopic, "late-5", TypeInboundShipmentShipped, map[string]any{"nodeId": "n1", "shipmentId": "shp-1", "shippedAt": at(9)}},
	} {
		publishOne(ctx, t, brokers, m.topic, event(t, m.id, m.typ, m.data))
	}
	waitFor(ctx, t, "five of the six consumers picked their topics up after they appeared", func() bool { return r.store.Counts().Processed == 5 })
	publishOne(ctx, t, brokers, ShippingAndTrackingTopic, event(t, "late-6", TypePackageHandedOver, map[string]any{"poNumber": "po-1", "nodeId": "n1", "handedOverAt": at(1700)}))
	waitFor(ctx, t, "the shipping consumer picked its topic up after it appeared", func() bool { return r.store.Counts().Processed == 6 })
}

// TestAnalyticsConsumerPicksUpTopicsCreatedAfterStart is the red-first evidence
// for the projector's consumer: ONE reader on TWO topics, so the group may join
// only once BOTH exist (the second appears 3 s after the first).
func TestAnalyticsConsumerPicksUpTopicsCreatedAfterStart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	brokers := startBrokerNoAutoCreate(ctx, t)
	proj := &fakeProjection{}
	c := NewAnalyticsConsumer(brokers, "late-analytics-group", proj, nil)
	c.Retry = RetryPolicy{Initial: 10 * time.Millisecond, Max: 50 * time.Millisecond}
	t.Cleanup(func() { _ = c.Close() })
	runLate(ctx, t, "analytics consumer", c.Run)

	time.Sleep(3 * time.Second)
	createTopicAndWaitForLeader(ctx, t, brokers[0], OwnEventsTopic)
	time.Sleep(3 * time.Second) // the analytics topic is still missing
	createTopicAndWaitForLeader(ctx, t, brokers[0], OwnAnalyticsTopic)
	publishOne(ctx, t, brokers, OwnEventsTopic, ownEvent(t, "events", "NodeScorecardUpdated", "node-1:30d", scorecardData(nil)))
	waitFor(ctx, t, "the analytics consumer picked the topics up after they appeared", func() bool {
		proj.mu.Lock()
		defer proj.mu.Unlock()
		return len(proj.events) == 1
	})
}
