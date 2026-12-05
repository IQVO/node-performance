//go:build integration

package analyticsstore_test

import (
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	// The fleet sensor TestPostgresIntegrationTestsUseTestcontainers requires the
	// testcontainers postgres import in this package; the database itself comes
	// from internal/testing/pgtest.
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/claudioed/node-performance/internal/adapters/outbound/analyticsstore"
	"github.com/claudioed/node-performance/internal/analytics/report"
	"github.com/claudioed/node-performance/internal/testing/pgtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	pgtest.Shutdown()
	os.Exit(code)
}

// migratedPool returns a writer pool on a fresh, migrated, EMPTY-then-migrated
// database. The migrations run twice: every projector boot runs them, the
// second is a no-op.
func migratedPool(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	url := pgtest.EmptyURL(t)
	for range 2 {
		if err := analyticsstore.RunMigrations(url); err != nil {
			t.Fatalf("migrations: %v", err)
		}
	}
	pool, err := analyticsstore.NewPool(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, url
}

type pgStore struct {
	*analyticsstore.Projection
	*analyticsstore.Reader
}

func TestPostgresStoreContract(t *testing.T) {
	runContract(t, func(t *testing.T) store {
		pool, _ := migratedPool(t)
		return pgStore{analyticsstore.NewProjection(pool), analyticsstore.NewReader(pool)}
	})
}

func TestAnalyticalMigrationsGoUpDownAndUp(t *testing.T) {
	_, url := migratedPool(t)
	if err := analyticsstore.RollbackMigrations(url); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := analyticsstore.RunMigrations(url); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

func countRows(t *testing.T, pool *pgxpool.Pool, table string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// breachEvent is a threshold breach; a test makes the store refuse it with a
// trigger or a CHECK it adds itself.
func breachEvent(id, node string) report.Event {
	return report.Event{Kind: report.KindThresholdBreached, EventID: id, NodeID: node, Window: "7d", Metric: "rejectRate",
		Value: 0.08, Threshold: 0.05, At: nov3, OccurredAt: nov3}
}

// The dedupe mark and the projection are ONE transaction: when the fact
// insert fails, the claim is rolled back too, so the redelivery applies it.
func TestDedupeMarkAndProjectionAreOneTransaction(t *testing.T) {
	pool, _ := migratedPool(t)
	for _, ddl := range []string{
		`CREATE FUNCTION refuse_breach() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'breach refused by test'; END $$`,
		`CREATE TRIGGER refuse_breach BEFORE INSERT ON threshold_breaches FOR EACH ROW EXECUTE FUNCTION refuse_breach()`,
	} {
		if _, err := pool.Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	p := analyticsstore.NewProjection(pool)
	e := breachEvent("evt-atomic", "n1")
	applied, err := p.Apply(ctx, e)
	if err == nil || applied || errors.Is(err, report.ErrRejected) {
		t.Fatalf("a raised exception must be a transient failure: applied=%v err=%v", applied, err)
	}
	if n := countRows(t, pool, "analytics_processed_events"); n != 0 {
		t.Fatalf("the claim survived a failed projection: %d processed rows", n)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER refuse_breach ON threshold_breaches`); err != nil {
		t.Fatal(err)
	}
	if applied, err := p.Apply(ctx, e); err != nil || !applied {
		t.Fatalf("the redelivery must apply: applied=%v err=%v", applied, err)
	}
	if countRows(t, pool, "analytics_processed_events") != 1 || countRows(t, pool, "threshold_breaches") != 1 {
		t.Fatal("the redelivery must leave exactly one mark and one fact")
	}
}

// A store refusal in SQLSTATE class 23 is deterministic (ErrRejected, the
// consumer dead-letters it) and leaves no mark.
func TestIntegrityViolationIsRejected(t *testing.T) {
	pool, _ := migratedPool(t)
	if _, err := pool.Exec(ctx, `ALTER TABLE threshold_breaches ADD CONSTRAINT test_no_bogus CHECK (node_id <> 'BOGUS')`); err != nil {
		t.Fatal(err)
	}
	applied, err := analyticsstore.NewProjection(pool).Apply(ctx, breachEvent("evt-bogus", "BOGUS"))
	if applied || !errors.Is(err, report.ErrRejected) {
		t.Fatalf("applied=%v err=%v; want ErrRejected", applied, err)
	}
	if n := countRows(t, pool, "analytics_processed_events"); n != 0 {
		t.Fatalf("a rejected fact left %d processed rows", n)
	}
}

// An unknown kind is rejected by the writer without touching the database.
func TestAnUnknownKindIsRejectedByTheWriter(t *testing.T) {
	pool, _ := migratedPool(t)
	e := breachEvent("evt-unknown", "n1")
	e.Kind = "Unknown"
	if applied, err := analyticsstore.NewProjection(pool).Apply(ctx, e); applied || !errors.Is(err, report.ErrRejected) {
		t.Fatalf("applied=%v err=%v", applied, err)
	}
	if n := countRows(t, pool, "analytics_processed_events"); n != 0 {
		t.Fatalf("%d processed rows", n)
	}
}

// The schema itself refuses what the report rules refuse: a NaN rate that got
// past a decoder would be a class 23 refusal, not a stored NaN.
func TestTheSchemaRefusesANaNRate(t *testing.T) {
	pool, _ := migratedPool(t)
	_, err := pool.Exec(ctx, `INSERT INTO scorecard_observations VALUES ('x', 'n1', '7d', 'A', 'NaN', 0, 0, 0, 0, 0, 0, now())`)
	if err == nil {
		t.Fatal("the schema stored a NaN rate")
	}
}

func TestReadOnlyPoolRefusesWrites(t *testing.T) {
	_, url := migratedPool(t)
	ro, err := analyticsstore.NewReadOnlyPool(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.Exec(ctx, `INSERT INTO analytics_processed_events (event_id, event_type, occurred_at) VALUES ('x', 'y', now())`); err == nil {
		t.Fatal("the reports pool must refuse a write")
	}
	if err := analyticsstore.NewReader(ro).Ping(ctx); err != nil {
		t.Fatalf("the reports pool must still read: %v", err)
	}
}
