package report_test

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

// propDay is 24 hours.
const propDay = 24 * time.Hour

// propBadDates are strings that are not YYYY-MM-DD dates.
var propBadDates = []string{"x", "2026-13-01", "2026-02-30", " 2026-01-01", "2026-1-01", "20260101", "2026-01-01T00:00:00Z", "2026-01-01 "}

// drawDate is "" (absent), a malformed date, or a real date some days around today.
func drawDate(t *rapid.T, label string, today time.Time) (raw string, day time.Time, kind string) {
	switch rapid.IntRange(0, 7).Draw(t, label+"Kind") {
	case 0:
		return "", time.Time{}, "absent"
	case 1:
		return rapid.SampledFrom(propBadDates).Draw(t, label+"Bad"), time.Time{}, "bad"
	}
	d := today.AddDate(0, 0, rapid.IntRange(-400, 40).Draw(t, label+"Offset"))
	return d.Format("2006-01-02"), d, "date"
}

// wantRangeError is the documented refusal of a range, nil when it is accepted: the to
// bound is read first, then from, then the order, then the 366-day limit.
func wantRangeError(fromKind, toKind string, from, to time.Time) error {
	switch {
	case toKind == "bad":
		return report.ErrInvalidTo
	case fromKind == "bad":
		return report.ErrInvalidFrom
	case from.After(to):
		return report.ErrInvertedRange
	case int(to.Sub(from)/propDay)+1 > report.MaxDays():
		return report.ErrRangeTooLarge
	}
	return nil
}

// drawRange draws the two raw bounds and returns the range the documented defaults give
// (to: today, from: 29 days before to) with the refusal expected, if any.
func drawRange(t *rapid.T, today time.Time) (fromRaw, toRaw string, from, to time.Time, want error) {
	fromRaw, from, fromKind := drawDate(t, "from", today)
	toRaw, to, toKind := drawDate(t, "to", today)
	if fromKind == "date" && toKind == "date" && rapid.Bool().Draw(t, "onTheBound") {
		// A range of 1, 365, 366 or 367 days: on and either side of the MaxDays bound.
		from = to.AddDate(0, 0, -rapid.SampledFrom([]int{0, 364, 365, 366}).Draw(t, "span"))
		fromRaw = from.Format("2006-01-02")
	}
	if toKind == "absent" {
		to = today
	}
	if fromKind == "absent" {
		from = to.AddDate(0, 0, -29)
	}
	return fromRaw, toRaw, from, to, wantRangeError(fromKind, toKind, from, to)
}

// TestParseRangeProp: absent bounds default to the 30 days ending today (UTC); a malformed
// bound is refused naming it; an inverted range or one longer than 366 days is refused; an
// accepted range is [from 00:00 UTC, to+1 day 00:00 UTC) and prints back as the dates asked.
func TestParseRangeProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		zone := time.FixedZone("z", rapid.IntRange(-12, 14).Draw(t, "zoneHours")*3600)
		now := time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC).Add(time.Duration(rapid.IntRange(0, 24*60-1).Draw(t, "minute")) * time.Minute).In(zone)
		today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
		fromRaw, toRaw, from, to, want := drawRange(t, today)
		got, err := report.ParseRange(fromRaw, toRaw, now)
		if want != nil {
			if !errors.Is(err, want) || !report.IsParameterError(err) {
				t.Fatalf("ParseRange(%q, %q) = %+v, %v; want %v", fromRaw, toRaw, got, err, want)
			}
			return
		}
		if err != nil || !got.From.Equal(from) || !got.To.Equal(to.Add(propDay)) || got.From.Location() != time.UTC {
			t.Fatalf("ParseRange(%q, %q) at %v = %+v, %v; want [%v, %v)", fromRaw, toRaw, now, got, err, from, to.Add(propDay))
		}
		if got.FirstDay() != from.Format("2006-01-02") || got.LastDay() != to.Format("2006-01-02") || report.FormatDay(got.From.In(zone)) != got.FirstDay() {
			t.Fatalf("range %+v prints as %s..%s", got, got.FirstDay(), got.LastDay())
		}
	})
}

// FuzzParseRange: no input panics; every refusal is a parameter error; an accepted range
// holds 1 to 366 whole UTC days starting at midnight.
func FuzzParseRange(f *testing.F) {
	for _, s := range [][2]string{{"", ""}, {"2026-01-01", "2026-01-31"}, {"2026-02-01", "2026-01-01"}, {"2025-01-01", "2026-12-31"}, {"x", ""}, {"", "2026-13-01"}} {
		f.Add(s[0], s[1])
	}
	now := time.Date(2026, 11, 8, 15, 30, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, from, to string) {
		rg, err := report.ParseRange(from, to, now)
		if err != nil {
			if !report.IsParameterError(err) {
				t.Fatalf("ParseRange(%q, %q) = %v, not a parameter error", from, to, err)
			}
			return
		}
		span := rg.To.Sub(rg.From)
		if rg.From.Location() != time.UTC || !rg.From.Equal(rg.From.Truncate(propDay)) || span%propDay != 0 || span < propDay || span > time.Duration(report.MaxDays())*propDay {
			t.Fatalf("ParseRange(%q, %q) = %+v", from, to, rg)
		}
	})
}

