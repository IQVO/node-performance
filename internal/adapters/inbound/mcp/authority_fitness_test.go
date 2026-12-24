// Agentic Standard v2 (AS-1, ADR 0015): every MCP tool declares exactly one
// authority level. A tool that forgets, or that mutates state while claiming
// a read level, fails the build.
package mcp_test

import (
	"fmt"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// authorityKey is the pinned tools/list _meta key.
const authorityKey = "com.warehouse/authority"

// authorityOf returns the level a tool declares and whether it is a valid
// level string (L1..L4). L4 is a valid LEVEL; authorityViolation forbids it
// here (no ADR of this context grants it).
func authorityOf(meta sdk.Meta) (string, bool) {
	level, ok := meta[authorityKey].(string)
	if !ok {
		return "", false
	}
	switch level {
	case "L1", "L2", "L3", "L4":
		return level, true
	}
	return level, false
}

// authorityViolation returns why a tool with this Meta and annotations
// breaks the authority rule, or "".
func authorityViolation(meta sdk.Meta, ann *sdk.ToolAnnotations) string {
	level, ok := authorityOf(meta)
	if !ok {
		return fmt.Sprintf("must declare exactly one authority level L1..L4 in Meta[%q], got %v", authorityKey, meta[authorityKey])
	}
	readOnly := ann != nil && ann.ReadOnlyHint
	switch {
	case !readOnly && level != "L3":
		return fmt.Sprintf("has ReadOnlyHint=false so it must be L3 (L4 is forbidden here), got %s", level)
	case readOnly && level != "L1" && level != "L2":
		return fmt.Sprintf("is read-only so it must be L1 or L2, got %s", level)
	}
	return ""
}

// wantAuthority is the level table of ADR 0015: both tools are plain reads.
var wantAuthority = map[string]string{
	"get_scorecard":            "L1",
	"list_scorecards_by_grade": "L1",
}

// TestEveryAgentToolDeclaresAuthority (MCP half; the A2A half lives in the
// a2a package under the same name) lists EVERY registered tool over the real
// server and asserts: exactly one valid level per tool; ReadOnlyHint false
// => L3; read-only => L1 or L2; the level of the ADR 0015 table.
func TestEveryAgentToolDeclaresAuthority(t *testing.T) {
	h := newHarness(t, nodeFixture())
	res, err := h.session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(res.Tools) == 0 {
		t.Fatal("no tools registered; the sensor is looking at nothing")
	}
	seen := map[string]bool{}
	for _, tool := range res.Tools {
		if v := authorityViolation(tool.Meta, tool.Annotations); v != "" {
			t.Errorf("tool %q %s", tool.Name, v)
		}
		wantLevel, known := wantAuthority[tool.Name]
		if !known {
			t.Errorf("unexpected tool %q on the registry", tool.Name)
			continue
		}
		if level, _ := authorityOf(tool.Meta); level != wantLevel {
			t.Errorf("tool %q authority = %q, want %q", tool.Name, level, wantLevel)
		}
		seen[tool.Name] = true
	}
	for name := range wantAuthority {
		if !seen[name] {
			t.Errorf("tool %q missing from the registry", name)
		}
	}
}

// TestToolAuthoritySensorFailsOnBadTools proves the sensor can fail.
func TestToolAuthoritySensorFailsOnBadTools(t *testing.T) {
	readOnly := &sdk.ToolAnnotations{ReadOnlyHint: true}
	write := &sdk.ToolAnnotations{ReadOnlyHint: false}
	cases := []struct {
		name string
		meta sdk.Meta
		ann  *sdk.ToolAnnotations
		bad  bool
	}{
		{"read L1", sdk.Meta{authorityKey: "L1"}, readOnly, false},
		{"read L2", sdk.Meta{authorityKey: "L2"}, readOnly, false},
		{"write L3", sdk.Meta{authorityKey: "L3"}, write, false},
		{"missing", nil, readOnly, true},
		{"not a string", sdk.Meta{authorityKey: 1}, readOnly, true},
		{"unknown level", sdk.Meta{authorityKey: "L5"}, readOnly, true},
		{"read L3", sdk.Meta{authorityKey: "L3"}, readOnly, true},
		{"write L1", sdk.Meta{authorityKey: "L1"}, write, true},
		{"write L4", sdk.Meta{authorityKey: "L4"}, write, true},
		{"no annotations L1", sdk.Meta{authorityKey: "L1"}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := authorityViolation(tc.meta, tc.ann) != ""; got != tc.bad {
				t.Fatalf("violation=%v, want %v", got, tc.bad)
			}
		})
	}
}
