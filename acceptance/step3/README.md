# Acceptance tests: Ф3 step 3 (`0003-core-task`)

These tests define "done" for row 3 of `docs/phase-3-slice.md`: `core/task` (task and run lifecycle), `core/graph` and the work-type loader. They were written from the ADRs, `PROJECT_SPEC.md`, `acceptance-scenarios.md` and the contracts before any implementation existed (brief `plan/f3-03a-acceptance.md`). **The implementing run must not edit `acceptance/`.** If a test looks wrong, raise it with evidence instead.

Until `core/task`, `core/graph` and `worktype` exist, this package does not compile. That is expected.

## Run
```
go test ./acceptance/step3/                                   # everything
go test -short ./acceptance/step3/                            # 12 instead of 60 random seeds
go test ./acceptance/step3/ -run 'TestRandomSequences/seed=17' # replay one failing seed
```
No network, no clock, no regex. Time is the input's `ts`; the random generator is `math/rand/v2` with fixed seeds (tests only; core imports no randomness).

## The interface the implementation must provide
Three packages. `core/*` stay pure (step 1 `TestCoreIsPure`: no `os`, `fmt`, `encoding/json`, `math/rand`, clock). The loader is not in `core`, because it decodes bytes with `contract/decode`.

### `github.com/Shiftuia/faro/core/graph` (stage-graph evaluation)
```go
type Graph struct{ /* unexported */ }

// New checks one declaration against every x-faro-loader-rule of work-type.v1 except the two that need
// the other files (alias names unique across declarations; file name = name).
func New(decl contract.WorkType) (*Graph, error)
func (g *Graph) Entry() contract.Key
func (g *Graph) Stage(id contract.Key) (contract.WorkTypeStage, bool)
func (g *Graph) Next(from contract.Key, on contract.StageOutcome) (contract.EdgeTo, bool) // the edge (from, on)
func (g *Graph) DecisionAutoDefault() bool

// Interruptible is work-type.v1 x-faro-interruptible (execute true, deliver false).
func Interruptible(kind contract.StageKind) bool
```

### `github.com/Shiftuia/faro/worktype` (the loader; parses only from bytes, no IO)
```go
type Declaration struct {
	Ref   contract.WorkTypeRef // name, version, sha256 of the canonical declaration JSON (FR-12)
	Decl  contract.WorkType
	Graph *graph.Graph
}

// Load decodes every file strictly (contract/decode, faro/work-type.v1), applies graph.New and the two
// cross-file rules, and returns the declarations sorted by name. Key = file name, e.g. "research.json".
// Any failure fails the whole load (FR-11).
func Load(files map[string][]byte) ([]Declaration, error)
```
`Ref.SHA256` is 64 lowercase hex over the canonical JSON (RFC 8785), so whitespace and member order do not change it and any value change does. Non-test files of `worktype` import no `os`, `io/fs`, `path/filepath` or `net`.

