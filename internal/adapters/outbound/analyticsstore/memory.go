package analyticsstore

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

// MemoryStore is the in-memory twin of Projection and Reader, for unit tests
// of the consumer and the reports. contract_test.go runs the SAME suite
// against it and against Postgres, so its behaviour cannot drift from the real
// store. The shipped binaries never construct it.
type MemoryStore struct {
	mu         sync.Mutex
	processed  map[string]time.Time
	scorecards map[string]memScorecard // by event id
	tiers      map[string]memTier
	breaches   map[string]memBreach
	// Fail, when set, is returned by the next Apply (and cleared), to drive
	// the consumer's transient and rejection paths.
	Fail error
}

type memScorecard struct {
	eventID string
	day     report.ScorecardDay
}

type memTier struct {
	eventID, node, tier string
	eligible            bool
	at                  time.Time
}

type memBreach struct {
	node, metric string
	at           time.Time
}

// NewMemoryStore returns an empty twin.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		processed: map[string]time.Time{}, scorecards: map[string]memScorecard{},
		tiers: map[string]memTier{}, breaches: map[string]memBreach{},
	}
}

var (
	_ report.Projection = (*MemoryStore)(nil)
	_ report.Reader     = (*MemoryStore)(nil)
)

// Apply implements report.Projection with the Postgres store's semantics: an
// event the schema's CHECKs would refuse is rejected before anything is
// recorded, a replay is a no-op.
func (m *MemoryStore) Apply(_ context.Context, e report.Event) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Fail != nil {
		err := m.Fail
		m.Fail = nil
		return false, err
	}
	if err := e.Validate(); err != nil {
		return false, fmt.Errorf("%w: %w", report.ErrRejected, err)
	}
	if _, seen := m.processed[e.EventID]; seen {
		return false, nil
	}
	m.processed[e.EventID] = e.At.UTC()
	at := e.OccurredAt.UTC()
	switch e.Kind {
	case report.KindScorecardUpdated:
		m.scorecards[e.EventID] = memScorecard{eventID: e.EventID, day: report.ScorecardDay{
			NodeID: e.NodeID, Window: e.Window, Day: utcDay(at), Grade: report.NormalizeGrade(e.Grade),
			OnTimeHandoverRate: e.OnTimeHandoverRate, LateAckRate: e.LateAckRate, RejectRate: e.RejectRate, ExpiryRate: e.ExpiryRate,
			PromiseKeptRate: e.PromiseKeptRate, FeedFreshnessP95Minutes: e.FeedFreshnessP95Minutes, Observations: e.Observations, ComputedAt: at,
		}}
	case report.KindTierChanged:
		m.tiers[e.EventID] = memTier{eventID: e.EventID, node: e.NodeID, tier: report.NormalizeTier(e.Tier), eligible: e.Eligible, at: at}
	default: // Validate admitted only the breach kind here
		m.breaches[e.EventID] = memBreach{node: e.NodeID, metric: report.NormalizeMetric(e.Metric), at: at}
	}
	return true, nil
}

