package usecases_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/node-performance/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/node-performance/internal/adapters/outbound/kafka"
	"github.com/claudioed/node-performance/internal/application/usecases"
	"github.com/claudioed/node-performance/internal/domain/scorecard"
	"github.com/claudioed/node-performance/internal/domain/shared"
)

// The model-based test of the application layer: every intake use case, the CloudEvents-id
// inbox (a redelivery is a duplicate and changes nothing), a refusal rolled back by the unit
// of work (it can be redelivered later and then apply), and Recompute.Run, driven in random
// order over the in-memory store.
//
// The model holds its own inbox, purchase order facts (fill-only merge), inbound shipments
// and receipts, and judges every observation itself from the documented rules (late in the
// last tenth of the ack window, on time up to requiredShipBy, ADR 0002 A7/A8). The GRADING is
// the NodeScorecard's own, model-tested in the domain package: the model feeds its predicted
// observations to one shadow aggregate per scorecard (both windows of a node) and requires
// the stored scorecard to equal its shadow after every step, and Recompute.Run to append
// exactly the shadows' events, which must encode to CloudEvents 1.0 with the documented
// type, source, subject (scorecardId) and topic.

var (
	svcNodes     = []string{"node-a", "node-b", "node-c"}
	svcPOs       = []string{"po-1", "po-2", "po-3"}
	svcShipments = []string{"shp-1", "shp-2"}
	svcCauses    = []string{"LATE", "LATE_HANDOVER", "VENDOR_REJECT", "ACK_EXPIRED", "LOST", "RETURNED", "SOMETHING_ELSE"}
)

const svcBadNode = "bad:node"

// svcFacts is the model of one purchase order's facts.
type svcFacts struct {
	node                  string
	issued, ackBy, shipBy time.Time
}

// svcPrediction is what the model expects one intake to do.
type svcPrediction struct {
	label   string // applied, duplicate, ignored, invalid, unknown
	outcome usecases.Outcome
	err     error
	node    string
	obs     *scorecard.Observation
	apply   func() // the model update besides the inbox row and the observation
}

// svcCmd is one intake command: its CloudEvents id, the call and the model's prediction
// (computed at call time, so a redelivery is predicted from the state it meets).
type svcCmd struct {
	name    string
	id      string
	po      string // the purchase order an acknowledgement or handover needs
	call    func(ctx context.Context) (usecases.Outcome, error)
	predict func() svcPrediction
}

type svcHarness struct {
	e         env
	cov       *svcCoverage
	enc       *kafka.Encoder
	seq       int
	inbox     map[string]bool
	facts     map[string]svcFacts
	shipments map[string]bool
	receipts  map[string]bool
	shadows   map[string]*scorecard.NodeScorecard
	outboxN   int
	last      *svcCmd
	unknown   []svcCmd // commands refused because their purchase order was not known yet
}

func newSvcHarness(cov *svcCoverage) *svcHarness {
	quiet := func(d *usecases.Deps) { d.Logger = slog.New(slog.NewTextHandler(io.Discard, nil)) }
	return &svcHarness{
		e: newEnv(quiet), cov: cov, enc: &kafka.Encoder{NewID: func() string { return "ce-id" }},
		inbox: map[string]bool{}, facts: map[string]svcFacts{}, shipments: map[string]bool{}, receipts: map[string]bool{},
		shadows: map[string]*scorecard.NodeScorecard{},
	}
}

func (h *svcHarness) now() time.Time { return h.e.clock.Now().UTC() }

func (h *svcHarness) nextID() string {
	h.seq++
	return fmt.Sprintf("ce-%d", h.seq)
}

func (h *svcHarness) ref(id string) usecases.EventRef {
	return usecases.EventRef{ID: id, Type: "com.example.Event", Time: h.now()}
}

