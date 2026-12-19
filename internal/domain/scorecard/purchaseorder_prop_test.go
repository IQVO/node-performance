package scorecard

import (
	"testing"
	"time"

	"pgregory.net/rapid"
)

// genFactsInstant is a zero instant (not seen yet) or one of a few real ones.
func genFactsInstant(t *rapid.T, label string) time.Time {
	if rapid.Bool().Draw(t, label+"Zero") {
		return time.Time{}
	}
	return base.Add(time.Duration(rapid.IntRange(-3, 3).Draw(t, label)) * time.Hour)
}

func genFacts(t *rapid.T, label string) PurchaseOrderFacts {
	return PurchaseOrderFacts{
		PoNumber: rapid.SampledFrom([]string{"po-1", "po-2"}).Draw(t, label+"Po"), NodeID: NodeID(rapid.SampledFrom([]string{"n-1", "n-2"}).Draw(t, label+"Node")),
		IssuedAt: genFactsInstant(t, label+"Issued"), AckBy: genFactsInstant(t, label+"AckBy"), RequiredShipBy: genFactsInstant(t, label+"ShipBy"),
	}
}

// TestPurchaseOrderFactsMergeProp: Merge only fills (a known instant is never erased or
// overwritten, an unknown one takes the newer value), keeps the identity of the stored
// facts, is idempotent, has the empty facts as a right identity, and the judgement flags
// follow the instants they need.
func TestPurchaseOrderFactsMergeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		f, newer := genFacts(t, "f"), genFacts(t, "n")
		got := f.Merge(newer)
		pick := func(old, nw time.Time) time.Time {
			if old.IsZero() {
				return nw
			}
			return old
		}
		want := PurchaseOrderFacts{
			PoNumber: f.PoNumber, NodeID: f.NodeID,
			IssuedAt: pick(f.IssuedAt, newer.IssuedAt), AckBy: pick(f.AckBy, newer.AckBy), RequiredShipBy: pick(f.RequiredShipBy, newer.RequiredShipBy),
		}
		if got != want {
			t.Fatalf("%+v.Merge(%+v) = %+v, want %+v", f, newer, got, want)
		}
		if got.Merge(newer) != got || f.Merge(PurchaseOrderFacts{}) != f || f.Merge(f) != f {
			t.Fatalf("Merge is not idempotent / has no identity on %+v, %+v", f, newer)
		}
		if got.CanJudgeAck() != (!got.IssuedAt.IsZero() && !got.AckBy.IsZero()) || got.CanJudgeHandover() != !got.RequiredShipBy.IsZero() {
			t.Fatalf("judgement flags of %+v: ack %t handover %t", got, got.CanJudgeAck(), got.CanJudgeHandover())
		}
	})
}
