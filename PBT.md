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

## Not covered, and why

- MCP has no hand-written argument decoder (the SDK decodes the typed input against the tool schema), so `FuzzToolArguments` drives the two tools end to end over the in-memory transport instead.
- The REST handlers beyond the NUL check and the shared pagination page package, the outbox encoder/relay and the Postgres adapters: example, BDD and integration tests (testcontainers, Docker) cover them; they are the next targets. `make check-all` does not run the integration suite.
- The analytics read side (`internal/analytics/report`, `reportshttp`) has example tests only.
- Transient-failure paths of the consumers (retry/backoff, DLQ write failures) stay with the existing loop tests: the fuzz targets deliberately use never-failing fakes.

## Findings

- **Fixed (pure bug fix, own commit):** `decodeStrict` in the A2A adapter used `dec.More()` to reject trailing data; it is false before a closing bracket, so a skill request such as `{}}` was accepted. The second token must now be EOF. Found by `FuzzDecodeStrictAcceptsOnlyOneJSONValue` (seed `{}}` is in the corpus).
- **Observation (no change made):** `FuzzConsumersHandleEventData` allows exactly one non-nil, non-poison outcome with never-failing stores: `usecases.ErrPurchaseOrderUnknown`. An acknowledgement or handover that arrives before its purchase order is known is returned as a transient error (retried with bounded backoff, then dead-lettered by the consume loop), by design (ADR 0003). Every other outcome must be nil or `errPoison`.
- **Observation (no change made):** the analytics projector's `HandleMessage` retries a transient projection failure forever (no attempt bound, by design, ADR 0014); the fuzz targets use a never-failing projection and dead-letter writer, so only the deterministic paths (skip, project, dead-letter) are exercised.

- cloudevents.Decode tolerates member order and numbers beyond float64 inside `data` (harness-template decision 0003): the SDK failed the envelope, dropped the members after `data` or cut `data` short, so a valid event was rejected as not-a-CloudEvent. `cloudevents_order_test.go` pins it.
