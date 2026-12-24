# Mutation testing: residual mutants

Measured with gremlins v0.6.0, one worker, one `gremlins unleash ./internal/domain/<pkg>` per package
(`make mutation`, the same loop as the `mutation-fast` CI job). Efficacy is 100.00% in every package.

## NOT COVERED by the cover profile, killed in fact (not equivalent)

| Package | File:line | Mutators | Why it is reported NOT COVERED |
| --- | --- | --- | --- |
| scorecard | `eligibility.go:55` (`f.Suspended && w != Window7d`) | CONDITIONALS_NEGATION | `case` expression of a tagless `switch` |
| scorecard | `eligibility.go:57` (`f.Streak < 0 \|\| f.Streak >= reinstateAfterDays`) | CONDITIONALS_BOUNDARY, CONDITIONALS_NEGATION on both operators (4) | same |
| scorecard | `eligibility.go:59` (`!f.Suspended && f.Streak != 0`) | CONDITIONALS_NEGATION | same |
| scorecard | `eligibility.go:61` (`(f.Streak == 0) != f.StreakDay.IsZero()`) | CONDITIONALS_NEGATION on both operators (2) | same |

Go's cover tool instruments the body of each `case` clause and never the `case` expression itself, so
gremlins sees no covered block on those lines (HARNESS.md "tagless switch" pitfall). The tests execute
and assert all four conditions (`TestFastTierRestoreRefusesACorruptState`,
`TestFastTierRestoreAcceptsEveryLegalStreak`, `TestFastTierStreakBoundErrorNamesTheLargestLegalStreak`):
each of the 8 mutations, applied by hand, fails `go test ./internal/domain/scorecard`.

Their cost is on the mutator-coverage figure only: scorecard measures 93.94%, so `.gremlins.yaml`
carries `mutant-coverage: 93`. Rewriting `FastTierState.validate` as an `if` chain (production,
behaviour-preserving) moves those lines into covered blocks and lets the gate rise to 99.

## Equivalent mutants

None.

## Wave 2 (model-based tests): before / after per package

`mutation-fast` (ci.yml) and `make mutation` already loop over EVERY `internal/domain/*/` package plus
`internal/analytics/report/` (one `gremlins unleash` each, `|| exit 1`, timeout 30 min), so every class-A
package (`scorecard`) was already gated on PRs: ci.yml and the Makefile are unchanged. Thresholds stay
plain numbers (`efficacy: 99`, `mutant-coverage: 93`). Measured with gremlins v0.6.0 and the repo's
`.gremlins.yaml`, private GOCACHE, `go clean -testcache` first; killed / lived / not covered / timed out:

| Package | Before (origin/develop) | After (this branch) | Efficacy | Mutator coverage |
| --- | --- | --- | --- | --- |
| `internal/domain/scorecard` | 124 / 0 / 8 / 0 | 124 / 0 / 8 / 0 | 100.00% | 93.94% (the 8 tagless-switch `case` lines above) |
| `internal/domain/shared` | 31 / 0 / 0 / 0 | 31 / 0 / 0 / 0 | 100.00% | 100.00% |
| `internal/analytics/report` | 59 / 0 / 0 / 1 | 59 / 0 / 0 / 1 | 100.00% | 100.00% |

The scores did not move because wave 1 already killed every covered mutant; the wave-2 tests make the
oracles stronger where gremlins has no operator (event payload values, re-zoned restores, redelivery,
the published CloudEvents), which the hand mutations in PBT.md prove. The `report` TIMED OUT mutant is
`shape.go:53` `24 * time.Hour` -> `24 / time.Hour` in `dayLength`: a zero day length makes the day walk
never advance, the tests hang and gremlins counts it detected (TIMED OUT), not lived.

The scorecard package's tests take longer now (the upgraded model and its coverage twin): a full local
`gremlins unleash ./internal/domain/scorecard` took 3 min 18 s on a loaded machine.