// drawAt is an instant around the clock (in whole minutes), now and then a long way back
// (beyond the 30d window) or zero (a missing instant).
func (h *svcHarness) drawAt(t *rapid.T, label string) time.Time {
	switch rapid.IntRange(0, 9).Draw(t, label+"Kind") {
	case 0:
		return time.Time{}
	case 1:
		return h.now().Add(-time.Duration(rapid.IntRange(31*24*60, 60*24*60).Draw(t, label+"Old")) * time.Minute)
	}
	return h.now().Add(time.Duration(rapid.IntRange(-6*24*60, 24*60).Draw(t, label+"Min")) * time.Minute)
}

func (h *svcHarness) drawNode(t *rapid.T) string {
	if rapid.IntRange(0, 11).Draw(t, "badNode") == 0 {
		return svcBadNode
	}
	return rapid.SampledFrom(svcNodes).Draw(t, "node")
}

func validNode(n string) bool {
	_, err := scorecard.NewNodeID(n)
	return err == nil
}

func svcInvalid() svcPrediction {
	return svcPrediction{label: "invalid", err: usecases.ErrInvalidEvent}
}

func svcUnknown() svcPrediction {
	return svcPrediction{label: "unknown", err: usecases.ErrPurchaseOrderUnknown}
}

// svcObserve predicts an observation on node: refused when the instant is missing or the
// node is invalid, otherwise applied.
func svcObserve(node string, o scorecard.Observation) svcPrediction {
	if o.At.IsZero() || !validNode(node) {
		return svcInvalid()
	}
	o.At = shared.Instant(o.At)
	return svcPrediction{label: "applied", outcome: usecases.OutcomeApplied, node: node, obs: &o}
}

// exec runs one command and checks its outcome and the store's row counts against the model.
func (h *svcHarness) exec(t *rapid.T, c svcCmd) svcPrediction {
	var p svcPrediction
	switch {
	case h.inbox[c.id]:
		p = svcPrediction{label: "duplicate", outcome: usecases.OutcomeDuplicate}
	default:
		p = c.predict()
	}
	before := h.e.store.Counts()
	out, err := c.call(context.Background())
	switch {
	case p.err != nil && !errors.Is(err, p.err):
		t.Fatalf("%s %s: err = %v, want %v", c.name, c.id, err, p.err)
	case p.err == nil && err != nil:
		t.Fatalf("%s %s: unexpected error %v", c.name, c.id, err)
	case out != p.outcome:
		t.Fatalf("%s %s: outcome %q, want %q", c.name, c.id, out, p.outcome)
	}
	if p.err == nil && p.label != "duplicate" {
		h.inbox[c.id] = true
		if p.apply != nil {
			p.apply()
		}
		if p.obs != nil {
			h.recordShadow(t, p.node, *p.obs)
		}
	}
	if p.err != nil || p.label == "duplicate" {
		if after := h.e.store.Counts(); after != before {
			t.Fatalf("%s %s (%s) changed the store: %+v -> %+v", c.name, c.id, p.label, before, after)
		}
	}
	h.checkCounts(t)
	h.cov.ran(c.name + ":" + p.label)
	h.last = &c
	return p
}

// recordShadow counts o on both shadow scorecards of node, opening them on its first one.
func (h *svcHarness) recordShadow(t *rapid.T, node string, o scorecard.Observation) {
	for _, w := range scorecard.Windows() {
		id := scorecard.ScorecardID(scorecard.NodeID(node), w)
		sc, ok := h.shadows[id]
		var err error
		if !ok {
			sc, err = scorecard.Open(scorecard.NodeID(node), w, o)
			h.shadows[id] = sc
		} else {
			err = sc.RecordObservation(o)
		}
		if err != nil {
			t.Fatalf("shadow %s refused %+v: %v", id, o, err)
		}
	}
}

func (h *svcHarness) checkCounts(t *rapid.T) {
	c := h.e.store.Counts()
	var versions int64
	for _, sc := range h.shadows {
		versions += sc.Version()
	}
	if c.Processed != len(h.inbox) || c.Facts != len(h.facts) || c.Scorecards != len(h.shadows) ||
		c.Shipments != len(h.shipments) || c.Receipts != len(h.receipts) || c.OutboxEvents != h.outboxN || c.VersionSum != versions {
		t.Fatalf("store counts %+v, model inbox %d facts %d scorecards %d shipments %d receipts %d outbox %d versions %d",
			c, len(h.inbox), len(h.facts), len(h.shadows), len(h.shipments), len(h.receipts), h.outboxN, versions)
	}
}

