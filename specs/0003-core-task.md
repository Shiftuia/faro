# Spec 0003: Pure Core Task Aggregate, Stage Graph, and Work-Type Loader (`0003-core-task`)

- **Phase / Step:** Ф3 step 3 (`docs/phase-3-slice.md` row 3)
- **References:** [ADR-0001](../docs/adr/0001-faro-architecture.md) §1–§2, §5–§6, §9, §13; [ADR-0002](../docs/adr/0002-task-store.md) §2–§4; [ADR-0003](../docs/adr/0003-contracts-and-codegen.md) §9; `docs/PROJECT_SPEC.md` (FR-11, FR-12, FR-25, FR-27, FR-34, FR-39, FR-66, FR-70, FR-93, FR-100, FR-106, FR-107; NFR-4, NFR-6, NFR-7, NFR-8, NFR-10, NFR-12, NFR-19); `acceptance/step3/README.md`
- **Kill metric / date:** Zero nondeterministic replay diffs and 100% pass of `acceptance/step3` across 3 consecutive `make check` runs by 2026-12-04.

## Scope
Deliver the pure task/run/gate state machine (`core/task`), the pure stage-graph validator and evaluator (`core/graph`), the IO-free byte loader (`worktype`), and the `gate.v1` `answer.extend_budget_s` contract fix. Full `Job` assembly (`lease_request` resource numbers, workspace/account details) stays deferred to step 4 (`0004-core-queue-ops`).

## Key Decisions
| area | decision |
|---|---|
| `core/graph` | Pure validator/evaluator over `contract.WorkType`: enforces every per-declaration `x-faro-loader-rule` (unique stages, entry/edge targets exist, reachability, single target per edge, producible outcomes & completeness, allowed contracts/params per kind, agent vs faro role/permissions, `gate_kinds`, `terminal_outcomes == reachable ends`, workspace slots for aliases) and `Interruptible(kind)` from `x-faro-interruptible`. |
| `worktype` | Byte-only loader outside `core` (added to ADR-0001 §1 and `.go-arch-lint.yml`); strictly decodes via `contract/decode`, enforces `filename == name + ".json"` and cross-file alias uniqueness, runs `graph.New`, computes RFC 8785 canonical JSON SHA-256 (`Ref.SHA256`), and returns declarations sorted by name. |
| `core/task` | Pure `Apply(State, Input, Env, IDSource) (Output, error)` over the 8 task inputs (`task.submitted`, `task.cancelled`, `task.claimed`, `gate.answered`, `stage_run.admitted`, `stage_run.started`, `stage_run.ended`, `stage_run.lease_observed`). Deep-copies state, never mutates inputs, uses only UTC `time.ParseInLocation(..., time.UTC)` and `errors`/`strconv`. |
| Fail-closed & precedence | Non-task/unknown kinds, payload type mismatches, nil/foreign `task_id`, or unknown state enums return a Go error and zero `Output`. Rejections return unchanged state and one `event.rejected` following pinned precedence (`unknown_entity`, terminal `invalid_transition`, run/gate guards). |
| Cancel, ladder, gates, leases | Recorded cancel (`stop_cause = cancel` or `pending_intent = cancel`) wins at `stage_run.ended` (V-11) with `CloseRun` set (G-1). Failure ladder counts consecutive same-stage failures (reset across gate resumes), enforces `(stage, class, signature)` breaker (except `limit`/`auth`), derives retry `stage_run.created` in the same transaction (G-5). Gates build from `x-faro-gate-kinds` with deadline only on `cancel` default (Q3). `lease_observed` settles by higher `(history_gen, rev)` while keeping a terminal run's terminal view (G-10, V-5, R-9). |
| `gate.v1` gap | Optional `answer.extend_budget_s` (`integer`, `60..86400`) added to `contracts/gate.v1.json`, regenerated into `contract/types_gen.go`, covered by valid and invalid examples, and forwarded from `gate.answered` into `gate.Answer` and resumed `stage_run.created.inputs.extend_budget_s`. |

## Acceptance Criteria
- **AC-1:** `make contracts` regenerates `contract/types_gen.go` cleanly with `Answer.ExtendBudgetS`; valid and invalid `gate.v1` examples pass `acceptance/step1`.
- **AC-2:** `core/graph`, `worktype`, and `core/task` pass all `acceptance/step3` suites (190-pair transition table, fail-closed checks, scenarios R-1/R-2/L-3/L-3b/L-6/R-9/G-2, retry ladder, gates, 60-seed random property oracle, determinism with shuffled maps, 29 loader/graph breakers, and purity checks).
- **AC-3:** `core/task` and `core/graph` satisfy `TestCoreIsPure` and `TestPackagesArePure` (no IO, `fmt`, `encoding/json`, `regexp`, `reflect`, randomness, or non-UTC `time`); `worktype` imports no filesystem/network packages and passes `go-arch-lint`.
- **AC-4:** `go clean -testcache` followed by three consecutive `make check` runs pass cleanly with zero diff under `acceptance/`.
