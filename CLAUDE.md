# node-performance

harness-template: v4

Retail network, bounded context Node Performance (Supporting, partner tier). Owns the NodeScorecard (a 7-day and a 30-day one per node), grades every node from observed facts only, publishes NodeScorecardUpdated and NodeThresholdBreached, consumes fifteen event types from six producers and calls no sibling.
Design source of truth: IQVO/warehouse-docs `network/model/model.yaml` (context node-performance). This service belongs to the retail network, not the warehouse-systems fleet.
This project is a domain-driven design study, not associated with any company: never name a real company, brand or product in code, comments, ADRs, specs, tests or fixtures (README `## Disclaimer`).

Agent authority: every MCP tool and A2A skill declares a level (`com.warehouse/authority` _meta / `authority:L<n>` skill tag; L1 read, L2 recommend, L3 write - ADR 0015).

## Commands
`make check` (fmt, vet, build, lint, unit + handler + BDD; the pre-push gate), `make coverage` (>= 90% over internal/domain + internal/application), `make mutation` (gremlins per internal/domain/<pkg> plus internal/analytics/report, thresholds 99/93 in .gremlins.yaml, below the measured scorecard 100 / 93.94),
`make arch-test`, `make integration` (testcontainers Postgres + Kafka, needs Docker; build tag `integration`), `make vuln`. Lint: `golangci-lint run --allow-parallel-runners ./...`.
Guides: `python3 scripts/harness/repo_lint.py`, `python3 scripts/harness/guide_lint.py` must stay clean. Never gate a commit on a piped command; run the integration suite as a background job writing to a file.

## Layout (hexagonal)
`internal/domain/{shared,scorecard}` pure Go; `internal/application/{ports (interfaces only),repository (filters),views,usecases,outbox}`;
`internal/adapters/inbound/{http (chi),kafka (6 consumers)}`; `internal/adapters/outbound/{postgres,kafka,outbox,clock,memory,repocontract}`; `internal/adapters/kafka/cloudevents` (the ONLY envelope builder);
`internal/testing/{pgtest,kafkatest}` (testcontainers helpers); `internal/bootretry`; `cmd/api` (composition root, `run(ctx)`); `features/` (godog, never a .go file at the repo root). Migrations are embedded in `internal/adapters/outbound/postgres/migrations`.