// ---- the facts commands --------------------------------------------------------------

// mergeFacts is the fill-only rule: a stored instant is never erased or overwritten, and
// the node of the first fact stays.
func (h *svcHarness) mergeFacts(po string, in svcFacts) func() {
	return func() {
		f, ok := h.facts[po]
		if !ok {
			f.node = in.node
		}
		for _, p := range []struct {
			dst *time.Time
			src time.Time
		}{{&f.issued, in.issued}, {&f.ackBy, in.ackBy}, {&f.shipBy, in.shipBy}} {
			if p.dst.IsZero() {
				*p.dst = shared.Instant(p.src)
			}
		}
		h.facts[po] = f
	}
}

func (h *svcHarness) issue(t *rapid.T) {
	id, po, node := h.nextID(), rapid.SampledFrom(svcPOs).Draw(t, "po"), h.drawNode(t)
	r := h.ref(id)
	ackBy, shipBy := h.drawFuture(t, "ackBy"), h.drawFuture(t, "shipBy")
	h.exec(t, svcCmd{name: "issue", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PurchaseOrderIssued(ctx, usecases.PurchaseOrderIssued{Ref: r, PoNumber: po, NodeID: node, AckBy: ackBy, RequiredShipBy: shipBy})
		},
		predict: func() svcPrediction {
			if !validNode(node) {
				return svcInvalid()
			}
			return svcPrediction{label: "applied", outcome: usecases.OutcomeApplied, apply: h.mergeFacts(po, svcFacts{node: node, issued: r.Time, ackBy: ackBy, shipBy: shipBy})}
		},
	})
}

// drawFuture is a deadline after the clock (0 to 2 days, whole minutes) or zero.
func (h *svcHarness) drawFuture(t *rapid.T, label string) time.Time {
	if rapid.IntRange(0, 5).Draw(t, label+"Zero") == 0 {
		return time.Time{}
	}
	return h.now().Add(time.Duration(rapid.IntRange(0, 2*24*60).Draw(t, label)) * time.Minute)
}

func (h *svcHarness) confirm(t *rapid.T) {
	id, po, node := h.nextID(), rapid.SampledFrom(svcPOs).Draw(t, "po"), h.drawNode(t)
	r, shipBy := h.ref(id), h.drawFuture(t, "shipBy")
	h.exec(t, svcCmd{name: "confirm", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.ShipmentConfirmed(ctx, usecases.ShipmentConfirmed{Ref: r, PoNumber: po, NodeID: node, RequiredShipBy: shipBy})
		},
		predict: func() svcPrediction {
			if !validNode(node) {
				return svcInvalid()
			}
			return svcPrediction{label: "applied", outcome: usecases.OutcomeApplied, apply: h.mergeFacts(po, svcFacts{node: node, shipBy: shipBy})}
		},
	})
}

// ---- the observation commands --------------------------------------------------------

// nodeOf is the node an acknowledgement or handover names: its purchase order's, or now and
// then another (the event's own node is the one counted).
func (h *svcHarness) nodeOf(t *rapid.T, po string) string {
	if f, ok := h.facts[po]; ok && rapid.IntRange(0, 4).Draw(t, "ownNode") > 0 {
		return f.node
	}
	return h.drawNode(t)
}

// svcLate is A7: an acknowledgement is late from the last tenth of [issued, ackBy] on.
func svcLate(issued, ackBy, at time.Time) bool {
	window := ackBy.Sub(issued)
	if window < 0 {
		window = 0
	}
	return !at.Before(ackBy.Add(-window / 10))
}

