package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sort"
	"testing"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/node-performance/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/node-performance/internal/analytics/report"
	"github.com/claudioed/node-performance/internal/application/usecases"
)

// consumedTypes is every CloudEvents type the six consumers dispatch on, plus
// one they must ignore, sorted so a fuzz index is stable. The fuzzer picks one
// by index so a mutated payload reaches every decode path, not just the
// "unknown type" early return.
func consumedTypes() []string {
	set := map[string]bool{"com.retailnetwork.logistics.somebody.else.Unrelated": true}
	for _, h := range []map[string]HandlerFunc{
		VendorHandlers(usecases.Intake{}, nil), ShippingHandlers(usecases.Intake{}, nil),
		DeliveryPromiseHandlers(usecases.Intake{}, nil), OfferAvailabilityHandlers(usecases.Intake{}, nil),
		NodeTopologyHandlers(usecases.Intake{}, nil), SellerInboundHandlers(usecases.Intake{}, nil),
	} {
		for typ := range h {
			set[typ] = true
		}
	}
	out := make([]string, 0, len(set))
	for typ := range set {
		out = append(out, typ)
	}
	sort.Strings(out)
	return out
}

// fuzzRig is the real intake use cases over the in-memory store (which never
// fails) with the six consumers on top, and one valid purchase order already
// known so an acknowledgement or a handover of "po-1" can be judged.
func fuzzRig() []*Consumer {
	r := newRig()
	lg := quiet()
	mk := func(topic string, h func(usecases.Intake, *slog.Logger) map[string]HandlerFunc) *Consumer {
		return &Consumer{Name: "fuzz", Topic: topic, Handlers: h(r.intake, lg), Logger: lg}
	}
	return []*Consumer{
		mk(VendorConnectivityTopic, VendorHandlers), mk(ShippingAndTrackingTopic, ShippingHandlers),
		mk(DeliveryPromiseTopic, DeliveryPromiseHandlers), mk(OfferAvailabilityTopic, OfferAvailabilityHandlers),
		mk(NodeTopologyTopic, NodeTopologyHandlers), mk(SellerInboundTopic, SellerInboundHandlers),
	}
}

// envelope is a well-formed CloudEvents 1.0 structured-mode message around data.
func fuzzEnvelope(id, typ, subject string, data []byte) []byte {
	env := map[string]any{
		"specversion": "1.0", "id": id, "source": "/retailnetwork/fuzz", "type": typ,
		"time": "2026-10-23T12:00:00Z", "datacontenttype": "application/json",
	}
	if subject != "" {
		env["subject"] = subject
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return nil
	}
	return b
}

// acceptableOutcome is the consumer contract with never-failing stores: nil
// (applied, duplicate, ignored, skipped) or errPoison (a deterministic problem,
// dead-lettered at once). The ONE other legitimate outcome is
// usecases.ErrPurchaseOrderUnknown: an acknowledgement or handover can arrive
// before the purchase order it refers to, so it is retried with bounded backoff
// and then dead-lettered (recorded as an Observation in PBT.md).
func acceptableOutcome(err error) bool {
	return err == nil || errors.Is(err, errPoison) || errors.Is(err, usecases.ErrPurchaseOrderUnknown)
}

const issuedPO = `{"poNumber":"po-1","nodeId":"n1","requiredShipBy":"2026-10-24T12:00:00Z","ackBy":"2026-10-23T18:00:00Z"}`

