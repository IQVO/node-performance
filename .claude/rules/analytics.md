---
paths:
  - "cmd/np-projector/**"
  - "cmd/np-reports/**"
  - "analytics/**"
  - "internal/analytics/**"
  - "internal/adapters/outbound/analyticsstore/**"
  - "internal/adapters/inbound/kafka/analytics_*"
  - "internal/adapters/inbound/reportshttp/**"
  - "charts/node-performance/templates/analytics-*"
  - "charts/node-performance/templates/_analytics.tpl"
---

# Analytics read side (projector + reports)

Record: `docs/adr/0014-analytics-read-side.md`; operations page `docs/docs/operations/analytics-read-side.md`. The read
side consumes the facts this context already publishes; do not change the encoder, the outbox or the published
contracts from here.

- Source: ONLY `retailnetwork.node-performance.events` and `.analytics` (never a sibling's topic, never a REST or MCP call
  to a sibling; `internal/architecture/analytics_fitness_test.go` enforces it). Three projected types, dispatched on the
  FULL CloudEvents `type` (`internal/adapters/inbound/kafka/analytics_decode.go`); anything else (a non-CloudEvent, a
  later type) is skipped with a sampled WARN.
- **Ids, codes, rates, counts and instants only.** `grade`, `tier` and `metric` are stored normalised (`report.Normalize*`),
  `UNRECOGNISED` otherwise, so a value added to the asyncapi later is counted, never stored verbatim.
- `cmd/np-projector` is the ONLY writer of the SEPARATE analytical database (`ANALYTICS_DATABASE_URL`, `KAFKA_BROKERS`,
  `ANALYTICS_CONSUMER_GROUP` default `node-performance-analytics`, `ADMIN_ADDR` `:8091`). It never opens the OLTP database.
  `cmd/np-reports` (`HTTP_ADDR` `:8092`) reads through a read-only pool (`ANALYTICS_READER_DATABASE_URL`, falling back to
  `ANALYTICS_DATABASE_URL`).
- Dedupe on the CloudEvents `id` and the fact write are ONE analytical-database transaction (`Projection.Apply`); the
  atomicity is tested with a trigger that RAISEs (`postgres_integration_test.go`).
- Delivery policy: dead-letter ONLY deterministic poison (bad payload, subject not `<nodeId>:<window>`, missing or out of
  range field, Postgres class 22/23) to `<topic>.dlq`; retry transient failures forever with capped backoff
  (`consumeLoop.maxAttempts == 0` means unbounded; the six OLTP consumers keep their bound).
- `internal/analytics/report` is pure and imports no other internal package (arch test). SQL only selects, picks the last
  row of a day and counts; the vocabulary, day-last and carry-forward arithmetic, the bounded node list, the NaN guard, range
  rules and the freshness lag live there, in `make mutation` and in the coverage scope. A figure with no defined value is
  `null`, never a zero. One contract suite (`analyticsstore/contract_test.go`) runs against `MemoryStore` and Postgres:
  change both twins together. `reportshttp/pipeline_test.go` drives the REAL outbox encoder into the REAL consumer and the
  REAL router.
- `analytics/migrations` is embedded (`analytics/migrations.go`), additive, with down files; never edit an applied
  migration, add the next number.
- Reports are unauthenticated, read-only GETs under `/reports/...` (plus `/healthz`, `/readyz`), **camelCase**, UTC days,
  `from`/`to` inclusive dates; an unknown query parameter is a 400. Any route change edits `apis/openapi.yaml` (tag
  `Reports`) and regenerates the REST reference (`npm run gen-api-docs node-performance`) in the same commit.
- Chart: the `analytics:` block is opt-in and `analytics.colocate` runs both binaries as two containers of ONE pod
  (`charts/node-performance/templates/_analytics.tpl` is the single source of each container); keep `tests/test_analytics.py`
  green and the default render byte-identical.