func (h *svcHarness) acknowledge(t *rapid.T) {
	id, po := h.nextID(), rapid.SampledFrom(svcPOs).Draw(t, "po")
	node, rejected := h.nodeOf(t, po), rapid.Bool().Draw(t, "rejected")
	at, r := h.drawAt(t, "ackAt"), h.ref(id)
	if f, ok := h.facts[po]; ok && !f.issued.IsZero() && !f.ackBy.IsZero() && rapid.Bool().Draw(t, "onTheLateBar") {
		// On the bar of the last tenth of the ack window, or a microsecond either side.
		at = f.ackBy.Add(-max(f.ackBy.Sub(f.issued), 0) / 10).Add(time.Duration(rapid.IntRange(-1, 1).Draw(t, "barSide")) * time.Microsecond)
	}
	c := svcCmd{name: "ack", id: id, po: po,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PurchaseOrderAcknowledged(ctx, usecases.PurchaseOrderAcknowledged{Ref: r, PoNumber: po, NodeID: node, At: at, Rejected: rejected})
		},
		predict: func() svcPrediction {
			f, ok := h.facts[po]
			if !ok || f.issued.IsZero() || f.ackBy.IsZero() {
				return svcUnknown()
			}
			kind := scorecard.KindAckAccepted
			if rejected {
				kind = scorecard.KindAckRejected
			}
			return svcObserve(node, scorecard.Observation{SourceEventID: id, Kind: kind, At: at, Late: !at.IsZero() && svcLate(f.issued, f.ackBy, at)})
		},
	}
	if h.exec(t, c).label == "unknown" {
		h.unknown = append(h.unknown, c)
	}
}

func (h *svcHarness) handover(t *rapid.T) {
	id, po := h.nextID(), rapid.SampledFrom(svcPOs).Draw(t, "po")
	node, at, r := h.nodeOf(t, po), h.drawAt(t, "handedAt"), h.ref(id)
	if f, ok := h.facts[po]; ok && !f.shipBy.IsZero() && rapid.Bool().Draw(t, "onTheShipBy") {
		at = f.shipBy.Add(time.Duration(rapid.IntRange(-1, 1).Draw(t, "shipBySide")) * time.Microsecond)
	}
	c := svcCmd{name: "handover", id: id, po: po,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PackageHandedOver(ctx, usecases.PackageHandedOver{Ref: r, PoNumber: po, NodeID: node, HandedOverAt: at})
		},
		predict: func() svcPrediction {
			f, ok := h.facts[po]
			if !ok || f.shipBy.IsZero() {
				return svcUnknown()
			}
			return svcObserve(node, scorecard.Observation{SourceEventID: id, Kind: scorecard.KindHandover, At: at, OnTime: !at.After(f.shipBy)})
		},
	}
	if h.exec(t, c).label == "unknown" {
		h.unknown = append(h.unknown, c)
	}
}

func (h *svcHarness) expire(t *rapid.T) {
	id, node, ackBy := h.nextID(), h.drawNode(t), h.drawAt(t, "expiredAckBy")
	r := h.ref(id)
	h.exec(t, svcCmd{name: "expire", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PurchaseOrderExpired(ctx, usecases.PurchaseOrderExpired{Ref: r, PoNumber: "po-x", NodeID: node, AckBy: ackBy})
		},
		predict: func() svcPrediction {
			return svcObserve(node, scorecard.Observation{SourceEventID: id, Kind: scorecard.KindAckExpired, At: ackBy, Late: true})
		},
	})
}

func (h *svcHarness) promiseKept(t *rapid.T) {
	h.kept(t, h.drawNode(t), h.drawAt(t, "keptAt"))
}

func (h *svcHarness) kept(t *rapid.T, node string, at time.Time) {
	id := h.nextID()
	r := h.ref(id)
	h.exec(t, svcCmd{name: "kept", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PromiseKept(ctx, usecases.PromiseKept{Ref: r, NodeID: node, DeliveredAt: at})
		},
		predict: func() svcPrediction {
			return svcObserve(node, scorecard.Observation{SourceEventID: id, Kind: scorecard.KindPromiseKept, At: at})
		},
	})
}

func (h *svcHarness) promiseBroken(t *rapid.T) {
	h.broken(t, h.drawNode(t), h.drawAt(t, "brokenAt"), rapid.SampledFrom(svcCauses).Draw(t, "cause"))
}