// FuzzConsumersHandleEventData: a well-formed CloudEvent envelope around ANY
// data payload never panics a consumer and ends in an acceptable outcome.
func FuzzConsumersHandleEventData(f *testing.F) {
	types := consumedTypes()
	index := func(t string) uint8 { return uint8(sort.SearchStrings(types, t)) }
	f.Add(index(TypePurchaseOrderIssued), "ev-1", []byte(issuedPO))
	f.Add(index(TypePurchaseOrderAccepted), "ev-2", []byte(`{"poNumber":"po-1","nodeId":"n1","acceptedAt":"2026-10-23T13:00:00Z"}`))
	f.Add(index(TypePackageHandedOver), "ev-3", []byte(`{"poNumber":"po-9","nodeId":"n1","handedOverAt":"2026-10-23T13:00:00Z"}`))
	f.Add(index(TypePromiseBroken), "ev-4", []byte(`{"nodeId":"n1","deliveredAt":"2026-10-23T13:00:00Z","cause":"LATE"}`))
	f.Add(index(TypePromiseKept), "ev-5", []byte(`{"nodeId":"bad:id","deliveredAt":"x"}`))
	f.Add(index(TypeInventoryFeedApplied), "ev-6", []byte(`null`))
	f.Add(index(TypeInboundReceiptSubmitted), "ev-7", []byte(`{"nodeId":"n1","cartons":[{"status":"OK"}]}`))
	f.Add(index(TypeNodeRegistered), "", []byte(`[]`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, id string, data []byte) {
		typ := types[int(typeIdx)%len(types)]
		raw := fuzzEnvelope(id, typ, "", data)
		if raw == nil {
			t.Skip()
		}
		consumers := fuzzRig()
		seed := fuzzEnvelope("seed-po", TypePurchaseOrderIssued, "", []byte(issuedPO))
		for _, c := range consumers {
			if err := c.HandleMessage(context.Background(), seed); err != nil {
				t.Fatalf("seeding the purchase order failed: %v", err)
			}
		}
		for _, c := range consumers {
			if err := c.HandleMessage(context.Background(), raw); !acceptableOutcome(err) {
				t.Fatalf("%s: HandleMessage = %v for type %s data %q", c.Topic, err, typ, data)
			}
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes at all on a topic never panic a
// consumer and are skipped (nil): a non-CloudEvent is logged and committed past.
func FuzzConsumersHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"` + TypePromiseKept + `"}`))
	f.Add([]byte(`{"specversion":"1.0","id":"1","source":"/s","type":"` + TypePromiseKept + `","datacontenttype":"application/json","data":"x"}`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, c := range fuzzRig() {
			if err := c.HandleMessage(context.Background(), raw); !acceptableOutcome(err) {
				t.Fatalf("%s: HandleMessage = %v for raw %q", c.Topic, err, raw)
			}
		}
	})
}

// recordingProjection is a never-failing projection that remembers what it applied.
type recordingProjection struct{ got []report.Event }

func (p *recordingProjection) Apply(_ context.Context, e report.Event) (bool, error) {
	p.got = append(p.got, e)
	return true, nil
}

// FuzzAnalyticsConsumerHandleMessage: any of this context's own three event types,
// with any data and any subject, never panics the projector's consumer. With a
// never-failing projection and dead-letter writer the outcome is always nil (skipped,
// projected or dead-lettered), and an event it does project is valid and agrees with
// the subject (`<nodeId>:<window>`).
func FuzzAnalyticsConsumerHandleMessage(f *testing.F) {
	names := []string{"NodeScorecardUpdated", "NodeThresholdBreached", "NodeTierEligibilityChanged", "Unknown"}
	f.Add(uint8(0), "e1", "node-1:30d", []byte(`{"nodeId":"node-1","window":"30d","grade":"B","onTimeHandoverRate":0.9,"observations":60,"computedAt":"2026-11-03T11:30:00Z"}`))
	f.Add(uint8(1), "e2", "node-1:7d", []byte(`{"nodeId":"node-1","window":"7d","metric":"rejectRate","value":0.2,"threshold":0.1}`))
	f.Add(uint8(2), "e3", "node-1:7d", []byte(`{"nodeId":"node-1","window":"7d","tier":"SAME_DAY","eligible":false,"metric":"onTimeHandoverRate","value":0.8,"threshold":0.9,"changedAt":"2026-11-03T11:30:00Z"}`))
	f.Add(uint8(0), "e4", "other:30d", []byte(`{"nodeId":"node-1","window":"30d"}`))
	f.Add(uint8(3), "", "", []byte(`null`))
	f.Fuzz(func(t *testing.T, nameIdx uint8, id, subject string, data []byte) {
		typ := cloudevents.Type(entityScorecard, names[int(nameIdx)%len(names)])
		raw := fuzzEnvelope(id, typ, subject, data)
		if raw == nil {
			t.Skip()
		}
		proj, dlq := &recordingProjection{}, &fakeDLQ{}
		c := analyticsConsumer(proj, dlq, nil)
		if err := c.HandleMessage(context.Background(), kafkago.Message{Topic: OwnEventsTopic, Value: raw}); err != nil {
			t.Fatalf("HandleMessage = %v for type %s subject %q data %q", err, typ, subject, data)
		}
		if len(proj.got) > 0 && len(dlq.got) > 0 {
			t.Fatalf("a message was both projected and dead-lettered")
		}
		for _, e := range proj.got {
			if err := e.Validate(); err != nil {
				t.Fatalf("projected an invalid event: %v", err)
			}
			if e.NodeID+":"+e.Window != subject {
				t.Fatalf("projected %q:%q under subject %q", e.NodeID, e.Window, subject)
			}
		}
	})
}

// FuzzAnalyticsConsumerHandleRawMessage: any bytes never panic and are skipped.
func FuzzAnalyticsConsumerHandleRawMessage(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`garbage`))
	f.Add([]byte{0x00, 0xff, '{'})
	f.Fuzz(func(t *testing.T, raw []byte) {
		proj, dlq := &recordingProjection{}, &fakeDLQ{}
		c := analyticsConsumer(proj, dlq, nil)
		if err := c.HandleMessage(context.Background(), kafkago.Message{Topic: OwnAnalyticsTopic, Value: raw}); err != nil {
			t.Fatalf("HandleMessage = %v for raw %q", err, raw)
		}
	})
}