### `github.com/Shiftuia/faro/core/task` (the task aggregate: the task, its runs and its gates)
```go
type Task struct {
	Record     contract.TaskRecord
	EnqueueSeq contract.Seq // tasks.enqueue_seq
}
type Run struct {
	Record   contract.StageRunRecord
	LeaseGen int // stage_runs.lease_gen: history_gen of Record.Lease; 0 while Record.Lease is nil
}
type State struct {
	Task  *Task                 // nil: no task yet
	Runs  []Run                 // every stage run of the task, in creation order
	Gates []contract.GateRecord // every gate of the task, in opening order
}
type Env struct {
	Graph             *graph.Graph    // the task's pinned declaration
	Config            contract.Config // the config.applied snapshot in force
	AgentSkillsCommit contract.GitSHA // from that config.applied
}
type IDSource interface{ Next() contract.UUID } // the k-th call returns the k-th derived id (ADR-0001 §2)

type Input struct {
	Event   contract.EventRecord // the envelope as appended (seq assigned); Event.Payload is ignored
	Payload any                  // the typed payload: a contract.EventPayload<Kind> value (not a pointer)
}
type Derived struct {
	Event   contract.EventRecord // see "Envelopes"; Event.Payload stays nil
	Payload any                  // contract.EventPayload<Kind> value
}
type Command struct {
	Record  contract.CommandRecord // see "Envelopes"; Record.Payload stays nil
	Payload any                    // contract.CommandPayloadStartJob or contract.CommandPayloadStopJob value
}
type CloseRun struct { // CloseRunCommands of ADR-0001 §3 (G-1, FR-107)
	StageRunID         contract.UUID
	ReportingCommandID *contract.UUID // the input's causation_id when causation_kind = command: that row becomes done
}
type Output struct {
	State    State
	Derived  []Derived
	Commands []Command
	CloseRun *CloseRun // set exactly by an accepted stage_run.ended
}

func Apply(s State, in Input, env Env, ids IDSource) (Output, error)
```
- **Kinds.** `core/task` applies `task.submitted`, `task.cancelled`, `task.claimed`, `gate.answered`, `stage_run.admitted`, `stage_run.started`, `stage_run.ended`, `stage_run.lease_observed`. Any other kind (the core/ops and engine inputs, a derived kind, an unknown string), a payload whose Go type is not the kind's, a nil `task_id`, a `task_id` other than `s.Task`'s, or an unknown enum value in `s` returns a non-nil **error** and a zero `Output`.
- **Rejection.** A refused input returns `State` deep-equal to `s`, exactly one derived `event.rejected {rejected_kind: the input kind, reason_code, detail}`, no commands, `CloseRun` nil.
- **Ignored.** A lease view that is not newer (below) returns `s` unchanged with no derived event and no command.
- **Pure and deterministic.** `Apply` does not modify `s`; equal arguments (and a fresh equal `IDSource`) give byte-equal `json.Marshal` output; map iteration order never reaches the output.
- **Records stay valid.** Every `Run.Record` validates against `faro/stage-run.v1` and every gate against `faro/gate.v1` after every transition (non-nil slices, e.g. `invocations: []`). Every derived payload and every `stop_job` payload validates against its `event.v1`/`command.v1` payload def.

### Envelopes
| field | derived event | command |
|---|---|---|
| id | `ids.Next()` | `ids.Next()` |
| seq | 0 (the writer assigns) | 0 |
| ts / created_at | the input's `ts` | the input's `ts` |
| task_id | the task | the task |
| stage_run_id | `stage_run.created`: the new run; others: not checked | the run |
| actor | kind `system` | — |
| causation | `causation_id` = input id, `causation_kind` = `event`, attempt null | `caused_by_event` = input id, `not_before` null |
Every new run id and gate id also comes from `ids.Next()`. All ids handed out in one `Apply` are distinct.

## Semantics the tests pin
Sources: ADR-0001 §5, §6, §9, §13; ADR-0002 §3, §4; event.v1 payload descriptions; work-type.v1 and gate.v1 `x-faro-*` tables.

**Rejection precedence** (first match): task-targeted kinds: no task → `unknown_entity` (`task.submitted` on an existing task → `invalid_transition`); task `done`/`cancelled` → `invalid_transition`. Run-targeted kinds (`stage_run.*`, `stage_run_id` names the run): no task or no such run of the task → `unknown_entity`; then, except `lease_observed`, a terminal task → `invalid_transition`.

| input | accepted when | effect |
|---|---|---|
| `task.submitted` | no task | task `queued` from the payload: id = envelope `task_id`, `seq` = `EnqueueSeq` = input seq, `created_at` = ts, `source` = actor |
| `task.claimed` | task `queued` and `stage` = `current_stage` (the entry when unset); else `invalid_transition` | `running`; `stage_run.created` in `waiting`. After a gate resume its `inputs.gate_answer` = the answer's option and reason, and `inputs.extend_budget_s` = the answer's `extend_budget_s` (amendment 3c) |
| `task.cancelled` | see ADR-0002 §3; a task already cancelling (`stop_cause = cancel` or `pending_intent = cancel`) → `invalid_transition` | `queued` → `cancelled`. Current run `waiting` → run `stopped(cancel)`, task `cancelled`, no command. `starting`, or interruptible `running` → `stopping(cancel)` + one `stop_job {cause cancel, grace_s = limits.stop_grace_s}`. Interruptible `stopping(lease_lost)` → `stop_cause = cancel`, no second `stop_job`. Non-interruptible `running`/`stopping` → `pending_intent = cancel`. `blocked` → `cancelled` + `gate.closed(cancelled)` |
| `gate.answered` | gate of the task (`unknown_entity`), open (`gate_closed`), option offered (`unknown_option`), actor in `allowed_actors`, or `system` with option = default at or after the deadline (`not_allowed_actor`) | `gate.closed {resolved, option, by_timeout = actor is system, answer_event_id = input id}`; effect `resume` → `queued`, `current_stage` = the stage of the gate's run; `cancel` → `cancelled` with outcome `gate_id`. Cause `gate_resolved` |
| `stage_run.admitted` | run `waiting` and `ts ≥ retry_after`; else `invalid_transition` | `starting`, `route` stored, `repo_lease_fencing_token` = input seq iff `repo_lease`; one `start_job` |
| `stage_run.started` | run `starting` or `stopping` with `started_at` null; else `stale_run` | `starting` → `running` (`stopping` stays); `started_at` = ts, `unit`, `run_dir`, `hostres_lease` … stored |
| `stage_run.ended` | run `starting`, `running` or `stopping` (`stale_run`); `stopped` only with `stop_cause = cancel` (`invalid_transition`) | run terminal with `ended_at` = ts; `result` = body, `result_schema`, `routing_key`; or `failure_class`, `failure_signature`; `CloseRun`. Then the task, recorded cancel first (below) |
| `stage_run.lease_observed` | the run's lease: `lease_id` = `hostres_lease.lease_id`, else the stored `lease.lease_id`; a run with neither must be `starting` or `stopping`; else `stale_run` | settle rule (below) |

