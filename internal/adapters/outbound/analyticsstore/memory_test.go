package analyticsstore_test

import (
	"errors"
	"testing"

	"github.com/claudioed/node-performance/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/node-performance/internal/analytics/report"
)

func isRejected(err error) bool { return errors.Is(err, report.ErrRejected) }

func TestMemoryStoreHoldsTheContract(t *testing.T) {
	runContract(t, func(*testing.T) store { return analyticsstore.NewMemoryStore() })
}

func TestMemoryStoreFailReturnsTheErrorOnceThenWorks(t *testing.T) {
	m := analyticsstore.NewMemoryStore()
	boom := errors.New("boom")
	m.Fail = boom
	e := report.Event{Kind: report.KindThresholdBreached, EventID: "e", NodeID: "n", Window: "7d", Metric: "rejectRate", At: nov3, OccurredAt: nov3}
	if _, err := m.Apply(ctx, e); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if applied, err := m.Apply(ctx, e); err != nil || !applied {
		t.Fatalf("second apply: %v %v", applied, err)
	}
	if err := m.Ping(ctx); err != nil {
		t.Fatal(err)
	}
}
