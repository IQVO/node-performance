package mcp_test

import (
	"strings"
	"testing"

	"github.com/claudioed/node-performance/internal/application/views"
)

// fuzzReader holds a node and one page of grade A, so the fuzzer reaches both outcomes.
func fuzzReader() *stubReader {
	return &stubReader{
		nodes: map[string][]views.Scorecard{"N-0042": {gradedA("N-0042"), provisional("N-0042")}},
		pages: map[string][]views.Scorecard{"A": {gradedA("N-0042"), gradedA("N-0043")}},
	}
}

// FuzzToolArguments: any arguments to either read tool never panic the server and end
// in a result or a typed tool error (not-found, validation-failed); an
// internal-error would mean an unclassified failure from a reader that cannot fail,
// and a transport error would mean the SDK rejected what the schema promised to accept.
func FuzzToolArguments(f *testing.F) {
	f.Add(true, "N-0042", "A", "7d", 2, "")
	f.Add(true, "a:b", "", "", 0, "")
	f.Add(true, "", "", "", 0, "")
	f.Add(false, "", "A", "30d", 500, "N-0042:7d")
	f.Add(false, "", "Z", "9d", -1, "\x00")
	f.Add(false, "", "PROVISIONAL", "", 501, strings.Repeat("x", 100))
	f.Fuzz(func(t *testing.T, node bool, nodeID, grade, window string, limit int, after string) {
		h := newHarness(t, fuzzReader())
		name, args := "get_scorecard", map[string]any{"nodeId": nodeID}
		if !node {
			name = "list_scorecards_by_grade"
			args = map[string]any{"grade": grade, "window": window, "limit": limit, "after": after}
		}
		res := h.call(t, name, args)
		if !res.IsError {
			return
		}
		got := text(res)
		if !strings.HasPrefix(got, "not-found: ") && !strings.HasPrefix(got, "validation-failed: ") {
			t.Fatalf("%s(%v): untyped tool error %q", name, args, got)
		}
	})
}
