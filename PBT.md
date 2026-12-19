# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzDecodeStrictAcceptsOnlyOneJSONValue` | `internal/adapters/inbound/a2a` | FuzzDecodeStrictAcceptsOnlyOneJSONValue: any bytes either decode or are rejected; an accepted document is one JSON value (trailing data, including a stray closing bracket, is never accepted), or empty (documented: an absent docume |
| `FuzzRunSkill` | `internal/adapters/inbound/a2a` | FuzzRunSkill: any skill id and any argument bytes never panic and always end in a result or a client-actionable problem (400, 404 or 422), never a 500. |
| `FuzzNodesByGradePaging` | `internal/adapters/inbound/a2a` | FuzzNodesByGradePaging: a page never holds more than the limit asked for (default 100), its items belong to the requested window and follow the cursor, and a next cursor is only given with items. |
| `FuzzToolArguments` | `internal/adapters/inbound/mcp` | FuzzToolArguments: any arguments to either read tool never panic the server and end in a result or a typed tool error (not-found, validation-failed); an internal-error would mean an unclassified failure from a reader that cannot f |
| `FuzzContainsNULAgreesWithJSONStrings` | `internal/adapters/inbound/http` | FuzzContainsNULAgreesWithJSONStrings: containsNUL never panics on any bytes, and for a JSON string it agrees with the string itself (raw NUL byte or the \u0000 escape found; an escaped backslash followed by "u0000" is not a NUL). |
| `FuzzDecodeCursor` | `internal/adapters/inbound/http/page` | FuzzDecodeCursor: any string is either rejected with ErrInvalidCursor or decodes to a position with a non-empty id that re-encodes to a cursor decoding to the same position. |
| `FuzzLimitAndCursorQuery` | `internal/adapters/inbound/http/page` | FuzzLimitAndCursorQuery: any raw query string never panics the query readers, and Limit only ever returns a value inside 1..MaxLimit. |
| `FuzzConsumersHandleEventData` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleEventData: a well-formed CloudEvent envelope around ANY data payload never panics a consumer and ends in an acceptable outcome. |
| `FuzzConsumersHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzConsumersHandleRawMessage: any bytes at all on a topic never panic a consumer and are skipped (nil): a non-CloudEvent is logged and committed past. |
| `FuzzAnalyticsConsumerHandleMessage` | `internal/adapters/inbound/kafka` | FuzzAnalyticsConsumerHandleMessage: any of this context's own three event types, with any data and any subject, never panics the projector's consumer. With a never-failing projection and dead-letter writer the outcome is always ni |
| `FuzzAnalyticsConsumerHandleRawMessage` | `internal/adapters/inbound/kafka` | FuzzAnalyticsConsumerHandleRawMessage: any bytes never panic and are skipped. |
| `FuzzValidID` | `internal/domain/shared` | FuzzValidID: an accepted id is 1..MaxID bytes of the documented alphabet starting alphanumeric. |
| `FuzzValidTextN` | `internal/domain/shared` | FuzzValidTextN: accepted text is trimmed, non-empty, within the limit and free of control characters. |
| `FuzzNewNodeID` | `internal/domain/scorecard` | FuzzNewNodeID: any string either is refused, or is a valid aggregate id without ':' that forms a scorecardId which splits back into the same node and window. |
| `FuzzParseWindow` | `internal/domain/scorecard` | FuzzParseWindow: only 7d and 30d parse, and a parsed window has a positive duration. |
| `FuzzObservationConstructors` | `internal/domain/scorecard` | FuzzObservationConstructors: no id, kind or instants make a constructor panic, and what it returns always passes the validation RecordObservation applies. |
| `FuzzParseRange` | `internal/analytics/report` | FuzzParseRange: no `from`/`to` query value panics; every refusal is a parameter error (400); an accepted range holds 1 to 366 whole UTC days starting at midnight. |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestCursorRoundTripProp` | `internal/adapters/inbound/http/page` | TestCursorRoundTripProp: Decode(Encode(p)) == p for every position with a non-empty id. |
| `TestPagesConcatenateToTheFullListProp` | `internal/adapters/inbound/http/page` | TestPagesConcatenateToTheFullListProp: walking a keyset-ordered collection page by page returns every row once, in order, never more than `limit` per page, and ends on a page without a cursor. |
| `TestLimitProp` | `internal/adapters/inbound/http/page` | TestLimitProp: Limit accepts exactly the integers 1..MaxLimit and rejects everything else. |
| `TestScorecardModelProp` | `internal/domain/scorecard` | TestScorecardModelProp drives one scorecard of a random window through random batches of observations (fresh, duplicate, invalid) and recomputes at advancing instants, and checks every result against the independent reference abov |
| `TestComputeProp` | `internal/domain/scorecard` | TestComputeProp: Compute agrees with the counting reference, is independent of the order of its input, and always satisfies the Metrics invariants (rates in [0,1]). |
| `TestGradeForProp` | `internal/domain/scorecard` | TestGradeForProp: below MinObservations there is no grade (and only then); the grade is the documented one; and a metric moving in its good direction never worsens the grade. |
| `TestAckIsLateProp` | `internal/domain/scorecard` | TestAckIsLateProp: an acknowledgement is late from 90% of the ack window on (always at or after ackBy), never late at the issue instant of a real window, and lateness is monotone in time. |
| `TestObservationConstructorsProp` | `internal/domain/scorecard` | TestObservationConstructorsProp: the judgement each constructor attaches is the documented one. |
| `TestBreachesProp` | `internal/domain/scorecard` | TestBreachesProp: a breach is exactly a healthy-to-unhealthy move: none when nothing moves, none on a recovery, one per crossed bound in table order. |
| `TestIdentifiersProp` | `internal/domain/scorecard` | TestIdentifiersProp: a window and a node id survive the scorecardId round trip, and the parsers accept exactly the documented alphabets. |
| `TestInstantProp` | `internal/domain/scorecard` | TestInstantProp: the stored form of an instant is UTC, on a microsecond, within a microsecond below the original, and stable under repetition. |
| `TestComputeInboundProp` | `internal/domain/scorecard` | TestComputeInboundProp: the inbound metrics only read what is inside the window, the p95 is the nearest-rank one, the accuracy is a rate, and the 30d view never knows less than the 7d one. |
| `TestJoinInboundProp` | `internal/domain/scorecard` | TestJoinInboundProp: a receipt never takes negative time (clock skew is clamped to zero), and the duration is whole minutes. |
| `TestRestoreProp` | `internal/domain/scorecard` | TestRestoreProp: a coherent snapshot always restores into a scorecard whose own snapshot is the same; a snapshot that breaks exactly one invariant is always refused as corrupt (never a bare error, never a panic, never accepted). |
| `TestFastTierAssessProp` | `internal/domain/scorecard` | TestFastTierAssessProp drives the FastTierEligibility policy alone, with rates ON the 0.90 and 0.95 bars and a day clock, against the reference: suspension below 0.90 (the bar itself keeps the node), reinstatement only at 0.95 or  |
| `TestScorecardModelPropCoverage` | `internal/domain/scorecard` | The generator-coverage twin of `TestScorecardModelProp`: every action, every accepted/refused outcome, every event kind, PROVISIONAL and GRADED A-D, and both steps of a reinstatement streak are reached at rapid's default 100 checks. |
| `TestPurchaseOrderFactsMergeProp` | `internal/domain/scorecard` | Merge only fills (a known instant is never overwritten, the stored identity stays), is idempotent, has the empty facts as right identity; CanJudgeAck/CanJudgeHandover follow the instants they need. |
| `TestIntakeAndRecomputeServiceModelProp` (+ `...Coverage`) | `internal/application/usecases` | The service model (see "Model-based coverage"). |
| `TestParseRangeProp` | `internal/analytics/report` | Absent bounds default to the 30 days ending today (UTC, any caller zone); malformed, inverted and >366-day ranges are refused with the named error; an accepted range is `[from, to+1d)` at UTC midnight and prints back as asked. Bounds of 1/365/366/367 days are drawn explicitly. |
| `TestBoundKindsProp` | `internal/analytics/report` | Reference oracle (insertion sort, count desc then kind asc): top-N and the "other" sum agree, no count is lost, the input is never edited. |
| `TestNormalizersProp` | `internal/analytics/report` | Each normalizer keeps exactly its vocabulary, folds the rest into UNRECOGNISED, and is idempotent. |
| `TestComputeFreshnessProp` | `internal/analytics/report` | No event: no freshness; otherwise the instant comes back in UTC and the lag is max(0, seconds since). |
| `TestTierRowsProp` | `internal/analytics/report` | Rows are the flips summed per (day, tier), one per pair, ordered by day then SAME_DAY, NEXT_DAY, other; independent of the input order (metamorphic). |

