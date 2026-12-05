// Package report is the self-contained read-model region of the analytics read
// side (ADR 0014): the facts the projector folds in, the shape of the first
// reports (scorecard history, grade mix, tier eligibility, threshold breaches),
// the date-range rules, the freshness lag, and the writer/reader ports the
// analytical store implements. It imports no other internal package (arch
// test): the vocabulary below is hand-mirrored from apis/asyncapi.yaml, never
// imported from the domain, so the OLTP model can never leak into the
// projection.
package report

import (
	"context"
	"errors"
	"time"
)

// Kind is which of the three published facts an Event came from. The names are
// the CloudEvents event names (the last segment of `type`).
type Kind string

// The facts of retailnetwork.node-performance.events (the first two) and
// retailnetwork.node-performance.analytics (the third).
const (
	KindScorecardUpdated  Kind = "NodeScorecardUpdated"
	KindTierChanged       Kind = "NodeTierEligibilityChanged"
	KindThresholdBreached Kind = "NodeThresholdBreached"
)

// Kinds lists the projected kinds in the order the asyncapi publishes them.
func Kinds() []Kind {
	return []Kind{KindScorecardUpdated, KindTierChanged, KindThresholdBreached}
}

// Event is one decoded fact ready to project: the union of the three payloads,
// of which only the fields of its Kind are set. It carries ids, codes, rates
// and instants only.
type Event struct {
	Kind    Kind
	EventID string    // CloudEvents id: the idempotency key
	At      time.Time // CloudEvents time: when node-performance raised it (freshness)

	NodeID string
	// OccurredAt is the business instant: computedAt, changedAt, or the
	// CloudEvents time for NodeThresholdBreached (its payload has no instant).
	// The reports bucket days on it.
	OccurredAt time.Time
	Window     string // 7d | 30d

	// NodeScorecardUpdated
	Grade                   string
	OnTimeHandoverRate      float64
	LateAckRate             float64
	RejectRate              float64
	ExpiryRate              float64
	PromiseKeptRate         float64
	FeedFreshnessP95Minutes int
	Observations            int

	// NodeTierEligibilityChanged
	Tier     string
	Eligible bool

	// NodeTierEligibilityChanged and NodeThresholdBreached
	Metric    string
	Value     float64
	Threshold float64
}

// Projection is the WRITER port: Apply records the event id and projects the
// fact in ONE transaction. applied is false when the id was already recorded
// (a replay): nothing changed. An error wrapping ErrRejected is deterministic
// (the store can never accept this event: retry is pointless); any other error
// is transient and the same event may be retried.
type Projection interface {
	Apply(ctx context.Context, e Event) (applied bool, err error)
}

// ErrRejected marks an event the analytical store deterministically refuses
// (a data-exception or integrity-violation class error).
var ErrRejected = errors.New("report: event rejected by the analytical store")

// Query is what every Reader method answers for: the half-open instant range
// [From, To) of the business instants, optionally of one node.
type Query struct {
	Range
	NodeID string // "" = every node
}

// ScorecardQuery asks for the last scorecard of each day. Window "" = both.
// CarryIn adds, per node and window, the newest scorecard BEFORE the range.
type ScorecardQuery struct {
	Query
	Window  string
	CarryIn bool
}

// ScorecardDay is the LAST NodeScorecardUpdated of one node and window on one
// UTC day (by computedAt), and how many were raised that day. A carry-in row
// has a Day before the range and Updates 0.
type ScorecardDay struct {
	NodeID                  string
	Window                  string
	Day                     time.Time
	Grade                   string
	OnTimeHandoverRate      float64
	LateAckRate             float64
	RejectRate              float64
	ExpiryRate              float64
	PromiseKeptRate         float64
	FeedFreshnessP95Minutes int
	Observations            int
	Updates                 int
	ComputedAt              time.Time
}

// TierQuery filters the tier flips. Tier "" = both.
type TierQuery struct {
	Query
	Tier string
}

// TierDay is the number of flips to one eligibility state of one tier on one
// UTC day.
type TierDay struct {
	Day      time.Time
	Tier     string
	Eligible bool
	Flips    int
}

// TierNow is how many nodes are ineligible for a tier now: the nodes whose
// newest NodeTierEligibilityChanged of that tier says eligible = false.
type TierNow struct {
	Tier       string
	Ineligible int
}

// BreachQuery filters the threshold breaches. Metric "" = every metric.
type BreachQuery struct {
	Query
	Metric string
}

// BreachDay is the NodeThresholdBreached count of one node and metric on one
// UTC day.
type BreachDay struct {
	Day    time.Time
	Metric string
	NodeID string
	Count  int
}

// Reader is the READER port. Results are never nil.
type Reader interface {
	ScorecardDays(ctx context.Context, q ScorecardQuery) ([]ScorecardDay, error)
	TierFlips(ctx context.Context, q TierQuery) ([]TierDay, error)
	// TierNow and KnownNodes answer as of now, whatever the report's range.
	TierNow(ctx context.Context, nodeID string) ([]TierNow, error)
	KnownNodes(ctx context.Context, nodeID string) (int, error)
	Breaches(ctx context.Context, q BreachQuery) ([]BreachDay, error)
	// LastEventAt is the CloudEvents time of the newest event the projection
	// applied (nil while it applied none): the basis of the freshness lag.
	LastEventAt(ctx context.Context) (*time.Time, error)
}
