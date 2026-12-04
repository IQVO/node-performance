package report

import (
	"cmp"
	"slices"
	"time"
)

// TierRow is one UTC day of one fast tier: the flips of the day, split by
// direction. Days are sparse: a day with no flip has no row.
type TierRow struct {
	Day        time.Time
	Tier       string
	Suspended  int
	Reinstated int
}

// TierRows folds the flips into rows ordered by day then tier (SAME_DAY,
// NEXT_DAY). The result is never nil.
func TierRows(flips []TierDay) []TierRow {
	type key struct {
		day  int64
		tier string
	}
	acc := map[key]*TierRow{}
	for _, f := range flips {
		k := key{f.Day.Unix(), f.Tier}
		if acc[k] == nil {
			acc[k] = &TierRow{Day: f.Day.UTC(), Tier: f.Tier}
		}
		if f.Eligible {
			acc[k].Reinstated += f.Flips
		} else {
			acc[k].Suspended += f.Flips
		}
	}
	out := make([]TierRow, 0, len(acc))
	for _, r := range acc {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b TierRow) int {
		return cmp.Or(a.Day.Compare(b.Day), cmp.Compare(rank(a.Tier, Tiers()), rank(b.Tier, Tiers())), cmp.Compare(a.Tier, b.Tier))
	})
	return out
}

// TierState is the nodes eligible and ineligible for one tier now.
type TierState struct {
	Tier       string
	Eligible   int
	Ineligible int
}

// Current is the fast-tier standing now: how many nodes are known to the
// read side and, per tier, how many of them are eligible. A node that never
// flipped is eligible (the asyncapi: "a consumer that never saw an event
// treats the node as eligible").
type Current struct {
	KnownNodes int
	Tiers      []TierState
}

// TierCurrent builds the standing from the ineligible counts and the known
// nodes: one entry per tier, SAME_DAY then NEXT_DAY.
func TierCurrent(now []TierNow, known int) Current {
	out := Current{KnownNodes: known, Tiers: make([]TierState, 0, len(Tiers()))}
	for _, tier := range Tiers() {
		ineligible := 0
		for _, n := range now {
			if n.Tier == tier {
				ineligible += n.Ineligible
			}
		}
		out.Tiers = append(out.Tiers, TierState{Tier: tier, Ineligible: ineligible, Eligible: max(known-ineligible, 0)})
	}
	return out
}