**Task at `stage_run.ended`** (ADR-0002 §3, V-11). A recorded cancel (`stop_cause = cancel` or `pending_intent = cancel`) → task `cancelled` (outcome `cancelled`), and **no** `stage_run.created` and no `gate.opened`, whatever the run reports. Otherwise `succeeded` follows the edge `(stage, routing_key)`: to a stage → `stage_run.created` (task stays `running`); to an end → `done` (outcome `delivered`, cause `graph_end`); to a gate → `blocked` + `gate.opened`. `failed` follows the ladder.

**Retry ladder** (ADR-0001 §6; `retry` config). Counting is over the consecutive failed runs of the same stage ending with this one; a run that opened a gate ends the streak, so a resolved failure gate resets it (amendment 3c). Every retry is `stage_run.created` in this transaction, attempt + 1, `inputs.previous_failure` = the class.
| class | effect |
|---|---|
| `limit` | retry, `retry_after` = `resets_at`, `resumed_from` = this run |
| `transient` | n-th consecutive transient: retry with `retry_after` = ts + `transient_backoff_s[n-1]`; beyond the list → `failure` gate |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | execute: the first `resume_attempts` resume (`resumed_from` = this run), the next is fresh (`resumed_from` null), the one after → gate. deliver: one new attempt, then gate. No `retry_after` |
| `auth`, `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` | `failure` gate at once |
Breaker: the same `(stage, class, signature)` as the previous failure in the streak → gate at once, except `limit` and `auth`.

**Gates** (gate.v1 `x-faro-gate-kinds`, Q3). `failure`: options exactly `cancel→cancel`, `retry→resume`, `extend_budget→resume`, default `cancel`, deadline = ts + `gates.deadline_s.failure`, actors `dima`, `randy`; context `retry_ladder` (with class and signature) or `deliver` (with the rejection), plus `stage_run_id`. `decision` (an agent result `blocked`): the agent's options in order, each `resume`, plus `cancel→cancel`; default = the agent's; deadline only with `decision_auto_default` and a `cancel` default; question = the agent's text; context `agent_blocked`. The gate record is appended `open`; the task becomes `blocked` (cause `gate_opened`, `gate_id`).

**Lease settle rule** (G-10, V-5, R-9). The stored view is replaced iff there is none or `(history_gen, rev)` is lexicographically higher than `(LeaseGen, Lease.rev)`, except that a terminal run whose stored view is terminal (`released`, `expired`, `revoked`, `cancelled`, `rejected`, `timed_out`) keeps it. Otherwise ignored. A view that is stored while the run is `starting` or `running` and is neither `queued` nor `granted` → `stopping(lease_lost)` + one `stop_job {cause lease_lost}`. `stage_run.ended` never touches the stored view.

**Step 3 pins of `start_job`.** The `Job` built at admit is completed in step 4 (route, paths, lease request need the resource profiles). Step 3 checks only `job.schema`, `stage_run_id`, `task_id`, `stage`, `kind`, `attempt`, `interruptible`, `fencing_token` and the record's ids.