## Model-based coverage

Fleet standard section 1 (classes A-E) applied to every package under `internal/domain/*`, the
analytics region `internal/analytics/report` (it is in the mutation loop) and the main use-case layer.

| Package / unit | Class | Test |
|---|---|---|
| `scorecard`: `NodeScorecard` (Open, RecordObservation, Recompute, Snapshot/Restore; holds the FastTierEligibility state) | A | `TestScorecardModelProp` + `TestScorecardModelPropCoverage` (upgraded, see below) |
| `scorecard`: `FastTierState.assess` (the policy alone) | A (sub-state of the aggregate) | `TestFastTierAssessProp` (wave 1) and inside the aggregate model |
| `scorecard`: `Compute`, `GradeFor`, `Breaches`, `AckIsLate`, observation constructors, inbound metrics, `Instant` | B | wave-1 properties (`TestComputeProp`, `TestGradeForProp`, `TestBreachesProp` now also checks value and threshold, ...) |
| `scorecard`: `PurchaseOrderFacts` (value object, fill-only Merge) | B | `TestPurchaseOrderFactsMergeProp` (new) |
| `scorecard`: `NewNodeID`, `ParseWindow`, `ScorecardID` | D | `FuzzNewNodeID`, `FuzzParseWindow`, `TestIdentifiersProp` (wave 1) |
| `scorecard`: events, constants | E | plain structs, checked as postconditions of the model |
| `shared` (`ValidID`, `ValidTextN`, `Instant`, error kinds) | B/D | `FuzzValidID`, `FuzzValidTextN` (wave 1); error kinds are E |
| `analytics/report`: `ParseRange` | D + B | `FuzzParseRange`, `TestParseRangeProp` (new) |
| `analytics/report`: `BoundKinds`, normalizers, `ComputeFreshness`, `TierRows` | B | new properties above; `History`, `GradeMix`, `BreachRows`, `TierCurrent` keep their example tests (gremlins: 100% killed) |
| `analytics/report`: `Event.Validate`, vocabulary | B/E | example tests (100% killed); the consumer fuzz targets decode into it |
| `application/usecases`: `Intake` (every handler) + `Recompute` | service model | `TestIntakeAndRecomputeServiceModelProp` + `...Coverage` (new) |

