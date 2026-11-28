# Step 3a report: acceptance tests for `0003-core-task`

Brief: `docs/archive/plan/f3-03a-acceptance.md`. Branch `f3-step3`. Only `acceptance/step3/` changed.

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

## Amendment 3e (review 0007)
Brief `docs/archive/plan/f3-03e-acceptance-amend.md`. The 15 majors are pinned as five numbered README rules, not one at a time. The tests are in `review0007_test.go`, and the oracle carries rules 3–5 into every other test.

| rule | how it is tested |
|---|---|
| 1. everything core emits satisfies its contract | Mismatched result builders: schema, routing key and body status disagreeing, for execute and deliver, and under a recorded cancel. Decision-gate boundaries: 200/201 labels, 64/65 ids, 4000/4001 questions, empty values, a default not among the options, duplicate ids. A limit without `resets_at`. `MaxInt64`, `MaxInt64/2`, and the last valid second ±1 (9999-12-31T23:59:59Z) for gate deadlines and backoffs. Every option/value pairing of a gate answer. The oracle checks `start_job` timeouts. |
| 2. identity fixed once observed | An unfenced deliver admit is refused and the fenced one pinned (and the `table_test.go:238` row fixed). `started` with a foreign or null ref after an early observation, on the start path and on the stop path. Retries admitted with another account, model or effort, or no route, after `limit`, `transient` and `lost`. |
| 3. intents and own actions settle | `pending_intent` is cleared on both endings, and the oracle exemption is removed. `released`/`draining(client_release)` and `granted` do not stop the run; `expired`, `draining(session_expired)`, `revoked` and `unknown` do. |
| 4. full validation, no aliasing | 20 nested-enum mutations across task, runs and gates, each under two inputs. A post-`Apply` scribble over a third `Apply`'s output, made from deep copies, runs in the oracle on every transition. An explicit usage-counter test. An error must return exactly `task.Output{}`. |
| 5. spec is data | Decision options derived from `x-faro-gate-kinds`. A generated table with no hand-spelled option or effect literals. Gate edges paired with their context. JCS known answers: research.json `acedd0cf…`, and version 1000000 in four spellings `a60432df…`, computed independently. Stable diagnostics over 50 loads. The oracle computes the settle result. |

