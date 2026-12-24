# ADR 0014: Analytics read side: projector, reports and the first four reports

## Status

Accepted. Implemented on `develop` (status updated 2026-12-18 from Proposed; see commit 71034af).

## Context

node-performance publishes its facts on two topics (`apis/asyncapi.yaml`): `NodeScorecardUpdated` and
`NodeTierEligibilityChanged` on `retailnetwork.node-performance.events`, `NodeThresholdBreached` on
`retailnetwork.node-performance.analytics`. Nothing reads them for analysis. The aggregate keeps only the latest
scorecard of a node and window, so grade drift, the grade mix of the network, how often nodes are suspended from the
fast tiers and how often a metric is breached cannot be answered today. The campaign (N0.2) gives the five network
contexts without an analytics read side the shape order-sourcing has: a projector that is the only writer of a SEPARATE
analytical database, a read-only reports binary, both opt-in in the chart. asrs-control (ADR 0006) is the newest copy of
that shape and the reference for the chart; this ADR is the node-performance instance.

## Decision

### Two binaries, one analytical database

- `cmd/np-projector` is the ONLY writer of the analytical database (`ANALYTICS_DATABASE_URL`, direct DSN, runs the
  embedded migrations in `analytics/migrations`). It consumes this context's OWN two topics under one consumer group
  (`ANALYTICS_CONSUMER_GROUP`, default `node-performance-analytics`, distinct from the six OLTP groups) and serves only
  `/healthz` and `/readyz` on `:8091`. It never opens the OLTP database and never reads a sibling's topic.
- `cmd/np-reports` serves read-only `GET /reports/...` on `:8092` over a read-only pool
  (`ANALYTICS_READER_DATABASE_URL`, falling back to `ANALYTICS_DATABASE_URL`). No Kafka, no OLTP database.
- Delivery policy (as the fleet's analytics consumers): dedupe on the CloudEvents `id` and the fact write are ONE
  analytical transaction; only deterministic poison (undecodable, subject not `<nodeId>:<window>`, a required field
  missing or out of range, an unknown window, Postgres class 22 or 23) is dead-lettered to `<topic>.dlq`; every transient
  failure is retried forever with capped backoff. A CloudEvent of another type, or a non-CloudEvent, is skipped with a
  sampled WARN. The DLQ writer sets `WriteTimeout` and `ReadTimeout` (arch sensor `TestKafkaWritersSetTimeouts` of the
  fleet).
- One consumer reads both topics (`GroupTopics`), so one group, one offset set, one pod container.

### Facts projected (all three published types, dispatched on the FULL `type`)

| Type | Table | Business instant |
| --- | --- | --- |
| `...scorecard.NodeScorecardUpdated` | `scorecard_observations` | `computedAt` |
| `...scorecard.NodeTierEligibilityChanged` | `tier_changes` | `changedAt` |
| `...scorecard.NodeThresholdBreached` | `threshold_breaches` | the CloudEvents `time` (the payload has none) |

Ids, codes, rates and instants only. `grade`, `tier` and `metric` are stored normalised (`UNRECOGNISED` outside the
asyncapi enum), so a value added later is counted, never stored verbatim. The schema checks (`window` in `7d|30d`,
rates in [0, 1], non-negative counts) turn a NaN or out-of-range figure into a class 23 refusal, which dead-letters.

### The first reports (unauthenticated GETs, camelCase, UTC days, `from`/`to` inclusive dates, default the last 30 days, at most 366)

- `GET /reports/scorecard-history?nodeId=&window=`: per node, window and UTC day the LAST scorecard of the day (grade,
  `provisional`, the five rates, `feedFreshnessP95Minutes`, `observations`, `updates` that day), the `previousGrade` and
  `gradeChanged` (the carry-in before the range seeds it), so grade drift is visible. `rejectRate` per node over time is
  the measure the stock-consequence work (F33) prices.
- `GET /reports/grade-mix`: per day, for the 30d window, the nodes per grade (A, B, C, D, PROVISIONAL, UNRECOGNISED) at
  the end of the day (a node that did not change keeps its grade) and the PROVISIONAL share. Days up to today only.
- `GET /reports/tier-eligibility?nodeId=&tier=`: per day and tier the suspensions and reinstatements, and the standing
  NOW (nodes known, eligible, ineligible per tier; a node that never flipped is eligible, the asyncapi rule).
- `GET /reports/threshold-breaches?nodeId=&metric=`: per day and metric the breaches, the nodes affected, the five nodes
  with most breaches and the breaches of the others.
- `GET /reports/freshness` and the `freshness` block of every report: the CloudEvents time of the newest applied event
  and the lag against now (never negative; null before the first event).

Only the documented query parameters are accepted (an unknown one is a 400 `unknown-query-parameter`; a bad range is `invalid-report-range`, a bad filter `invalid-parameter`; the problem `type` is the slug, as in the REST API of this service). A figure with no defined value is an explicit `null`, never a zero and never omitted. The rates of a PROVISIONAL
scorecard are reported as published and flagged `provisional`. The pure region `internal/analytics/report` holds the
vocabulary, the day-last and carry-forward arithmetic, the bounded node list, the NaN guard, range rules and the
freshness lag; it imports no other internal package, is in the coverage scope and in the `make mutation` loop. SQL only
selects, picks the last row of a day and counts. One contract suite runs on the in-memory twin and on Postgres.

### Chart: one pod, default off

`analytics.enabled` (default false) renders the read side; `analytics.colocate` (default false) runs both binaries as
the two containers of ONE `<release>-analytics` Deployment (warehouse-infra ADR 0012 pattern; +1 pod instead of +2). The
containers are defined once in `templates/_analytics.tpl`; the reports container carries the same 10 s `preStop` sleep
as `cmd/mcp`, so Kong drops the pod IP before the listener closes. With `analytics.enabled=false` the render is byte-identical to
today. Container port names are `admin` and `http`, as in asrs-control (the design text says `reports`; the pilot's name
is kept so the fleet has one shape).

## Consequences

- Needs, outside this repo: warehouse-infra `terraform/apps.yaml` `analytics: true` (creates the analytical database and
  the Secret `node-performance-analytics-db`), `helm-values/node-performance.yaml` (`analytics.enabled`, `colocate`,
  `database.existingSecret`, `reports.route`), the image pin after a release, ecosystem consumer entry for the
  projector, warehouse-docs pages. None is applied here.
- Nothing existing changes: no report, no scorecard behaviour, no published event and no existing consumer. The shared
  consume loop gains one guard (a zero `maxAttempts` means no dead-lettering after N attempts); the six OLTP consumers
  set it and are unchanged.
- The projector reads the topics from the earliest retained offset on a new group, so the model is rebuilt by replay.
- Shared fate of the colocated pod: if the reports container is unready the projector's readiness fails with it
  (ADR 0012 D1, accepted). Rollback is reverting `analytics.colocate`, or `analytics.enabled`.