**Upgraded aggregate model (`TestScorecardModelProp`).** Wave 1 already had an independent reference
(counts, the Grading bars, the alert table, the FastTierEligibility hysteresis) and a Restore round trip.
Added: refused commands assert `errors.Is` AND that version, count, due flag and the stored observation
are unchanged (a duplicate with another payload, five kinds of invalid observation, a refused `Open` of a
bad node / window / observation that must be a validation error and never a corrupt-snapshot one);
`DueForRecompute` predicted exactly before every recompute (dirty or something left the window) and
not due a microsecond before the oldest observation expires; every event compared field by field
(`NodeScorecardUpdated` as a whole struct; breaches and tier flips with their value and threshold, metric
and node); identity, state and metrics compared with the model after every step; the persisted
observations are exactly the model's; Restore of a snapshot with every instant re-zoned gives back the
UTC form, and writing into a snapshot after Restore changes nothing. New actions `badDay` (late handovers,
broken promises and late acks: D, breaches, suspension) and `advance` (the next step of the fast-tier
lifecycle through the same checked commands: graded day, bad day, then good days), because uniform draws
reached a full three-day reinstatement in only a few runs. The aliasing and re-zone checks run on one
check in four: they cost three more sorted snapshots, and gremlins re-runs the package once per mutant.
The coverage twin asserts every action, every outcome (accepted record/recompute, refused
duplicate/invalid/open, expiry, each event kind, suspended with streak 0, 1 and 2) and the states
PROVISIONAL and GRADED A-D at rapid's default 100 checks (verified with `-count=200`).

