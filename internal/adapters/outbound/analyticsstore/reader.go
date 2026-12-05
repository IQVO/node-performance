package analyticsstore

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

// Reader is the Postgres READER (report.Reader). Every range query filters the
// business instant with `>= from AND < to`, and days are UTC calendar days.
// SQL only selects, picks the last row of a day and counts; every derived
// figure (grade drift, the mix, the provisional share, the bounded node
// breakdown) is computed in internal/analytics/report.
type Reader struct {
	pool *pgxpool.Pool
}

// NewReader constructs a Reader over the (read-only) reports pool.
func NewReader(pool *pgxpool.Pool) *Reader { return &Reader{pool: pool} }

var _ report.Reader = (*Reader)(nil)

const scorecardCols = `node_id, score_window, grade, on_time_handover_rate, late_ack_rate, reject_rate, expiry_rate,
		promise_kept_rate, feed_freshness_p95_minutes, observations, computed_at`

// scorecardDaysSQL: per node, window and UTC day in the range the LAST
// scorecard (ties by event id) and how many were raised that day; when $5 is
// true, per node and window also the newest scorecard before the range (the
// carry-in, Updates 0).
//
//	$1 from, $2 to, $3 node_id ('' = every node), $4 window ('' = both), $5 carry-in
const scorecardDaysSQL = `
	SELECT * FROM (
	SELECT ` + scorecardCols + `, updates FROM (
		SELECT DISTINCT ON (node_id, score_window, day) ` + scorecardCols + `, day,
			count(*) OVER (PARTITION BY node_id, score_window, day)::int AS updates
		FROM (SELECT *, (computed_at AT TIME ZONE 'UTC')::date AS day FROM scorecard_observations
			WHERE computed_at >= $1 AND computed_at < $2 AND ($3 = '' OR node_id = $3) AND ($4 = '' OR score_window = $4)) in_range
		ORDER BY node_id, score_window, day, computed_at DESC, event_id DESC
	) last_of_day
	UNION ALL
	SELECT ` + scorecardCols + `, 0 FROM (
		SELECT DISTINCT ON (node_id, score_window) *
		FROM scorecard_observations
		WHERE $5 AND computed_at < $1 AND ($3 = '' OR node_id = $3) AND ($4 = '' OR score_window = $4)
		ORDER BY node_id, score_window, computed_at DESC, event_id DESC
	) carry
	) u
	ORDER BY node_id COLLATE "C", score_window COLLATE "C", computed_at`

// ScorecardDays implements report.Reader.
func (r *Reader) ScorecardDays(ctx context.Context, q report.ScorecardQuery) ([]report.ScorecardDay, error) {
	return collect(ctx, r.pool, scorecardDaysSQL, func(rows pgx.Rows) (report.ScorecardDay, error) {
		var d report.ScorecardDay
		err := rows.Scan(&d.NodeID, &d.Window, &d.Grade, &d.OnTimeHandoverRate, &d.LateAckRate, &d.RejectRate, &d.ExpiryRate,
			&d.PromiseKeptRate, &d.FeedFreshnessP95Minutes, &d.Observations, &d.ComputedAt, &d.Updates)
		d.ComputedAt = d.ComputedAt.UTC()
		d.Day = d.ComputedAt.Truncate(24 * time.Hour)
		return d, err
	}, q.From, q.To, q.NodeID, q.Window, q.CarryIn)
}

// tierFlipsSQL: per UTC day, tier and direction, the flips.
//
//	$1 from, $2 to, $3 node_id ('' = every node), $4 tier ('' = both)
const tierFlipsSQL = `
	SELECT (changed_at AT TIME ZONE 'UTC')::date AS day, tier, eligible, count(*)::int
	FROM tier_changes
	WHERE changed_at >= $1 AND changed_at < $2 AND ($3 = '' OR node_id = $3) AND ($4 = '' OR tier = $4)
	GROUP BY day, tier, eligible
	ORDER BY day, tier COLLATE "C", eligible`

