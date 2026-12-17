# ADR 0016: Every Kafka consumer waits for its topics before joining its group

## Status

Accepted (2026-12-13). Changes no contract: the topics, the groups, the CloudEvents envelope
([ADR 0004](./0004-cloudevents-envelope-and-type-catalogue.md)), the dead-letter policy and graceful shutdown
([ADR 0006](./0006-http-adapter-consumers-and-readiness.md)) and the environment contract are as they were. `/readyz`
keeps checking the broker only, not the topics, as ADR 0006 has it. No earlier ADR in this repository recorded the limit
below (only the quickstart and troubleshooting pages did, as a workaround: "produce first, or restart the service"), so
there is no status note on an older record.

## Context

This repository has two kinds of Kafka group consumer, built at two places:

| Consumer | Binary | Topics | Group |
|---|---|---|---|
| six `Consumer`s (`NewConsumers`) | `cmd/api` | `retailnetwork.vendor-connectivity.events`, `...shipping-and-tracking.events`, `...delivery-promise.events`, `...offer-availability.events`, `...node-topology.events`, `...seller-inbound.events` (one each) | one env-supplied group each ([ADR 0003](./0003-consumed-contracts-and-local-facts.md)) |
| `AnalyticsConsumer` | `cmd/np-projector` | `retailnetwork.node-performance.events` AND `retailnetwork.node-performance.analytics` (one reader, `GroupTopics`) | `ANALYTICS_CONSUMER_GROUP` ([ADR 0014](./0014-analytics-read-side.md)) |

Every topic is created by its producer's first write (fleet convention: the writer creates it, this service never does).
On a fresh cluster any consumer can therefore start before its topic exists.

Verified for this decision on kafka-go v0.4.51 and `confluentinc/confluent-local:7.6.1` with
`auto.create.topics.enable=false`:

- `kafkago.NewReader` starts the consumer group join at **construction**, not at the first fetch.
- kafka-go's group leader tolerates a missing topic and returns a generation with **empty assignments**.
- `WatchPartitionChanges` is off by default (and on every reader here), so nothing triggers a rebalance when the topic
  later appears: the heartbeat keeps the empty generation alive and the consumer stays silent until the process restarts.
  For the projector the same holds with two topics: a group joined while EITHER is missing never reads the missing one.

## Red-first evidence

`TestConsumersPickUpTopicsCreatedAfterStart` (the six OLTP consumers) and
`TestAnalyticsConsumerPicksUpTopicsCreatedAfterStart` (the projector's two topics, created 3 s apart)
(`internal/adapters/inbound/kafka/topic_wait_integration_test.go`) reproduce it on unmodified `develop`: the consumers
start before their topics exist, the topics are created and one valid event per consumer published ~3 s later, and
nothing is ever consumed:

```text
--- FAIL: TestConsumersPickUpTopicsCreatedAfterStart (137.08s)
    topic_wait_integration_test.go:72: timed out waiting: five of the six consumers picked their topics up after they appeared
--- FAIL: TestAnalyticsConsumerPicksUpTopicsCreatedAfterStart (132.95s)
    topic_wait_integration_test.go:95: timed out waiting: the analytics consumer picked the topics up after they appeared
```

Two near-misses hide the defect on other setups, so the tests use a private broker (`topic_wait_broker_integration_test.go`):

- On a broker with `auto.create.topics.enable=true` the consumer's own offset/metadata round trips create the topic, so
  the missing-topic window never exists.
- On a fresh cluster the FIRST group join fails for several seconds with `Group Coordinator Not Available` while the
  internal offsets topic bootstraps; a topic appearing inside that window beats the first successful join. The tests
  therefore bootstrap the group coordinator with a throwaway group first.

## Decision

1. `Consumer.Run` and `AnalyticsConsumer.Run` wait before the group joins: a `topicWait` polls the broker metadata
   (`kafkago.Client.Metadata` with the explicit topics) until EVERY topic of that reader exists with a leader. The
   projector's reader waits for both own topics.
2. The reader is built **after** the wait (`lazyReader`), once. The constructors (`newConsumer`, `NewAnalyticsConsumer`)
   no longer call `kafkago.NewReader`; each keeps its reader config (`readerConfig`, `analyticsReaderConfig`) unchanged.
   A `Reader` injected on the struct (unit tests) is used as-is. `Close` before `Run`, or during the wait, releases no
   reader and returns nil (the dead-letter writer is still closed).
3. Wait semantics: capped exponential backoff (250 ms doubling to 5 s), **no upper bound**, one INFO log per ~10 s naming
   the missing topics, and a cancelled context ends the wait with the context error, exactly what the consume loop
   returns on cancellation, so `drainConsumer` and the `cmd/api` supervisor keep treating it as a clean stop. A probe
   error (broker down at boot) is retried exactly like a missing topic.
4. Topics stay **out of `/readyz`**. The wait lives in the consumer startup path only.
5. The probe never creates a topic. Each poll uses a FRESH `kafkago.Transport` (a shared transport serves metadata from
   its cached cluster layout and keeps answering "does not exist" after the topic appeared); the transport's cache is
   populated only by its own all-topics discovery request, so the probe observes the cluster without creating anything.
6. No new environment variable, no chart change, no contract change.

### Sites covered

`git grep kafkago.NewReader` on `develop` finds three call sites; two are group-joining and are covered, one is not a site:

| Site | Group | Covered |
|---|---|---|
| `internal/adapters/inbound/kafka/consumer.go` `newConsumer` (six consumers) | yes | yes |
| `internal/adapters/inbound/kafka/analytics_consumer.go` `NewAnalyticsConsumer` (two topics) | yes | yes |
| `internal/testing/kafkatest/kafkatest.go` `ReadN` | no (`Partition: 0`, no `GroupID`) | no: a test helper that reads a partition directly joins no group |

The group-less partition readers in the integration tests (and the test helpers) are not sites and are left as they are.

## Consequences

- A fresh cluster converges on its own: the first event creates the topic, the wait ends, the group joins and the work
  flows. No pod restart and no "produce first" step in the quickstart.
- A Kafka outage at boot no longer ends the consumer workers with dial errors: the wait retries (logging at most every
  ~10 s) while `/readyz` reports the broker down. A broker going away AFTER a successful boot is unchanged: the loop's
  transient-fetch policy ([ADR 0006](./0006-http-adapter-consumers-and-readiness.md)) applies.
- The same gap exists on every other kafka-go group consumer in the fleet; each repository carries its own local copy of
  this wait (no shared module).

## Out of scope

- Any `/readyz` change.
- kafka-go's `WatchPartitionChanges` as the alternative: it triggers rebalances for every partition event, a broader
  behavioural change than waiting once at startup, and it was not verified against this defect.
- Topic creation by the service.
