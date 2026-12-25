---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
sidebar_position: 0
---

# Architecture decision records

The decisions of `node-performance`, in the order they were taken. The ADR bodies
are immutable; a changed decision gets a new ADR that supersedes the old one.
The *Status* column is copied from each ADR's own `## Status` section.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](./0001-node-performance-bounded-context.md) | Node Performance is a bounded context of the retail network | Accepted (bootstrap) |
| [0002](./0002-aggregates-and-invariants.md) | the NodeScorecard aggregate, its invariants and the assumptions the model left open | Accepted (2026-10-23) |
| [0003](./0003-consumed-contracts-and-local-facts.md) | consumed contracts, local facts, relationships and recompute | Accepted (2026-10-23) |
| [0004](./0004-cloudevents-envelope-and-type-catalogue.md) | CloudEvents envelope and type catalogue | Accepted (2026-10-23) |
| [0005](./0005-outbox-relay-and-attempt-cap.md) | the outbox relay, its attempt cap and the CloudEvents encoder | Accepted (2026-10-23) |
| [0006](./0006-http-adapter-consumers-and-readiness.md) | the HTTP adapter, the consumers' failure policy, readiness and shutdown | Accepted (2026-10-23) |
| [0007](./0007-mcp-server-adoption.md) | a read-only MCP server | Accepted (2026-10-24) |
| [0008](./0008-console-remote.md) | a web console remote | Accepted (2026-10-24) |
| [0009](./0009-inbound-timeliness-and-accuracy-metrics.md) | inbound timeliness and accuracy, two informational scorecard metrics | Accepted (2026-10-24) |
| [0010](./0010-fleet-observability-standard.md) | Adopt the fleet observability standard (logs, metrics, traces) | Accepted (2026-10-26) |
| [0011](./0011-a2a-inbound-adapter.md) | A2A inbound adapter: a read-only Agent2Agent agent, two skills | Accepted (2026-10-30) |
| [0012](./0012-adopt-the-fleet-rest-api-guideline.md) | Adopt the fleet REST API guideline | Accepted (2026-11-01) |
| [0013](./0013-fast-tier-eligibility-from-the-7-day-window.md) | fast-tier eligibility from the 7-day window | Accepted (2026-11-09) |
| [0014](./0014-analytics-read-side.md) | analytics read side: projector, reports and the first four reports | Accepted |
| [0015](./0015-agent-authority-levels.md) | Agent authority levels on every MCP tool and A2A skill (AS-1) | Accepted (2026-12-06) |
| [0016](./0016-consumers-wait-for-their-topics-before-joining.md) | Every Kafka consumer (the six OLTP ones in `cmd/api`, the two-topic projector in `cmd/np-projector`) waits for ALL its topics to exist before building its reader and joining its group (kafka-go joins inside `NewReader`; a topic missing then is never picked up): metadata poll, 250 ms to 5 s backoff, no upper bound, clean cancel, never creates a topic, `/readyz` unchanged; red-first integration tests | Accepted (2026-12-13) |
| [0017](./0017-fleet-observability-standard-v2.md) | Fleet observability standard v2: pool, producer and MCP spans, probe exclusion, payload-free decode errors | Accepted (2026-12-25) |