// TierFlips implements report.Reader.
func (r *Reader) TierFlips(ctx context.Context, q report.TierQuery) ([]report.TierDay, error) {
	return collect(ctx, r.pool, tierFlipsSQL, func(rows pgx.Rows) (report.TierDay, error) {
		var d report.TierDay
		err := rows.Scan(&d.Day, &d.Tier, &d.Eligible, &d.Flips)
		d.Day = d.Day.UTC()
		return d, err
	}, q.From, q.To, q.NodeID, q.Tier)
}

// tierNowSQL: per tier the nodes whose newest flip says ineligible.
//
//	$1 node_id ('' = every node)
const tierNowSQL = `
	SELECT tier, count(*)::int FROM (
		SELECT DISTINCT ON (node_id, tier) tier, eligible
		FROM tier_changes
		WHERE $1 = '' OR node_id = $1
		ORDER BY node_id, tier, changed_at DESC, event_id DESC
	) newest
	WHERE NOT eligible
	GROUP BY tier
	ORDER BY tier COLLATE "C"`

// TierNow implements report.Reader.
func (r *Reader) TierNow(ctx context.Context, nodeID string) ([]report.TierNow, error) {
	return collect(ctx, r.pool, tierNowSQL, func(rows pgx.Rows) (report.TierNow, error) {
		var n report.TierNow
		err := rows.Scan(&n.Tier, &n.Ineligible)
		return n, err
	}, nodeID)
}

// knownNodesSQL: the distinct nodes any scorecard or tier flip named.
//
//	$1 node_id ('' = every node)
const knownNodesSQL = `
	SELECT count(*)::int FROM (
		SELECT node_id FROM scorecard_observations WHERE $1 = '' OR node_id = $1
		UNION
		SELECT node_id FROM tier_changes WHERE $1 = '' OR node_id = $1
	) nodes`

// KnownNodes implements report.Reader.
func (r *Reader) KnownNodes(ctx context.Context, nodeID string) (int, error) {
	var n int
	if err := r.pool.QueryRow(ctx, knownNodesSQL, nodeID).Scan(&n); err != nil {
		return 0, fmt.Errorf("analyticsstore: known nodes: %w", err)
	}
	return n, nil
}

// breachesSQL: per UTC day, normalised metric and node, the breaches.
//
//	$1 from, $2 to, $3 node_id ('' = every node), $4 metric ('' = every metric)
const breachesSQL = `
	SELECT (breached_at AT TIME ZONE 'UTC')::date AS day, metric, node_id, count(*)::int
	FROM threshold_breaches
	WHERE breached_at >= $1 AND breached_at < $2 AND ($3 = '' OR node_id = $3) AND ($4 = '' OR metric = $4)
	GROUP BY day, metric, node_id
	ORDER BY day, metric COLLATE "C", node_id COLLATE "C"`

// Breaches implements report.Reader.
func (r *Reader) Breaches(ctx context.Context, q report.BreachQuery) ([]report.BreachDay, error) {
	return collect(ctx, r.pool, breachesSQL, func(rows pgx.Rows) (report.BreachDay, error) {
		var d report.BreachDay
		err := rows.Scan(&d.Day, &d.Metric, &d.NodeID, &d.Count)
		d.Day = d.Day.UTC()
		return d, err
	}, q.From, q.To, q.NodeID, q.Metric)
}

// LastEventAt implements report.Reader: the newest CloudEvents time among the
// applied events, nil while none was applied.
func (r *Reader) LastEventAt(ctx context.Context) (*time.Time, error) {
	var at *time.Time
	if err := r.pool.QueryRow(ctx, `SELECT max(occurred_at) FROM analytics_processed_events`).Scan(&at); err != nil {
		return nil, fmt.Errorf("analyticsstore: last event: %w", err)
	}
	if at != nil {
		utc := at.UTC()
		at = &utc
	}
	return at, nil
}

// Ping checks the analytical database answers (the reports' /readyz).
func (r *Reader) Ping(ctx context.Context) error { return r.pool.Ping(ctx) }

// collect runs query with args and scans every row; the result is a non-nil
// slice even when empty.
func collect[T any](ctx context.Context, pool *pgxpool.Pool, query string, scan func(pgx.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("analyticsstore: query: %w", err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("analyticsstore: scan: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("analyticsstore: rows: %w", err)
	}
	return out, nil
}