**Service model (`TestIntakeAndRecomputeServiceModelProp`).** Every intake handler, redelivery (one single
command in three is re-sent at once with the same CloudEvents id: applied/ignored becomes `duplicate` and
the store's row counts and version sum do not move; a refusal is rolled back by the unit of work and is
refused again), an acknowledgement or handover refused as `ErrPurchaseOrderUnknown` that applies once its
purchase order is issued (`retryUnknown`), first-shipment/first-receipt-wins, ignored non-attributable
causes and A4 events, envelopes without an id or type, good and bad days, clock jumps beyond 30 days, and
`Recompute.Run`, over the in-memory store. The model keeps its own inbox, facts (fill-only), shipments,
receipts and judges each observation itself (A7 late bar and the handover deadline, both drawn on the
bar and a microsecond either side; A3 deliveredAt fallback; A8 causes). Grading is the aggregate's own
(model-tested above): the model feeds its predicted observations to one shadow `NodeScorecard` per
scorecardId and requires the stored scorecard to equal its shadow after every step, `Run`'s result to be
the number of due shadows and their events, the outbox to hold exactly those events, and each event to
encode (real `kafka.Encoder`) and decode (`cloudevents.Decode`) as CloudEvents 1.0 with the documented
type, source, subject = Kafka key = scorecardId, and topic (`.events` / `.analytics`). A second `Run` at
the same instant does nothing. This context has no REST Idempotency-Key (reads only, ADR 0002 A21): the
CloudEvents id in the inbox is its only idempotency key.

Every new property was checked against a hand mutation (`go test -overlay`, worktree untouched), each
failing and shrinking: breach value/threshold, tier threshold, Restore keeping the zone, a duplicate
overwriting, reinstatement a day late, `DueForRecompute` strict, Open accepting a bad window, a
redelivery re-applying, Run publishing nothing, one window only, the A3 fallback shifted, a second
receipt winning, the A7 and handover bars, Merge overwriting, the 366-day bound, the BoundKinds tie
break, TierRows direction, freshness zone and a normalizer passing "" through.

## Not covered, and why

- MCP has no hand-written argument decoder (the SDK decodes the typed input against the tool schema), so `FuzzToolArguments` drives the two tools end to end over the in-memory transport instead.
- The REST handlers beyond the NUL check and the shared pagination page package, the outbox encoder/relay and the Postgres adapters: example, BDD and integration tests (testcontainers, Docker) cover them; they are the next targets. `make check-all` does not run the integration suite.
- The analytics read side: `internal/analytics/report` now has properties (above); `reportshttp` and the projection store (`analyticsstore`, Postgres and its memory twin) have example and contract tests only. A replay property of the projection (same events twice, or in another order, give the same reports) is the next target there; it needs the Postgres store to be meaningful (the memory twin only mirrors it).
- Transient-failure paths of the consumers (retry/backoff, DLQ write failures) stay with the existing loop tests: the fuzz targets deliberately use never-failing fakes.

## Findings

- **Fixed (pure bug fix, own commit):** `decodeStrict` in the A2A adapter used `dec.More()` to reject trailing data; it is false before a closing bracket, so a skill request such as `{}}` was accepted. The second token must now be EOF. Found by `FuzzDecodeStrictAcceptsOnlyOneJSONValue` (seed `{}}` is in the corpus).
- **Observation (no change made):** `FuzzConsumersHandleEventData` allows exactly one non-nil, non-poison outcome with never-failing stores: `usecases.ErrPurchaseOrderUnknown`. An acknowledgement or handover that arrives before its purchase order is known is returned as a transient error (retried with bounded backoff, then dead-lettered by the consume loop), by design (ADR 0003). Every other outcome must be nil or `errPoison`.
- **Observation (no change made):** the analytics projector's `HandleMessage` retries a transient projection failure forever (no attempt bound, by design, ADR 0014); the fuzz targets use a never-failing projection and dead-letter writer, so only the deterministic paths (skip, project, dead-letter) are exercised.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