**Checked how.** Every new failure on `9d8dae8` was traced to its intended cause (see the README's expected-failure list). No unintended mismatches remained after one test fix: a deliver case called `toRunning` twice. A cross-check: the JCS known answer for research.json already equals the implementation's hash, and only the non-integer spellings differ. `golangci-lint run ./acceptance/...` reports 0 issues.

**`make check`** after `go clean -testcache` fails only in `go test`, on the tests listed in the README as expected to fail. Generation, diff, vet, lint and arch-lint pass.

### Decisions taken here (questions with defaults)
1. A result that does not fit its stage takes the invalid_output path (run `failed(invalid_output)`, then a failure gate), not a rejection. A rejection would strand the run, because the worker sends one terminal report.
2. A limit without `resets_at` is stored as `protocol_error`, and the gate context says `protocol_error`.
3. Timestamp overflow or out-of-range is a Go error with `task.Output{}`, not a rejection: the config is inconsistent with the contract (NFR-4).
4. A mispaired gate answer is refused with `schema_invalid`.
5. A foreign or null lease ref in `started` is refused with `invalid_transition`; a retry admitted with another route is refused with `invalid_transition`. `route.source` may change (for example to `resume`). The route rule covers ladder retries of `limit` and `transient`, and runs with `resumed_from`; fresh session-loss retries and runs after a gate resume are not pinned.
6. Faro's own release is identified only by `end_reason = client_release`. `client_cancel` (an abandoned release, which happens while stopping) is not treated as own in `starting`/`running`.
7. "Generated table" is checked as a `// Code generated` Go file under `contract/` or `core/` that mentions `x-faro-gate-kinds`, plus no hand-written core string literal equal to a gate option id or effect.
8. Loader diagnostics pick the smallest `(instance path, keyword)` by plain string order of the JSON Pointer.

## Amendment 3g (verification 0008)
Brief `docs/archive/plan/f3-03g-amend-and-fix.md`, part 3g only; 3h is the implementer's.

| finding | tests |
|---|---|
| R4-1 | The README pins the `x-faro-gate-kinds` shape (`agent_default`, `default`, `agent_options`, ordered `options` with `label` and `requires`). `gateKinds` reads only those members, and replaces the substring helper `extendOptions` and every `<…>` check. `TestR41GateKindsAreStructured` checks the shape and that no member is unknown. `TestR41GeneratorReadsStructureNotProse` runs `make contracts` in copies of the tree: rewording the notes leaves the generated code (comments aside) unchanged; dropping `requires` changes it; six unknown or ill-typed members each make it fail. |
| R4-2 | Ids with a space (inside, leading, trailing), tab, LF, CR, VT, FF, BEL, NUL or DEL, and one bad id next to a good one, take the invalid_output path. Cyrillic and punctuation ids are accepted. Cyrillic boundaries for label (200/201), id (64/65) and question (4000/4001) count characters, not bytes. |
| R4-3 | Every fixed decision option id, as an agent option and as the agent's default, takes the invalid_output path. |
| R4-4 | `resets_at` = ts, ts − 1 s and ts − 5 h give `protocol_error` and a gate; ts + 1 s retries with `retry_after` = ts + 1 s. |
| R4-5 | Admitting a run whose `resumed_from` names no run is an error (with `task.Output{}`, checked by the oracle), with the same route, another route, or none. |
| R4-6 | The failure gate's options equal the contract's in order, with labels and effects, for both the ladder and the delivery rejection. The decision gate's fixed options carry contract labels. |

`go clean -testcache && make check`: generation, diff, vet, lint and arch-lint pass. `go test` fails only on the tests listed in the README under "Expected to fail until step 3h"; the README says why for each.

### Decisions taken here (questions with defaults)
1. The table shape is as in the README:
   - `agent_default` is required on every kind;
   - `default` exists iff it is false;
   - agent options are the member `agent_options {effect}`;
   - fixed options keep object form, in contract order, each with `effect`, `label` and optional `requires`.
   - The order matches `$defs/options_failure`.
2. Contract order means document member order. The test reads it with a token decoder, and the generator must keep it.
3. The key rule's "whitespace" means ASCII whitespace. Non-ASCII spaces such as U+00A0 are not pinned.
4. R4-5 is pinned at admission only, where the predecessor's route is read.
5. With R4-3, a decision gate can never get a default of `cancel`, so the decision-deadline path is unreachable. I added no test for it. If the orchestrator wants an agent's default to be allowed to name the fixed `cancel`, that rule needs its own decision.

## Amendment 3i (reviews 0010 and 0011)

The README's rules 6–10 are the acceptance criteria for this amendment. The oracle now validates stored bodies against their declared result schema, checks terminal storage constraints, compares valid report metadata field for field, and exercises aliasing with the original typed shapes intact.

### Expected failures on `af2fc43`

| Rule | Failing tests | Baseline behavior |
|---|---|---|
| 6 | `TestPersistableResultBodies`, `TestMalformedStoredResultFailsClosed` | Incomplete, unknown, null, and inconsistent body members bypass the selected result contract. A stored unknown enum or a question on a done result survives reloading. |
| 6 | `TestTerminalMetadataIsPersistable`, `TestDecisionQuestionMustBePersistable` | Duplicate invocation numbers, reversed transcript offsets, and NUL questions reach the returned records. Valid metadata, empty transcript ranges, null metadata, and line breaks are controls. |
| 6 | `TestDeliveryOutcomeReferenceUsesCharacterBound` | A multibyte reference within or exactly at the character limit is lost from both outcomes. The oversized and nullable references are controls. |
| 7 | `TestAdmitChecksDeliveryRepoAndStageRoute`, `TestPinnedRetryWithNullPredecessorRouteFailsClosed` | A foreign repo lease and an invalid route for the stage can admit a run. A null predecessor route removes the retry pin. The previous unknown-predecessor test remains in place. |
| 7 | `TestHostresIdentityIncludesSession`, `TestResolvedNullHostresRefRulesOutFirstObservation` | A matching lease ID can change sessions. A stopped lookup resolved with a null ref still permits a first observation. |
| 8 | `TestAgentDefaultMustNameAnAgentOption`, `TestDecisionUsesRegeneratedFixedPolicy`, `TestGeneratorRejectsDuplicateSchemaMembers` | An unoffered fixed cancel passes. In the regenerated table, an agent default still wins and agent options receive empty effects. Duplicate option and root JSON members pass schema ingestion. |
| 9 | `TestGateResumeReentersQueueInWriterOrder`, `TestTimestampPrecisionAtRetryBoundary`, `TestTypedResultBodiesHaveValueSemantics` | Resume retains the old queue sequence. The wire and typed boundaries accept overprecision. Typed result slices alias inputs. Nanosecond admission and whole-second backoff are controls. |
| 10 | `TestWorkTypeStageKeysUseCommonRule` | Consistently renamed declarations accept keys containing spaces and control bytes. The length bounds and valid multibyte and punctuation keys are controls. |

`go clean -testcache` followed by `GOLANGCI_LINT_CACHE=/tmp/faro-3i-golangci-cache make check` reaches the Go test phase. Contract generation, drift checking, vet, lint (`0 issues.`), and architecture checks pass. Only the tests above fail. The isolated fixed-policy test reaches gate creation, and the duplicate-member test's single-member control generates successfully.

### Open questions and pinned defaults

1. **Malformed terminal metadata.** Settle it as `failed(protocol_error)` with persistable metadata and `CloseRun`. A recorded cancel still controls the task outcome.
2. **Delivery reference overflow.** Keep delivery successful with a null outcome reference when the combined value exceeds the outcome bound or a component is null. Keep the full value at the character limit.
3. **Decision defaults.** Keep the research rule that an agent can default only to an option it offered. Support the generated fixed-default mode. It supplies its own options, default, and stopping timeout when enabled. A different agent-facing rule for fixed cancel needs a contract decision.
4. **Timestamp precision.** Accept at most nine fractional digits at the strict decoder and typed boundaries, including retry timestamps. Preserve accepted precision through comparisons and whole-second addition.
5. **Queue entry time and typed data.** The resume event sets enqueue sequence and the queued transition's `updated_at`, which gives the writer the new `enqueued_at`. Preserve supported typed JSON slices by value.
6. **Guard outcomes.** An invalid proposed repo or route is `invalid_transition`. A stored null route on a pinned predecessor is an aggregate error. A conflicting observation, including one after a resolved null lookup, is `stale_run`.

## Amendment 3j (review 0012)

The following tests fail with the amendment applied to `94c7354`.

| Test | Failing cases |
|---|---|
| `TestTerminalMetadataIsPersistable` | Duplicate invocation number, nonpositive invocation number, negative invocation usage, reversed offsets on success and failure, and duplicate invocation number in a stopped report under cancel. The oracle checks both fields and compares surviving rows with their reported usage. |
| `TestTerminalTranscriptPathFitsMigration` | Relative path. The terminal projection reaches SQLite with `transcript_path = 'transcript.jsonl'` and fails the migration's absolute-path check. The absolute-path control commits. |
| `TestAgentResultStringsAreValidated` | Invalid UTF-8 in typed Markdown, DEL in the summary, NUL in a source note and a typed open question, escape in finding evidence and a decision option label, bell in decision question text, and NUL or escape in a delivery ref. Unicode Markdown with line breaks and the rejection of a NUL in the commit component pass. |
| `TestStoredResultWithInvalidTextFailsClosed` | Invalid UTF-8 and embedded NUL in stored Markdown survive aggregate validation. |
| `TestBackoffRetryWithMissingPredecessorFailsClosed` | At the deadline, account B admits a waiting execute attempt 2 whose predecessor row is missing. The same route is rejected with intact history. |
| `TestShippedDecisionPolicyCanTimeOut` | With `decision_auto_default` enabled, the checked-in policy rejects a blocked report whose default names the generated fixed `cancel` while its agent option list offers `go`. The test answers as system one nanosecond before and exactly at the deadline. |
| `TestGeneratorRejectsUnsafeTimedDefaults` | The fixed default `cancel` generates with a `resume` effect or an `extend_budget_s` requirement. The stopping default with no required value generates and the regenerated-policy timeout passes. |

## Amendment 3k (review 0013)

With the 3k acceptance changes applied to `7bd6fe2`, `go test ./acceptance/step3 -count=1` reports these failures.

| Criterion | Failing test and cases | Baseline behavior |
|---|---|---|
| AC-1 | `TestInvocationCostDecodesAndPreservesUsage` (`-0`, `-0.000e+2`) | The decoder retains signed zero, and Apply drops the valid invocation and all its token usage. The unsigned zero, positive cost, and rejected negative cost controls pass. |
| AC-2 | `TestDeliveryOutcomeReferenceUsesCharacterBound` (`over_bound`, `over_bound_with_null_commit`) | The delivery schema allows 472 characters and Apply records success. The 471-character path with a commit preserves the full joined reference in both outcomes. |
| AC-3 | `TestAttemptSequenceGapFailsClosed` (`older_attempt_on_the_proposed_account`, `historical_gap_on_cancellation`) | With attempts 2 and 3 missing, the retry starts on attempt 1's account. With only attempt 1 missing, Apply processes cancellation. Both inputs require an aggregate error. |
| AC-4 | `TestShippedDecisionPolicyCanTimeOut` | The shipped wire description only allows a default from the agent's listed options. The blocked result fits the wire shape and the timeout works in core. |

All other executed cases pass. AC-2 supersedes the 3i default for oversized references.