func (h *svcHarness) broken(t *rapid.T, node string, at time.Time, cause string) {
	id := h.nextID()
	r := h.ref(id)
	h.exec(t, svcCmd{name: "broken", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PromiseBroken(ctx, usecases.PromiseBroken{Ref: r, NodeID: node, At: at, Cause: cause})
		},
		predict: func() svcPrediction {
			switch cause {
			case "LATE", "LATE_HANDOVER", "VENDOR_REJECT", "ACK_EXPIRED":
			default: // not node-attributable (A8): acknowledged, nothing counted, even for a bad node
				return svcPrediction{label: "ignored", outcome: usecases.OutcomeIgnored}
			}
			when := at
			if when.IsZero() {
				when = r.Time // no deliveredAt: the CloudEvents time (A3)
			}
			return svcObserve(node, scorecard.Observation{SourceEventID: id, Kind: scorecard.KindPromiseBroken, At: when})
		},
	})
}

func (h *svcHarness) feed(t *rapid.T) {
	id, node, at := h.nextID(), h.drawNode(t), h.drawAt(t, "feedAt")
	r := h.ref(id)
	h.exec(t, svcCmd{name: "feed", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.InventoryFeedApplied(ctx, usecases.InventoryFeedApplied{Ref: r, NodeID: node, AppliedAt: at})
		},
		predict: func() svcPrediction {
			return svcObserve(node, scorecard.Observation{SourceEventID: id, Kind: scorecard.KindFeedApplied, At: at})
		},
	})
}

// ignore is an event this context acknowledges and does nothing with (A4), or an envelope
// without an id or type (refused).
func (h *svcHarness) ignore(t *rapid.T) {
	id := h.nextID()
	r := h.ref(id)
	broken := rapid.IntRange(0, 3).Draw(t, "badEnvelope")
	switch broken {
	case 1:
		r.Type = ""
	case 2:
		r.ID = "with\x00nul"
	case 3:
		r.ID = ""
	}
	h.exec(t, svcCmd{name: "acknowledge", id: r.ID,
		call: func(ctx context.Context) (usecases.Outcome, error) { return h.e.intake.Acknowledge(ctx, r) },
		predict: func() svcPrediction {
			if broken != 0 {
				return svcInvalid()
			}
			return svcPrediction{label: "ignored", outcome: usecases.OutcomeIgnored}
		},
	})
}

// ---- inbound shipments and receipts (first one of a shipment wins) -------------------

func (h *svcHarness) shipped(t *rapid.T) {
	id, shp, node, at := h.nextID(), rapid.SampledFrom(svcShipments).Draw(t, "shipment"), h.drawNode(t), h.drawAt(t, "shippedAt")
	r := h.ref(id)
	h.exec(t, svcCmd{name: "shipped", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.InboundShipmentShipped(ctx, usecases.InboundShipmentShipped{Ref: r, ShipmentID: shp, NodeID: node, ShippedAt: at})
		},
		predict: func() svcPrediction { return h.firstWins(h.shipments, shp, node, at) },
	})
}

func (h *svcHarness) received(t *rapid.T) {
	id, shp, node, at := h.nextID(), rapid.SampledFrom(svcShipments).Draw(t, "shipment"), h.drawNode(t), h.drawAt(t, "receivedAt")
	statuses := rapid.SliceOfN(rapid.SampledFrom([]string{"RECEIVED", "DAMAGED", "MISSING"}), 0, 4).Draw(t, "statuses")
	r := h.ref(id)
	h.exec(t, svcCmd{name: "received", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.InboundReceiptSubmitted(ctx, usecases.InboundReceiptSubmitted{Ref: r, ShipmentID: shp, NodeID: node, ReceivedAt: at, CartonStatuses: statuses})
		},
		predict: func() svcPrediction { return h.firstWins(h.receipts, shp, node, at) },
	})
}

func (h *svcHarness) firstWins(seen map[string]bool, shp, node string, at time.Time) svcPrediction {
	switch {
	case at.IsZero() || !validNode(node):
		return svcInvalid()
	case seen[shp]:
		return svcPrediction{label: "first-wins", outcome: usecases.OutcomeDuplicate}
	}
	return svcPrediction{label: "applied", outcome: usecases.OutcomeApplied, apply: func() { seen[shp] = true }}
}

