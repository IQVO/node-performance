---
id: analytics-read-side
title: Analytics read side
sidebar_label: Analytics read side
sidebar_position: 6
description: "The node-performance projector and reports: what is projected from the context's own two topics, the four reports, the environment, the chart flags (analytics.enabled, analytics.colocate) and what the model deliberately does not hold."
---

# Analytics read side

Decision record: [ADR 0014](/docs/adr/0014-analytics-read-side). Two optional binaries, off by default in the chart, turn
this context's **own** published facts into history reports: grade drift, the grade mix of the network, fast-tier
suspensions and threshold breaches. The aggregate keeps only the latest scorecard of a node and window, so none of this
can be answered from the OLTP database. They read no sibling's topic and call no sibling, and never touch the OLTP database.

| Binary | Role | Port |
| --- | --- | --- |
| `cmd/np-projector` | the only writer of a separate analytical Postgres; consumes both own topics under `ANALYTICS_CONSUMER_GROUP` (default `node-performance-analytics`) | `:8091` (`/healthz`, `/readyz`) |
| `cmd/np-reports` | read-only HTTP over the analytical database, no auth | `:8092` |

## What is projected

| Event (`com.retailnetwork.partner.node-performance.scorecard.<Name>`) | Topic | Table | Business instant |
| --- | --- | --- | --- |
| `NodeScorecardUpdated` | `retailnetwork.node-performance.events` | `scorecard_observations` | `computedAt` |
| `NodeTierEligibilityChanged` | `retailnetwork.node-performance.events` | `tier_changes` | `changedAt` |
| `NodeThresholdBreached` | `retailnetwork.node-performance.analytics` | `threshold_breaches` | the CloudEvents `time` |

A message that is not CloudEvents 1.0, or of a type that is not projected, is skipped with a sampled WARN; deterministic
poison (undecodable, a subject that is not `<nodeId>:<window>`, a missing or out-of-range field, Postgres class 22/23) goes
to `<topic>.dlq`; a transient failure is retried forever. A new consumer group reads from the earliest retained offset, so
the model is rebuilt by replay.

## Reports

All are unauthenticated `GET`s, camelCase, UTC days. `from` and `to` are inclusive dates; neither means the 30 days ending
today, at most 366 days; a bad range is a `400` `invalid-report-range`, a bad filter `invalid-parameter`, a parameter the
report does not take `unknown-query-parameter`. Every body ends with the projection's `freshness` (`asOf`, `lagSeconds`,
both `null` until the first event). A figure with no defined value is an explicit `null`.

| Route | Filters | Answers |
| --- | --- | --- |
| `/reports/scorecard-history` | `nodeId`, `window` (`7d`, `30d`) | per node, window and day, the last scorecard of the day: grade, `provisional`, the five rates, `feedFreshnessP95Minutes`, `observations`, `updates`, `previousGrade`, `gradeChanged` |
| `/reports/grade-mix` | none | per day, for the 30d window, the nodes per grade (A, B, C, D, PROVISIONAL, UNRECOGNISED) at the end of the day and `provisionalShare` |
| `/reports/tier-eligibility` | `nodeId`, `tier` (`SAME_DAY`, `NEXT_DAY`) | per day and tier the `suspended` and `reinstated` flips, and `current`: nodes known, eligible and ineligible per tier now |
| `/reports/threshold-breaches` | `nodeId`, `metric` | per day and metric the breaches, `nodesAffected`, the five nodes with most breaches and `breachesOther` |
| `/reports/freshness` | none | the freshness alone |

`rejectRate` per node over time (scorecard-history) is the measure the stock-consequence work prices. A PROVISIONAL
scorecard's rates are reported as published and flagged `provisional`. A node that never flipped is eligible (the
asyncapi rule), so `current.tiers[].eligible` is the known nodes minus the ineligible ones.

## Chart and environment

`analytics.enabled` (default `false`) renders the read side; with it off the render is byte-identical to a release that
never heard of it. `analytics.colocate` (default `false`) picks the layout:

| `analytics.colocate` | Workloads | Pods |
| --- | --- | --- |
| `false` | `<release>-projector` and `<release>-reports` Deployments | 2 |
| `true` | one `<release>-analytics` Deployment, containers `projector` and `reports` | **1** |

The `<release>-reports` ClusterIP Service (port 80) and the opt-in `analytics.reports.route.enabled` Kong route
(`/api/node-performance/reports`, rewritten to `/reports`) are the same in both layouts. Enabling needs
`analytics.database.projectorUrl` or `analytics.database.existingSecret` (the Secret holds `ANALYTICS_DATABASE_URL` and
`ANALYTICS_READER_DATABASE_URL`) and `kafka.brokers`; colocation needs both replica counts at 1; the chart refuses to render
otherwise. The projector never gets the OLTP `DATABASE_URL`; the reports container gets neither Kafka nor the writer DSN.
Shared fate of the colocated pod: if the reports container is unready the projector's readiness fails with it
(warehouse-infra ADR 0012 D1); rollback is reverting `analytics.colocate`, or `analytics.enabled`.

| Variable | Binary | Default |
| --- | --- | --- |
| `ANALYTICS_DATABASE_URL` | projector (required, direct DSN: it runs the migrations) | |
| `KAFKA_BROKERS` | projector (required) | |
| `ANALYTICS_CONSUMER_GROUP` | projector | `node-performance-analytics` |
| `ADMIN_ADDR` | projector | `:8091` |
| `ANALYTICS_READER_DATABASE_URL` | reports (falls back to `ANALYTICS_DATABASE_URL` for local runs) | |
| `HTTP_ADDR` | reports | `:8092` |
| `LOG_LEVEL`, `OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `SERVICE_VERSION`, `ENVIRONMENT` | both | as the other binaries |

## Not in the model

Free text, payload fields that are not listed above, and any sibling's facts. Stock consequences of a node's rejections are
a different read model (order-sourcing); this one only measures the node.
