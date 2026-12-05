package report_test

import (
	"testing"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

func TestTierRowsCountSuspensionsAndReinstatementsPerDayAndTier(t *testing.T) {
	in := []report.TierDay{
		{Day: day(6), Tier: "SAME_DAY", Eligible: true, Flips: 2},
		{Day: day(5), Tier: "NEXT_DAY", Eligible: false, Flips: 1},
		{Day: day(5), Tier: "SAME_DAY", Eligible: false, Flips: 4},
		{Day: day(5), Tier: "SAME_DAY", Eligible: true, Flips: 3},
	}
	got := report.TierRows(in)
	if len(got) != 3 {
		t.Fatalf("rows = %+v", got)
	}
	want := []report.TierRow{
		{Day: day(5), Tier: "SAME_DAY", Suspended: 4, Reinstated: 3},
		{Day: day(5), Tier: "NEXT_DAY", Suspended: 1, Reinstated: 0},
		{Day: day(6), Tier: "SAME_DAY", Suspended: 0, Reinstated: 2},
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("row %d = %+v, want %+v", i, got[i], w)
		}
	}
	if got := report.TierRows(nil); got == nil || len(got) != 0 {
		t.Fatalf("empty = %#v", got)
	}
}

func TestTierCurrentEveryKnownNodeIsEligibleUnlessItsLastFlipSaysNot(t *testing.T) {
	got := report.TierCurrent([]report.TierNow{{Tier: "SAME_DAY", Ineligible: 2}}, 5)
	if got.KnownNodes != 5 || len(got.Tiers) != 2 {
		t.Fatalf("current = %+v", got)
	}
	if s := got.Tiers[0]; s.Tier != "SAME_DAY" || s.Ineligible != 2 || s.Eligible != 3 {
		t.Errorf("SAME_DAY = %+v", s)
	}
	if s := got.Tiers[1]; s.Tier != "NEXT_DAY" || s.Ineligible != 0 || s.Eligible != 5 {
		t.Errorf("NEXT_DAY = %+v", s)
	}
	// an impossible store answer never yields a negative count
	over := report.TierCurrent([]report.TierNow{{Tier: "NEXT_DAY", Ineligible: 9}}, 4)
	if over.Tiers[1].Eligible != 0 || over.Tiers[1].Ineligible != 9 {
		t.Errorf("over = %+v", over.Tiers[1])
	}
	if e := report.TierCurrent(nil, 0); e.KnownNodes != 0 || e.Tiers[0].Eligible != 0 || len(e.Tiers) != 2 {
		t.Errorf("empty = %+v", e)
	}
}