// ---- redelivery, retries, bulk days and the clock -----------------------------------

// redeliver re-sends the previous command with the same CloudEvents id and payload: once
// applied (or ignored) it is a duplicate that changes nothing; once refused it is refused
// again (the unit of work rolled its inbox row back).
func (h *svcHarness) redeliver(t *rapid.T) {
	if h.last == nil {
		return
	}
	h.exec(t, *h.last)
}

// retryUnknown redelivers an acknowledgement or handover refused because its purchase
// order was not known yet: once the facts arrived, the same event applies.
func (h *svcHarness) retryUnknown(t *rapid.T) {
	if len(h.unknown) == 0 {
		return
	}
	i := rapid.IntRange(0, len(h.unknown)-1).Draw(t, "retry")
	c := h.unknown[i]
	h.unknown = append(h.unknown[:i], h.unknown[i+1:]...)
	if rapid.Bool().Draw(t, "issueFirst") {
		h.issueFull(t, c.po)
	}
	switch p := h.exec(t, c); p.label {
	case "unknown":
		h.unknown = append(h.unknown, c)
	case "applied":
		h.cov.ran("retry:applied") // refused while the facts were missing, applied now
	}
}

// issueFull issues po for a valid node with both deadlines set.
func (h *svcHarness) issueFull(t *rapid.T, po string) {
	id, node := h.nextID(), rapid.SampledFrom(svcNodes).Draw(t, "fullNode")
	r := h.ref(id)
	ackBy, shipBy := h.now().Add(10*time.Hour), h.now().Add(30*time.Hour)
	h.exec(t, svcCmd{name: "issue", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PurchaseOrderIssued(ctx, usecases.PurchaseOrderIssued{Ref: r, PoNumber: po, NodeID: node, AckBy: ackBy, RequiredShipBy: shipBy})
		},
		predict: func() svcPrediction {
			return svcPrediction{label: "applied", outcome: usecases.OutcomeApplied, apply: h.mergeFacts(po, svcFacts{node: node, issued: r.Time, ackBy: ackBy, shipBy: shipBy})}
		},
	})
}

// goodDay counts enough kept promises on one node for a GRADED scorecard, then recomputes.
func (h *svcHarness) goodDay(t *rapid.T) {
	node := rapid.SampledFrom(svcNodes).Draw(t, "goodNode")
	for i := 0; i < scorecard.MinObservations; i++ {
		h.kept(t, node, h.now().Add(-time.Duration(i)*time.Minute))
	}
	h.run(t)
}

// badDay breaks promises and hands packages over late on one node, then recomputes: the
// grade drops, the alert bounds are breached and the 7d scorecard suspends the fast tiers.
func (h *svcHarness) badDay(t *rapid.T) {
	node := rapid.SampledFrom(svcNodes).Draw(t, "badDayNode")
	po := fmt.Sprintf("po-late-%d", h.seq)
	id := h.nextID()
	r := h.ref(id)
	shipBy := h.now().Add(-48 * time.Hour)
	h.exec(t, svcCmd{name: "issue", id: id,
		call: func(ctx context.Context) (usecases.Outcome, error) {
			return h.e.intake.PurchaseOrderIssued(ctx, usecases.PurchaseOrderIssued{Ref: r, PoNumber: po, NodeID: node, RequiredShipBy: shipBy})
		},
		predict: func() svcPrediction {
			return svcPrediction{label: "applied", outcome: usecases.OutcomeApplied, apply: h.mergeFacts(po, svcFacts{node: node, issued: r.Time, shipBy: shipBy})}
		},
	})
	n := rapid.IntRange(5, 12).Draw(t, "badN")
	for i := 0; i < n; i++ {
		h.broken(t, node, h.now().Add(-time.Duration(i)*time.Minute), "LATE")
		hid, at := h.nextID(), h.now().Add(-time.Duration(i)*time.Minute)
		hr := h.ref(hid)
		h.exec(t, svcCmd{name: "handover", id: hid,
			call: func(ctx context.Context) (usecases.Outcome, error) {
				return h.e.intake.PackageHandedOver(ctx, usecases.PackageHandedOver{Ref: hr, PoNumber: po, NodeID: node, HandedOverAt: at})
			},
			predict: func() svcPrediction {
				return svcObserve(node, scorecard.Observation{SourceEventID: hid, Kind: scorecard.KindHandover, At: at, OnTime: !at.After(h.facts[po].shipBy)})
			},
		})
	}
	h.run(t)
}