func utcDay(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

func inRange(rg report.Range, at time.Time) bool { return at.Compare(rg.From) >= 0 && at.Before(rg.To) }

func nodeMatches(filter, node string) bool { return filter == "" || filter == node }

// newer reports whether (at, id) sorts after (otherAt, otherID): the store's
// "newest" is by instant, ties by event id.
func newer(at time.Time, id string, otherAt time.Time, otherID string) bool {
	if !at.Equal(otherAt) {
		return at.After(otherAt)
	}
	return id > otherID
}

// ScorecardDays implements report.Reader.
func (m *MemoryStore) ScorecardDays(_ context.Context, q report.ScorecardQuery) ([]report.ScorecardDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type key struct {
		node, window string
		day          time.Time
	}
	type carryKey struct{ node, window string }
	last := map[key]memScorecard{}
	updates := map[key]int{}
	carry := map[carryKey]memScorecard{}
	for _, s := range m.scorecards {
		d := s.day
		if !nodeMatches(q.NodeID, d.NodeID) || (q.Window != "" && q.Window != d.Window) {
			continue
		}
		switch {
		case inRange(q.Range, d.ComputedAt):
			k := key{d.NodeID, d.Window, d.Day}
			updates[k]++
			keepNewest(last, k, s)
		case q.CarryIn && d.ComputedAt.Before(q.From):
			keepNewest(carry, carryKey{d.NodeID, d.Window}, s)
		}
	}
	out := []report.ScorecardDay{}
	for k, s := range last {
		d := s.day
		d.Updates = updates[k]
		out = append(out, d)
	}
	for _, s := range carry {
		out = append(out, s.day)
	}
	slices.SortFunc(out, func(a, b report.ScorecardDay) int {
		return cmp.Or(cmp.Compare(a.NodeID, b.NodeID), cmp.Compare(a.Window, b.Window), a.ComputedAt.Compare(b.ComputedAt))
	})
	return out, nil
}

// keepNewest stores s under k unless a newer scorecard is already there.
func keepNewest[K comparable](into map[K]memScorecard, k K, s memScorecard) {
	if cur, ok := into[k]; !ok || newer(s.day.ComputedAt, s.eventID, cur.day.ComputedAt, cur.eventID) {
		into[k] = s
	}
}

func cmpStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// TierFlips implements report.Reader.
func (m *MemoryStore) TierFlips(_ context.Context, q report.TierQuery) ([]report.TierDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type key struct {
		day      time.Time
		tier     string
		eligible bool
	}
	counts := map[key]int{}
	for _, t := range m.tiers {
		if inRange(q.Range, t.at) && nodeMatches(q.NodeID, t.node) && (q.Tier == "" || q.Tier == t.tier) {
			counts[key{utcDay(t.at), t.tier, t.eligible}]++
		}
	}
	out := make([]report.TierDay, 0, len(counts))
	for k, n := range counts {
		out = append(out, report.TierDay{Day: k.day, Tier: k.tier, Eligible: k.eligible, Flips: n})
	}
	slices.SortFunc(out, func(a, b report.TierDay) int {
		if c := a.Day.Compare(b.Day); c != 0 {
			return c
		}
		if c := cmpStr(a.Tier, b.Tier); c != 0 {
			return c
		}
		return boolInt(a.Eligible) - boolInt(b.Eligible)
	})
	return out, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TierNow implements report.Reader: per tier, the nodes whose newest flip
// says ineligible.
func (m *MemoryStore) TierNow(_ context.Context, nodeID string) ([]report.TierNow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type key struct{ node, tier string }
	newest := map[key]memTier{}
	for _, t := range m.tiers {
		if !nodeMatches(nodeID, t.node) {
			continue
		}
		k := key{t.node, t.tier}
		if cur, ok := newest[k]; !ok || newer(t.at, t.eventID, cur.at, cur.eventID) {
			newest[k] = t
		}
	}
	counts := map[string]int{}
	for k, t := range newest {
		if !t.eligible {
			counts[k.tier]++
		}
	}
	out := make([]report.TierNow, 0, len(counts))
	for tier, n := range counts {
		out = append(out, report.TierNow{Tier: tier, Ineligible: n})
	}
	slices.SortFunc(out, func(a, b report.TierNow) int { return cmpStr(a.Tier, b.Tier) })
	return out, nil
}

// KnownNodes implements report.Reader.
func (m *MemoryStore) KnownNodes(_ context.Context, nodeID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	nodes := map[string]bool{}
	for _, s := range m.scorecards {
		if nodeMatches(nodeID, s.day.NodeID) {
			nodes[s.day.NodeID] = true
		}
	}
	for _, t := range m.tiers {
		if nodeMatches(nodeID, t.node) {
			nodes[t.node] = true
		}
	}
	return len(nodes), nil
}

// Breaches implements report.Reader.
func (m *MemoryStore) Breaches(_ context.Context, q report.BreachQuery) ([]report.BreachDay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	type key struct {
		day          time.Time
		metric, node string
	}
	counts := map[key]int{}
	for _, b := range m.breaches {
		if inRange(q.Range, b.at) && nodeMatches(q.NodeID, b.node) && (q.Metric == "" || q.Metric == b.metric) {
			counts[key{utcDay(b.at), b.metric, b.node}]++
		}
	}
	out := make([]report.BreachDay, 0, len(counts))
	for k, n := range counts {
		out = append(out, report.BreachDay{Day: k.day, Metric: k.metric, NodeID: k.node, Count: n})
	}
	slices.SortFunc(out, func(a, b report.BreachDay) int {
		if c := a.Day.Compare(b.Day); c != 0 {
			return c
		}
		if c := cmpStr(a.Metric, b.Metric); c != 0 {
			return c
		}
		return cmpStr(a.NodeID, b.NodeID)
	})
	return out, nil
}

// LastEventAt implements report.Reader.
func (m *MemoryStore) LastEventAt(context.Context) (*time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var last *time.Time
	for _, at := range m.processed {
		if last == nil || at.After(*last) {
			a := at
			last = &a
		}
	}
	return last, nil
}

// Ping is the twin's readiness check: always ready.
func (m *MemoryStore) Ping(context.Context) error { return nil }
