package a2a

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

// answeredOK reports whether a skill run produced a legitimate answer: a result, or a
// problem the caller can act on (400 malformed, 404 unknown node, 422 refused value). A
// 500 internal-error is never legitimate here: the fixture reader cannot fail, so an
// unclassified error would be a mapping bug.
func answeredOK(t *testing.T, dto skillDTO, p *problem) {
	t.Helper()
	if p != nil {
		switch p.Status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
			return
		}
		t.Fatalf("problem %q has status %d", p.Type, p.Status)
	}
	if (dto.NodePerformance == nil) == (dto.NodesByGrade == nil) {
		t.Fatalf("a result must carry exactly one skill DTO: %+v", dto)
	}
	if dto.Summary() == "" {
		t.Fatalf("a result has no summary line")
	}
	if _, err := json.Marshal(dto); err != nil {
		t.Fatalf("result does not marshal: %v", err)
	}
}

// FuzzRunSkill: any skill id and any argument bytes never panic and always end in a result
// or a client-actionable problem (400, 404 or 422), never a 500.
func FuzzRunSkill(f *testing.F) {
	f.Add(skillNodePerformance, []byte(`{"nodeId":"N-0042"}`))
	f.Add(skillNodePerformance, []byte(`{"nodeId":"a:b"}`))
	f.Add(skillNodePerformance, []byte(`{"nodeId":"missing"}`))
	f.Add(skillNodesByGrade, []byte(`{"grade":"A","window":"7d","limit":2}`))
	f.Add(skillNodesByGrade, []byte(`{"grade":"A","limit":-1}`))
	f.Add(skillNodesByGrade, []byte(`{"grade":"PROVISIONAL","after":"N-0042:7d"}`))
	f.Add("nope", []byte(`{}`))
	f.Add(skillNodePerformance, []byte(`{}}`))
	deps := depsOver(fixture())
	f.Fuzz(func(t *testing.T, skill string, args []byte) {
		dto, p := run(context.Background(), deps, skillRequest{Skill: skill, Arguments: args})
		answeredOK(t, dto, p)
	})
}

// checkPage holds the paging contract of one successful page.
func checkPage(t *testing.T, page scorecardPageView, window string, limit int, after string) {
	t.Helper()
	want := limit
	if want == 0 {
		want = 100
	}
	if len(page.Items) > want {
		t.Fatalf("%d items for limit %d", len(page.Items), want)
	}
	if page.NextCursor != "" && len(page.Items) == 0 {
		t.Fatalf("next cursor %q with no items", page.NextCursor)
	}
	for _, it := range page.Items {
		if window != "" && it.Window != window {
			t.Fatalf("item of window %s in a page for %s", it.Window, window)
		}
		if after != "" && it.ScorecardID <= after {
			t.Fatalf("item %s is not after cursor %s", it.ScorecardID, after)
		}
	}
}

// FuzzNodesByGradePaging: a page never holds more than the limit asked for (default 100),
// its items belong to the requested window and follow the cursor, and a next cursor is only
// given with items.
func FuzzNodesByGradePaging(f *testing.F) {
	f.Add("A", "", 2, "")
	f.Add("A", "30d", 1, "N-0042:7d")
	f.Add("B", "7d", 0, "")
	f.Fuzz(func(t *testing.T, grade, window string, limit int, after string) {
		deps := depsOver(fixture())
		args, err := json.Marshal(nodesByGradeArgs{Grade: grade, Window: window, Limit: limit, After: after})
		if err != nil {
			t.Skip()
		}
		page, _, p := deps.nodesByGrade(context.Background(), args)
		answeredOK(t, skillDTO{NodesByGrade: &page, summary: "x"}, p)
		if p == nil {
			checkPage(t, page, window, limit, after)
		}
	})
}