func (h *svcHarness) tick(t *rapid.T) {
	switch rapid.IntRange(0, 4).Draw(t, "tickKind") {
	case 0:
		h.e.clock.Advance(time.Duration(rapid.IntRange(31, 45).Draw(t, "tickDays")) * 24 * time.Hour)
	default:
		h.e.clock.Advance(time.Duration(rapid.IntRange(0, 3*24*60).Draw(t, "tickMin")) * time.Minute)
	}
}

// ---- Recompute.Run and the published CloudEvents --------------------------------------

// run recomputes every due scorecard: the result, the stored scorecards and the appended
// events must be the shadows'; a second Run at the same instant has nothing to do.
func (h *svcHarness) run(t *rapid.T) {
	now := h.now()
	var want []shared.Event
	due := 0
	for _, id := range sortedKeys(h.shadows) {
		sc := h.shadows[id]
		if sc.DueForRecompute(now) {
			due++
			want = append(want, sc.Recompute(now)...)
		}
	}
	res, err := h.e.recompute.Run(context.Background())
	if err != nil || res != (usecases.RecomputeResult{Recomputed: due, Events: len(want)}) {
		t.Fatalf("Run = %+v, %v; want %d recomputed, %d events", res, err, due, len(want))
	}
	got := h.e.store.Outbox().Events()[h.outboxN:]
	if !reflect.DeepEqual(got, want) && (len(got) != 0 || len(want) != 0) {
		t.Fatalf("Run appended %+v, want %+v", got, want)
	}
	for _, ev := range got {
		h.checkCloudEvent(t, ev)
	}
	h.outboxN += len(got)
	h.cov.ran(fmt.Sprintf("run:due=%t", due > 0))
	if again, err := h.e.recompute.Run(context.Background()); err != nil || again != (usecases.RecomputeResult{}) {
		t.Fatalf("a second Run at %v = %+v, %v; want nothing to do", now, again, err)
	}
	h.checkCounts(t)
}

