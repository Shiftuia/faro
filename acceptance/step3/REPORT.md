# Step 3a report: acceptance tests for `0003-core-task`

Brief: `plan/f3-03a-acceptance.md`. Branch `f3-step3`. Only `acceptance/step3/` changed.

## What was written
| file | content |
|---|---|
| `README.md` | the interface (`core/graph`, `worktype`, `core/task`), envelopes, rejection precedence, the transition table, ladder, gates, lease settle rule, and what step 3 does not pin |
| `helpers_test.go`, `inputs_test.go` | the `world` driver (explicit time, seq and ids), input builders from the contract examples |
| `oracle_test.go` | the invariant oracle; it runs after **every** `Apply` of every test, and also re-runs `Apply` on a JSON copy to check determinism and purity |
| `table_test.go` | 19 fixtures × 10 input variants = 190 classified pairs, plus fail-closed errors; the pair list is checked against the event, task-state and run-state enums of the contract |
| `scenarios_test.go` | R-1, R-2, L-3, L-3b (b2–b4), L-6, R-9 (9b, 9c), and G-2 steps 1 and 3 at core level |
| `ladder_test.go`, `gates_test.go` | the retry ladder for every failure class; gates from `x-faro-gate-kinds`; answers and refusals; what admit, started and ended record |
| `property_test.go` | 60 fixed seeds (12 with `-short`) of random input scripts, a reachability check on the generator, and byte-equal determinism with maps rebuilt |
| `graph_test.go` | graph evaluation, `x-faro-interruptible`, the loader, 20 loader-rule breakers, 9 malformed-file breakers, and the content hash |
| `source_test.go` | the packages exist; `core/task` and `core/graph` import only the standard library without IO, `contract` and `core`; `worktype` does no IO |

## State at this commit
`core/task`, `core/graph` and `worktype` do not exist yet, so the package does not compile. That is expected.

I checked the tests against a scratch reference implementation (about 750 lines, kept under `$TMPDIR` and loaded with `go test -overlay`; not committed):
- every test passes except `TestPackagesArePure`, which reads the package directories, and an overlay cannot provide them;
- nine mutants of the reference were each caught:
  - the cancel does not win at `ended`;
  - the settle rule takes an equal rev;
  - a terminal view is not frozen;
  - a second `stop_job` in b4;
  - decision options are built from a map;
  - `Apply` writes into its input;
  - the transient backoff is off by one;
  - the loader hashes the raw bytes;
  - an unreachable stage is accepted.

`gofmt` and `go vet` are clean. `golangci-lint` cannot run until the packages exist. Every switch over a contract enum lists all values, for `exhaustive`.

## Decisions taken here (also in the structured result as questions)
1. **The loader is `worktype`, not core.** It must decode bytes strictly (`contract/decode`), and core may not import `encoding/json` or the validator. The pure part is `core/graph.New(contract.WorkType)`. ADR-0001 §1 and `.go-arch-lint.yml` need a row for `worktype`.
2. **Step 3 pins only the identity fields of `start_job`'s job.** The resource profiles `agent` and `light` have no cpu or memory numbers anywhere in config or the contracts, so `lease_request` cannot be built yet. Step 4 must decide where those numbers come from.
3. **Ladder readings.**
   - Execute session loss: resume `resume_attempts` times, then fresh, then gate.
   - Deliver: one new attempt, then gate.
   - `limit` resumes the failed run's session (as in the `stage_run.created` example).
   - Streaks count consecutive failures of the same stage. Amendment 3c: a resolved failure gate resets the streak.
4. **Settle rule.** A terminal run whose stored view is terminal keeps that view (R-9 9c), which narrows event.v1's "stored if higher". A run with no known lease accepts a view only while `starting` or `stopping`.
5. **Errors vs rejections.** An unknown kind, a wrong payload type, a foreign or missing task id, or an unknown enum in the state are Go errors. R-6's `event.rejected(schema_invalid)` is the engine's, after decode (step 6). `stale_attempt` is also the engine's.
6. **`extend_budget_s`.** The implementation added gate.v1 `answer.extend_budget_s`; amendment 3c pins that it reaches the resumed run.

## Housekeeping
A one-line scratch file `/home/shiftuia/dev/faro-wt/step3-scratch-ignore` was created by mistake outside the repository, and this run had no permission to delete it. It is safe to remove.

## Amendment 3c (after implementation 5b1b3ba)
| item | change |
|---|---|
| staticcheck QF1001 | The negated disjunctions in `graph_test.go` (`isLowerHex`) and `source_test.go` (`TestPackagesArePure`) were rewritten. With `-QF1001` removed from `.golangci.yml` locally, `golangci-lint run ./...` reports 0 issues. `.golangci.yml` itself is not changed here: the implementer removes the line. |
| step 1 lint fixture | `acceptance/step1/lint_fixture_test.go` now writes the exhaustive fixture into its own package `core/zzexhaustivefixture` with a fixed name, instead of picking a name from a random file of a recursive walk. |
| streak reset | `TestFailureStreakResetsAcrossAResolvedGate` covers transient, execute session loss and deliver. A control case shows the reset comes from the gate. |
| extend budget | `TestExtendBudgetReachesTheResumedRun` checks that the value is stored with the answer, reaches `inputs.extend_budget_s` at the claim, and is not carried by later ladder retries. `TestExtendBudgetIsBoundedInTheContract` checks the bounds 60..86400 and that the field stays optional. |
| checks | `go clean -testcache`, then three `make check` runs (two more of them after a fresh `go clean -testcache`): all green, 0 lint issues. |