// TestBoundKindsProp: BoundKinds agrees with a naive reference (stable selection of the
// largest counts, ties by kind), loses no count, and never edits its input.
func TestBoundKindsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		counts := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) report.KindCount {
			return report.KindCount{Kind: rapid.SampledFrom([]string{"a", "b", "c", "d", "e", "f", "g"}).Draw(t, "kind"), Count: rapid.IntRange(0, 5).Draw(t, "count")}
		}), 0, 12).Draw(t, "counts")
		limit := rapid.IntRange(0, 8).Draw(t, "limit")
		input := slices.Clone(counts)
		top, other := report.BoundKinds(counts, limit)
		if !slices.Equal(counts, input) {
			t.Fatalf("BoundKinds edited its input: %v -> %v", input, counts)
		}
		ref := slices.Clone(counts)
		for i := 1; i < len(ref); i++ { // insertion sort: count descending, then kind ascending
			for j := i; j > 0 && (ref[j].Count > ref[j-1].Count || (ref[j].Count == ref[j-1].Count && ref[j].Kind < ref[j-1].Kind)); j-- {
				ref[j], ref[j-1] = ref[j-1], ref[j]
			}
		}
		cut := min(limit, len(ref))
		wantOther, total, gotTotal := 0, 0, other
		for i, k := range ref {
			total += k.Count
			if i >= cut {
				wantOther += k.Count
			}
		}
		for _, k := range top {
			gotTotal += k.Count
		}
		if !slices.Equal(top, ref[:cut]) || other != wantOther || gotTotal != total || top == nil {
			t.Fatalf("BoundKinds(%v, %d) = %v, %d; want %v, %d", input, limit, top, other, ref[:cut], wantOther)
		}
	})
}

// TestNormalizersProp: a normalizer keeps exactly its vocabulary and folds everything else
// into UNRECOGNISED; it is idempotent.
func TestNormalizersProp(t *testing.T) {
	cases := []struct {
		name  string
		norm  func(string) string
		vocab []string
	}{{"grade", report.NormalizeGrade, report.Grades()}, {"tier", report.NormalizeTier, report.Tiers()}, {"metric", report.NormalizeMetric, report.Metrics()}}
	rapid.Check(t, func(t *rapid.T) {
		c := rapid.SampledFrom(cases).Draw(t, "normalizer")
		v := rapid.OneOf(rapid.SampledFrom(c.vocab), rapid.String(), rapid.SampledFrom([]string{"", "a", "provisional", "SAME_DAY ", report.UnrecognisedValue()})).Draw(t, "value")
		got := c.norm(v)
		want := report.UnrecognisedValue()
		if slices.Contains(c.vocab, v) {
			want = v
		}
		if got != want || c.norm(got) != got {
			t.Fatalf("Normalize%s(%q) = %q (again %q), want %q", c.name, v, got, c.norm(got), want)
		}
	})
}

// TestComputeFreshnessProp: no projected event means no freshness; otherwise the instant is
// reported in UTC and the lag is the non-negative number of seconds since it.
func TestComputeFreshnessProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
		if rapid.IntRange(0, 5).Draw(t, "none") == 0 {
			if got := report.ComputeFreshness(nil, now); got.AsOf != nil || got.LagSeconds != nil {
				t.Fatalf("freshness without an event = %+v", got)
			}
			return
		}
		asOf := now.Add(time.Duration(rapid.Int64Range(-int64(48*time.Hour), int64(time.Hour)).Draw(t, "offset"))).In(time.FixedZone("z", 3*3600))
		got := report.ComputeFreshness(&asOf, now)
		want := math.Max(0, now.Sub(asOf).Seconds())
		if got.AsOf == nil || got.LagSeconds == nil || !got.AsOf.Equal(asOf) || got.AsOf.Location() != time.UTC || *got.LagSeconds != want {
			t.Fatalf("ComputeFreshness(%v) = %+v, want lag %v", asOf, got, want)
		}
	})
}

// TestTierRowsProp: the rows are the flips summed per (day, tier), one row per pair, ordered
// by day then SAME_DAY before NEXT_DAY; the order of the input does not matter.
func TestTierRowsProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		flips := rapid.SliceOfN(rapid.Custom(func(t *rapid.T) report.TierDay {
			return report.TierDay{
				Day:      base.AddDate(0, 0, rapid.IntRange(0, 3).Draw(t, "day")),
				Tier:     rapid.SampledFrom([]string{"SAME_DAY", "NEXT_DAY", "OTHER"}).Draw(t, "tier"),
				Eligible: rapid.Bool().Draw(t, "eligible"),
				Flips:    rapid.IntRange(1, 4).Draw(t, "flips"),
			}
		}), 0, 15).Draw(t, "flips")
		want := map[string][2]int{}
		for _, f := range flips {
			k := fmt.Sprintf("%s/%s", f.Day.Format("2006-01-02"), f.Tier)
			v := want[k]
			if f.Eligible {
				v[1] += f.Flips
			} else {
				v[0] += f.Flips
			}
			want[k] = v
		}
		rows := report.TierRows(flips)
		shuffled := rapid.Permutation(flips).Draw(t, "order")
		if again := report.TierRows(shuffled); !slices.Equal(again, rows) || rows == nil || len(rows) != len(want) {
			t.Fatalf("TierRows depends on the input order or lost a group: %v vs %v (%d groups)", rows, again, len(want))
		}
		rank := map[string]int{"SAME_DAY": 0, "NEXT_DAY": 1, "OTHER": 2}
		for i, r := range rows {
			if got := want[fmt.Sprintf("%s/%s", r.Day.Format("2006-01-02"), r.Tier)]; got != [2]int{r.Suspended, r.Reinstated} {
				t.Fatalf("row %+v, want suspended/reinstated %v", r, got)
			}
			if i > 0 && (rows[i-1].Day.After(r.Day) || (rows[i-1].Day.Equal(r.Day) && rank[rows[i-1].Tier] >= rank[r.Tier])) {
				t.Fatalf("rows out of order at %d: %+v then %+v", i, rows[i-1], r)
			}
		}
	})
}