// checkCloudEvent encodes one appended event as the relay does and decodes it back: a
// CloudEvents 1.0 envelope with the documented type, source, subject, key and topic.
func (h *svcHarness) checkCloudEvent(t *rapid.T, ev shared.Event) {
	msg, err := h.enc.Encode(ev)
	if err != nil {
		t.Fatalf("encode %T: %v", ev, err)
	}
	ce, err := cloudevents.Decode(msg.Value)
	if err != nil {
		t.Fatalf("decode %T: %v", ev, err)
	}
	var name, subject, topic string
	switch e := ev.(type) {
	case scorecard.NodeScorecardUpdated:
		name, subject, topic = "NodeScorecardUpdated", scorecard.ScorecardID(e.NodeID, e.Window), "retailnetwork.node-performance.events"
	case scorecard.NodeThresholdBreached:
		name, subject, topic = "NodeThresholdBreached", scorecard.ScorecardID(e.NodeID, e.Window), "retailnetwork.node-performance.analytics"
	case scorecard.NodeTierEligibilityChanged:
		name, subject, topic = "NodeTierEligibilityChanged", scorecard.ScorecardID(e.NodeID, e.Window), "retailnetwork.node-performance.events"
	default:
		t.Fatalf("unexpected event %T", ev)
	}
	if ce.SpecVersion() != "1.0" || ce.Type() != "com.retailnetwork.partner.node-performance.scorecard."+name ||
		ce.Source() != "/retailnetwork/node-performance" || ce.Subject() != subject || ce.ID() != "ce-id" ||
		msg.Topic != topic || string(msg.Key) != subject || !ce.Time().Equal(ev.OccurredAt()) {
		t.Fatalf("%s encoded as %s %s %s subject %q id %q topic %q key %q time %v", name, ce.SpecVersion(), ce.Type(), ce.Source(), ce.Subject(), ce.ID(), msg.Topic, msg.Key, ce.Time())
	}
	h.cov.ran("event:" + name)
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// check: every stored scorecard is its shadow, and every stored fact is the model's.
func (h *svcHarness) check(t *rapid.T) {
	ctx := context.Background()
	for id, sc := range h.shadows {
		stored, err := h.e.store.Scorecards().Get(ctx, id)
		if err != nil {
			t.Fatalf("scorecard %s: %v", id, err)
		}
		if got, want := stored.Snapshot(), sc.Snapshot(); !reflect.DeepEqual(got, want) {
			t.Fatalf("stored scorecard %s:\n%+v\nwant\n%+v", id, got, want)
		}
	}
	for po, f := range h.facts {
		got, err := h.e.store.Facts().Get(ctx, po)
		want := scorecard.PurchaseOrderFacts{PoNumber: po, NodeID: scorecard.NodeID(f.node), IssuedAt: f.issued, AckBy: f.ackBy, RequiredShipBy: f.shipBy}
		if err != nil || got != want {
			t.Fatalf("facts %s = %+v, %v; want %+v", po, got, err, want)
		}
	}
	h.checkCounts(t)
}

func runServiceModel(t *testing.T, cov *svcCoverage) {
	rapid.Check(t, func(t *rapid.T) {
		h := newSvcHarness(cov)
		single := map[string]func(*rapid.T){
			"issue": h.issue, "confirm": h.confirm, "ack": h.acknowledge, "handover": h.handover, "expire": h.expire,
			"kept": h.promiseKept, "broken": h.promiseBroken, "feed": h.feed, "acknowledge": h.ignore,
			"shipped": h.shipped, "received": h.received,
		}
		actions := map[string]func(*rapid.T){
			"redeliver": h.redeliver, "retryUnknown": h.retryUnknown, "goodDay": h.goodDay, "badDay": h.badDay, "tick": h.tick, "run": h.run,
		}
		for name, act := range single {
			// One single command in three is redelivered at once: the at-least-once
			// delivery every consumer sees.
			actions[name] = func(t *rapid.T) {
				act(t)
				if rapid.IntRange(0, 2).Draw(t, "redeliverNow") == 0 {
					h.redeliver(t)
				}
			}
		}
		cov.repeat(t, actions, h.check)
	})
}

// TestIntakeAndRecomputeServiceModelProp is the model-based test of the use-case layer.
func TestIntakeAndRecomputeServiceModelProp(t *testing.T) { runServiceModel(t, nil) }

// TestIntakeAndRecomputeServiceModelPropCoverage: the generators reach every outcome of
// every intake (applied, duplicate on redelivery, refused, ignored, first-wins), a refused
// event that applies once its purchase order is known, and each published event type. It
// runs at rapid's default 100 checks (gremlins runs it so).
func TestIntakeAndRecomputeServiceModelPropCoverage(t *testing.T) {
	cov := newSvcCoverage()
	runServiceModel(t, cov)
	cov.require(t,
		"issue:applied", "issue:invalid", "issue:duplicate", "confirm:applied", "confirm:invalid",
		"ack:applied", "ack:unknown", "ack:invalid", "ack:duplicate", "handover:applied", "handover:unknown", "handover:invalid",
		"expire:applied", "expire:invalid", "kept:applied", "kept:invalid", "kept:duplicate", "broken:applied", "broken:ignored", "broken:invalid",
		"feed:applied", "feed:invalid", "acknowledge:ignored", "acknowledge:invalid", "acknowledge:duplicate",
		"shipped:applied", "shipped:first-wins", "shipped:invalid", "received:applied", "received:first-wins", "received:invalid",
		"retry:applied", "run:due=true", "run:due=false",
		"event:NodeScorecardUpdated", "event:NodeThresholdBreached", "event:NodeTierEligibilityChanged",
	)
}