**Not here.** `stale_attempt` (the engine knows attempts, step 6); job contents (step 4).

## Tests and the spec each pins
| test | file | spec |
|---|---|---|
| `TestEveryPairIsClassified` | table_test.go | brief (table tests from the contract enums); ADR-0002 §3; ADR-0001 §5 |
| `TestTransitionTable` | table_test.go | brief; ADR-0001 §5, §9; ADR-0002 §3; event.v1 payload rules |
| `TestNonTaskInputsFailClosed` | table_test.go | NFR-4; ADR-0001 §2 (static routing) |
| `TestScenarioR1CancelDuringBackoff` | scenarios_test.go | R-1; G-5; FR-106 |
| `TestScenarioR2CancelWaitingDeliver` | scenarios_test.go | R-2; G-5 |
| `TestScenarioL3ResultInGraceAfterLeaseLoss` | scenarios_test.go | L-3; G-1; FR-107 |
| `TestScenarioL3bRecordedCancelWins` | scenarios_test.go | L-3b, b2–b4; V-11; FR-100; Q18 |
| `TestScenarioL6LeaseViewWhileStopping` | scenarios_test.go | L-6; G-10; FR-93 |
| `TestScenarioR9SettleRule` | scenarios_test.go | R-9, 9b, 9c (settle rule); V-5 |
| `TestScenarioG2CancelInStarting` | scenarios_test.go | G-2 steps 1 and 3 at core level; FR-100 |
| `TestRetryLadder` | ladder_test.go | ADR-0001 §6; FR-39; FR-106 |
| `TestGatesFollowGateKinds`, `TestGateAnswers` | gates_test.go | ADR-0002 §4; gate.v1 `x-faro-gate-kinds`; FR-66; Q3 |
| `TestAdmitAndStartRecordWhatTheyCarry` | gates_test.go | G-8; FR-25; ADR-0001 §5 |
| `TestRandomSequences` | property_test.go | brief (oracle after every transition, fixed seeds) |
| `TestDeterminism` | property_test.go | FR-27; ADR-0001 §2; brief (byte-equal, shuffled maps) |
| `TestGraph`, `TestInterruptibleFollowsTheSchema` | graph_test.go | ADR-0003 §9; work-type.v1 `x-faro-*` |
| `TestLoader`, `TestLoaderRejects`, `TestLoaderRef` | graph_test.go | FR-11; FR-12; ADR-0003 §9 |
| `TestPackagesArePure` | source_test.go | NFR-6; brief (no IO in the loader) |
| `TestFailureStreakResetsAcrossAResolvedGate` | amend_test.go | amendment 3c; ADR-0001 §6 |
| `TestExtendBudgetReachesTheResumedRun`, `TestExtendBudgetIsBoundedInTheContract` | amend_test.go | amendment 3c; gate.v1 `answer.extend_budget_s` (60..86400); ADR-0002 §4 |

The oracle (`oracle_test.go`) runs after **every** transition of every test: rejection changes nothing; terminal task and terminal run are absorbing (except the lease view); one `task.state_changed` per state change; `running` ⇔ exactly one non-terminal run, the last; at most one open gate, `blocked` ⇔ one; new runs and gates match their derived events; allowed run-state edges; `stopped` ⇒ `stop_cause = cancel`; `stop_job` ⇔ a run entered `stopping` from `starting`/`running`; `start_job` ⇔ `waiting` → `starting`; the recorded cancel wins at `ended`; `(LeaseGen, rev)` never decreases; attempts per stage are 1..n; `pending_intent` only on a non-interruptible current run; ids fresh and distinct; payloads and records schema-valid; `Apply` is deterministic and leaves `s` alone.

## Amendments
- **3c (after implementation 5b1b3ba).**
  - Pinned two behaviours the implementation chose and the orchestrator accepted: a failure streak resets across a resolved failure gate, and gate.v1 `answer.extend_budget_s` (optional, 60..86400) reaches the resumed `stage_run.created` `inputs.extend_budget_s` (`amend_test.go`).
  - `isLowerHex` and the import check in `TestPackagesArePure` were rewritten so staticcheck QF1001 no longer fires, which lets the global `-QF1001` in `.golangci.yml` go.
  - Step 1's `TestExhaustiveIgnoresDefault` now writes its fixture into its own package `core/zzexhaustivefixture`, instead of taking a package name from a random core file.