## Runtime rule
Real PostgreSQL and Kafka only. `DATABASE_URL`, `KAFKA_BROKERS` and the six `*_CONSUMER_GROUP` variables are mandatory (boot error naming the variable, raised before anything opens; `MIGRATIONS_DATABASE_URL` is an optional direct DSN, falls back to `DATABASE_URL`).
Workers: six consumers, the recompute scheduler (`RECOMPUTE_INTERVAL`, 1m) and the always-on outbox relay (`OUTBOX_MAX_ATTEMPTS` default 20, 0 = unlimited; `OUTBOX_RELAY_INTERVAL` 1s); the process exits non-zero when any of them ends on its own.
`/healthz` = liveness; `/readyz` = drain gate + Postgres ping + Kafka metadata request with an EMPTY non-nil topic list (fresh connection per check; it never needs the topic to exist).
Shutdown: /readyz 503, `SHUTDOWN_DRAIN_DELAY` (5s), drain HTTP, stop consumers and scheduler, stop relay LAST, close pool. cmd/** never imports internal/adapters/outbound/memory or repocontract. No authentication on REST. See docs/docs/overview/runtime.md.

## REST
chi router implementing both operations of apis/openapi.yaml (GET /scorecards/{nodeId}, GET /scorecards?grade=) plus /healthz, /readyz. Reads only: no Idempotency-Key (ADR 0002 A21). NUL: 404 in the path, 400 `malformed-request-query|body` elsewhere.
Errors are RFC 9457 problem+json, `type` = slug: not-found, validation-failed, concurrent-update, malformed-request-query/body, method-not-allowed, dependency-unavailable (ADR 0006).

## Events: CloudEvents 1.0 is MANDATORY
Published: type `com.retailnetwork.partner.node-performance.scorecard.<Event>`; source `/retailnetwork/node-performance`; dataschema `urn:retailnetwork:node-performance:<events|analytics>:<Event>:v1`;
NodeScorecardUpdated ONLY on `retailnetwork.node-performance.events`, NodeThresholdBreached ONLY on `retailnetwork.node-performance.analytics`; subject and Kafka key = scorecardId (`nodeId:window`); header `content-type: application/cloudevents+json; charset=UTF-8`.
Use internal/adapters/kafka/cloudevents only. Transactional outbox: scorecards + outbox rows in ONE Postgres transaction, id minted once at append, at-least-once delivery. No `warehouse.*` topic, ever.
Consumed: vendor-connectivity, shipping-and-tracking, delivery-promise, offer-availability, node-topology topics; dispatch on the FULL type, tolerant decoding, inbox `processed_events` keyed by the CloudEvents id, DLQ `<topic>.dlq` (ADR 0003, 0006).
A new event: domain struct + apis/asyncapi.yaml + ADR 0004 `type:` line in the SAME commit + encoder payload + golden test (.claude/skills/how-to-add-an-integration-event).

## Domain
Aggregate, metric definitions and assumptions A1-A23 are in docs/adr/0002; consumed contracts and PurchaseOrderFacts in 0003; outbox/relay/cap in 0005; HTTP, consumers, readiness in 0006. MinObservations = 50 (below it a scorecard is PROVISIONAL and publishes nothing). Timestamps are UTC at microsecond precision (shared.Instant).

## Workflow
GitFlow: feature/* -> PR into develop, CI green before merge, never push develop or main. lefthook: pre-commit fmt/vet/lint, pre-push `make check`. Commit and push after each step.
Deploy: charts/node-performance (api by default, mcp/a2a/frontend opt-in; DSN from a Secret, six `config.*ConsumerGroup` values and `kafka.brokers` required, grace period >= drain + 35 s); tests `bash charts/node-performance/tests/render_test.sh` and `python3 charts/node-performance/tests/test_service_selectors.py`. Open follow-up: repository secrets (docs/docs/operations/before-first-release.md row 11).

A2A: `cmd/a2a` (port 8093) is this context's read-only Agent2Agent agent, skills `node_performance` (read), `nodes_by_grade` (read), decided in `docs/adr/0011-a2a-inbound-adapter.md`; delegation only (facts stay CloudEvents on Kafka), unauthenticated like REST and MCP; rules in `.claude/rules/fleet/a2a.md`.

Analytics read side (opt-in, chart `analytics.enabled`, default off): `cmd/np-projector` (the only writer of a SEPARATE analytical database, consumes this context's own two topics, `:8091`) and `cmd/np-reports` (read-only `GET /reports/{scorecard-history,grade-mix,tier-eligibility,threshold-breaches,freshness}`, `:8092`), decided in `docs/adr/0014-analytics-read-side.md`; `analytics.colocate` runs both as one pod; rules in `.claude/rules/analytics.md`.

<!-- harness:system-assets:start (generated by tools/migrate_v4.py in warehouse-harness-template; do not hand-edit) -->
## System assets: every contract change produces a new asset

A change to a REST API, an event (channel, type, payload), an MCP tool, an A2A skill, or a call this context makes or an event it consumes is only done when the release that carries it has its folder `system/<version>/` on develop. Order: merge the change, release, deploy, then build the folder with the `system-assets-release` skill and PR it. Update `system/interactions.overlay.yaml` in the SAME PR as the integration change. The fleet `harness-health` report flags a release without its folder.
<!-- harness:system-assets:end -->

<!-- harness:scoped-rules:start (generated by tools/migrate_v3.py in warehouse-harness-template; do not hand-edit) -->
## Scoped rules and harness

Claude Code loads each rule below automatically when you touch the matching paths. OpenCode and Codex do NOT: read the rule BEFORE editing matching files.

| When touching | Read |
|---|---|
| `internal/adapters/**/kafka/**`, `internal/adapters/outbound/outbox/**`, `apis/asyncapi*` | `.claude/rules/integration-events.md` |
| `internal/adapters/inbound/http/**`, `apis/openapi*.yaml`, `apis/openapi/**` | `.claude/rules/rest-api.md` |

Hooks (`scripts/harness/hook.py`, wired for Claude Code, Codex and OpenCode) block pushes to develop/main, `--no-verify`, bare `rm -rf`, and edits to generated files, and feed gofmt/vet findings back after each edit. Before saying "done" run `make check-fast`; the full gate is `make check-all`. `HARNESS_OFF=1` disables the hooks when debugging the harness itself.
<!-- harness:scoped-rules:end -->
