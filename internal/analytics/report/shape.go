package report

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// KindCount is a count of one code or id (a breach's node).
type KindCount struct {
	Kind  string
	Count int
}

// BoundKinds lists at most limit kinds, most frequent first (ties by kind),
// and returns the number of items of the kinds left out. The input is not
// modified; the result is never nil.
func BoundKinds(counts []KindCount, limit int) (top []KindCount, other int) {
	sorted := slices.Clone(counts)
	slices.SortFunc(sorted, func(a, b KindCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Kind, b.Kind))
	})
	cut := min(limit, len(sorted))
	for _, k := range sorted[cut:] {
		other += k.Count
	}
	return append([]KindCount{}, sorted[:cut]...), other
}

// Freshness is the projection's freshness: AsOf is the CloudEvents time of the
// newest event applied and LagSeconds is now - AsOf. Both are nil while the
// projection has applied nothing.
type Freshness struct {
	AsOf       *time.Time
	LagSeconds *float64
}

// ComputeFreshness derives the lag from the newest applied event time. A clock
// that is behind the event (skew) reads as zero lag, never negative.
func ComputeFreshness(asOf *time.Time, now time.Time) Freshness {
	if asOf == nil {
		return Freshness{}
	}
	// math.Max, not `if lag < 0`: both yield 0 at the boundary, which would
	// leave an equivalent `<` -> `<=` mutant.
	lag := math.Max(0, now.Sub(*asOf).Seconds())
	utc := asOf.UTC()
	return Freshness{AsOf: &utc, LagSeconds: &lag}
}

// dayLength is one UTC day.
func dayLength() time.Duration { return 24 * time.Hour }

// finite is v, or nil when v is NaN or infinite: the JSON encoder refuses both.
func finite(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// rank orders v by its position in vocabulary; an unknown value sorts last.
func rank(v string, vocabulary []string) int {
	if i := slices.Index(vocabulary, v); i >= 0 {
		return i
	}
	return len(vocabulary)
}
