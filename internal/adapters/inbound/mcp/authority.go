package mcp

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Agentic Standard v2 (AS-1, docs/adr/0015): every tool this server registers
// declares exactly one authority level in its Meta under authorityMetaKey.
// The levels are the strings L1..L4: L1 reads facts, L2 is a pure
// recommendation, L3 mutates state, L4 is an autonomous write with no human
// gate. This context's MCP charter is read-only (ADR 0007) and both tools
// return graded facts (a grade is a deterministic classification of observed
// facts, not a proposal), so only L1 is in use and declared as a constant —
// the repo's unused checker fails on dead ones.
const (
	// authorityMetaKey is the tools/list _meta key carrying a tool's level.
	authorityMetaKey = "com.warehouse/authority"
	// authorityL1 reads facts and changes nothing.
	authorityL1 = "L1"
)

// authorityL1Meta is the Meta a read tool registers to declare L1. It takes
// no level argument because L1 is the only level in use (unparam rejects a
// parameter that always receives the same constant); a future L2/L3 tool
// adds its own constant and helper. The level is a declaration for callers
// and reviewers, not access control: the surface stays unauthenticated like
// REST (fleet-wide revert 2026-09-11).
func authorityL1Meta() mcp.Meta { return mcp.Meta{authorityMetaKey: authorityL1} }
