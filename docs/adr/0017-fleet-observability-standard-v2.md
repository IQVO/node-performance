# ADR 0017: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends [ADR 0010](./0010-fleet-observability-standard.md). Changes no API, event,
schema or environment contract.

## Context

ADR 0010 gave every binary OpenTelemetry setup, trace-correlated JSON logs, server and consumer spans and
outbox trace headers. Gaps remained: database queries and Kafka publishes were invisible, MCP tool calls had
no span, `/readyz` probes filled traces and RED metrics, recompute events started no trace, client-chosen
names reached span names, and the CloudEvents SDK's decode errors quote the whole `data` into logs and spans.

## Decision

1. One HTTP chain for every router, `internal/adapters/httpobs` (formerly `inbound/requestlog`): RequestID,
   otelchi, request duration and active requests, request log, recovery. `/healthz` and `/readyz` are kept out
   of spans, metrics and logs.
2. Both pgx pools use otelpgx (statement text, never argument values) and publish pool statistics.
3. The outbox relay starts one producer span per message, parented to the stored `traceparent`, and publishes
   its own context. A dead letter gets a producer span under the failed consume span; the consume loop's log
   lines carry that span's ids.
4. MCP `tools/call` and A2A skills have one span each. Tool and skill names outside the registered set are
   `unknown`; span statuses hold no client or error text.
5. A recompute round is a span, so its queries and the events it raises share a trace.
6. Decode errors are reduced to the kind of problem and its field or offset before they reach a log, a span or
   the `x-dlq-error` header. The dead letter keeps the original bytes.

## Consequences

A fitness test fails the build on an unwrapped JSON log handler or an untraced pool. The `x-dlq-error` text
of an undecodable payload is shorter than before. This service has no outbound HTTP client, so there is no
client transport to wrap; the web app is a static bundle without browser telemetry.
