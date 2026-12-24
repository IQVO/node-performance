# ADR 0015: Agent authority levels on every MCP tool and A2A skill (AS-1)

## Status

Accepted (2026-12-06). Adopts the fleet rule `agent-authority` (Agentic Standard v2, AS-1) for this context. It changes
no tool, skill, argument, annotation or use case: it adds a declaration to the surfaces
[ADR 0007](./0007-mcp-server-adoption.md) and [ADR 0011](./0011-a2a-inbound-adapter.md) already define.

## Context

The fleet capability graph (warehouse-docs `docs/architecture/agent-capability-graph.json`) resolves an agent intent
against every context's tools and skills and derives the confirmation a caller must apply from each route's authority
level. Every route of this context was listed as `unclassified`: the two MCP tools (`get_scorecard`,
`list_scorecards_by_grade`) and the two A2A skills (`node_performance`, `nodes_by_grade`) declared no level.

The levels (fleet rule): **L1** inform, reads facts and changes nothing; **L2** recommend, returns a proposal or a
ranking and changes nothing (read-only, raises no event); **L3** act on approval, changes state (idempotency key, a
human confirmation between the proposal and the call); **L4** acts within an envelope, only where an ADR of the owning
context grants it. The level documents the gating the CALLER applies: these surfaces are unauthenticated (fleet-wide
revert 2026-09-11), so the level is a declaration, not access control.

Both agent surfaces are read-only by charter (ADR 0007, ADR 0011): observations arrive only as CloudEvents through
the consumers of `cmd/api` and grades are computed by its recompute scheduler, so neither `cmd/mcp` nor `cmd/a2a`
holds a write use case. node-performance makes no agent call to a sibling context, so there is no outbound route to
classify.

## Decision

1. **MCP.** Every `mcp.Tool` registers `Meta: authorityL1Meta()`, i.e. `_meta["com.warehouse/authority"]` on
   `tools/list` (`internal/adapters/inbound/mcp/authority.go`). Only L1 is in use, so only the L1 constant and helper
   exist (the unused/unparam linters reject dead levels); a future L2/L3 tool adds its own.
2. **A2A.** Every Agent Card skill carries exactly one `authority:L<n>` tag beside its existing `read` tag.
3. **Levels.**

   | Surface | Tool / skill | ReadOnlyHint / tag | Level | Why |
   | --- | --- | --- | --- | --- |
   | MCP | `get_scorecard` | true | L1 | Returns both scorecards of one node (`GetScorecard`): state, grade and metrics, all derived from observed facts. |
   | MCP | `list_scorecards_by_grade` | true | L1 | Returns one page of the scorecards at a grade (`ListScorecardsByGrade`), ordered by `scorecardId`: a filter, not a ranking. |
   | A2A | `node_performance` | read | L1 | Same use case and output as `get_scorecard`. |
   | A2A | `nodes_by_grade` | read | L1 | Same use case and output as `list_scorecards_by_grade`. |

   **Why a grade is L1, not L2.** The grade (A..D, PROVISIONAL below 50 observations) is the closest thing to a
   judgement on this surface, so it was weighed against L2. It is a deterministic classification of recorded facts
   against fixed thresholds ([ADR 0002](./0002-aggregates-and-invariants.md)), computed and persisted by the service
   before any read; the tools only return it. No tool or skill proposes, ranks or suggests an action (sourcing
   decisions on a grade belong to the consuming contexts), so none is L2. There is no write, so nothing is L3, and no
   ADR grants L4.
4. **No surface change.** Both MCP tools already declared `ReadOnlyHint: true`, so no hint changed; both skills keep
   their `read` tag and descriptions.
5. **Pinned.** `testdata/tool_registry.golden.json` (this repo's golden is the full `tools/list` JSON, not a TSV)
   gains `_meta.com.warehouse/authority` on both tools. `TestEveryAgentToolDeclaresAuthority` runs in both adapter
   packages: the MCP half lists the whole registry over the real server and asserts exactly one valid level per tool,
   ReadOnlyHint false ⇒ L3, read-only ⇒ L1 or L2, and the level of the table above (an unknown or missing tool fails
   too); the A2A half asserts the same on the Agent Card (`write` tag ⇒ L3, otherwise L1/L2). Each half has a table
   test proving the sensor fails on a missing, duplicated, unknown, L4 or mismatched level. Deleting one declaration
   turns the fitness test and the golden red.

## Consequences

- The fleet catalogue can classify this context's four routes instead of listing them `unclassified`: every one
  becomes confirmation `none`.
- A new tool or skill cannot ship untagged: the fitness tests reject an undeclared or unlisted one, and the golden
  makes every level change a reviewed diff.
- A future write tool or skill needs its own ADR amending the read-only charter (ADR 0007, ADR 0011) and lands as L3;
  a future recommendation (for example a ranked "nodes to demote" list) lands as L2 and must stay read-only.
- Not done here: agent attribution (AS-3) has nothing to stamp without a write; the MCP handler, resources and
  prompts are unchanged. The released bundle `system/0.1.8/` is a snapshot of that release and is not edited; the
  next release bundle carries the tags.
