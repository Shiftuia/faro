# Acceptance tests: Ф3 step 3 (`0003-core-task`)

These tests define "done" for row 3 of `docs/ARCHITECTURE.md §8` (origin: `docs/archive/phase-3-slice.md`): `core/task` (task and run lifecycle), `core/graph` and the work-type loader. They were written from `docs/SPEC.md`, `docs/ARCHITECTURE.md` (origins: `docs/archive/PROJECT_SPEC.md`, `docs/archive/acceptance-scenarios.md`, ADRs) and the contracts before any implementation existed (brief `docs/archive/plan/f3-03a-acceptance.md`). **The implementing run must not edit `acceptance/`.** If a test looks wrong, raise it with evidence instead.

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
- **Kinds.** `core/task` applies `task.submitted`, `task.cancelled`, `task.claimed`, `gate.answered`, `stage_run.admitted`, `stage_run.started`, `stage_run.ended`, `stage_run.lease_observed`. Any other kind (the core/ops and engine inputs, a derived kind, an unknown string), a payload whose Go type is not the kind's, a nil `task_id`, a `task_id` other than `s.Task`'s, or an unknown value of any enum anywhere in `s` (rule 4) returns a non-nil **error** and exactly `task.Output{}`.
- **Rejection.** A refused input returns `State` deep-equal to `s`, exactly one derived `event.rejected {rejected_kind: the input kind, reason_code, detail}`, no commands, `CloseRun` nil.
- **Ignored.** A lease view that is not newer (below) returns `s` unchanged with no derived event and no command.
- **Pure and deterministic.** `Apply` does not modify `s`, and nothing it returns shares memory with `s` or `in` (rule 4); equal arguments (and a fresh equal `IDSource`) give byte-equal `json.Marshal` output; map iteration order never reaches the output.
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

## Rules (amendment 3e, review 0007)
Five principles. The review's findings are examples of each, not its whole extent; where a row below conflicts with a rule, the rule wins.

1. **Everything core emits satisfies its contract** (R3-4, R3-5, R3-9, R3-10, R3-14).
   - Runs, gates, derived payloads, `stop_job`, and the parts of `start_job` step 3 builds (identity, `timeouts` = config limits, each ≥ 1) are valid against their schemas after every transition.
   - Core checks a report before it accepts it. A `succeeded` report whose `result.schema` is not the stage's `output_contract`, whose `routing_key` the stage cannot produce, whose body `status` (a typed field) differs from the `routing_key`, or whose decision question cannot become a valid gate.v1 record takes the **invalid_output path**:
     - the run ends `failed(invalid_output)` with no stored result, and `CloseRun` is set;
     - the ladder then opens a `failure` gate at once, unless a recorded cancel wins.
     - The gate bounds are: label 1..200, option id 1..64, question 1..4000, default among the options, ids unique. Lengths count characters, not bytes.
     - An agent option id must also pass the common.v1 key rule (3g, R4-2): no ASCII whitespace and no control characters (0x00–0x1F, 0x7F), checked byte by byte.
     - An agent option id must not equal a fixed option id of its kind, such as `cancel` (3g, R4-3).
     - The worker sends one terminal report, so a rejection would strand the run.
   - A `limit` failure counts as `protocol_error` unless `resets_at > ts` (3g, R4-4; a missing, equal or past reset). It is stored so, a `failure` gate opens, and there is no retry.
   - Gate options are the contract's: the failure gate lists exactly `x-faro-gate-kinds.failure.options` in contract order, with their labels and effects. The decision gate's fixed options follow the agent's options, also with contract labels. Nothing is invented (3g, R4-6).
   - Every computed timestamp (gate deadline, `retry_after`) uses checked arithmetic. A result outside the contract's range (`0001-01-01T00:00:00Z`..`9999-12-31T23:59:59Z`), or an overflow, is an **error** with `task.Output{}` (NFR-4). It is never wrapped, clamped or stored.
   - A gate answer pairs option and value as `x-faro-gate-kinds` says: `extend_budget` needs `extend_budget_s`, and any other option must not carry it. Otherwise `schema_invalid`, and the gate stays open.
2. **A run's identity is fixed once observed** (R3-1, R3-2, R3-6).
   - A `deliver` (vault) is admitted only with `repo_lease`, fenced by the admitting seq. Otherwise `invalid_transition`.
   - Once a run has a stored lease view or a recorded ref, `stage_run.started` must name that lease. A different `lease_id` or `null` is `invalid_transition`.
   - A ladder retry of `limit` or `transient`, and any run with `resumed_from`, is admitted only with its predecessor's `(cli, model, effort, account_id)` (ADR-0001 §6, FR-34). Another route, or none, is `invalid_transition`; `route.source` may differ. A `resumed_from` that names no run of the task is an **error** with `task.Output{}` at admission, whatever the route (3g, R4-5).
3. **Intents and own actions settle** (R3-3, R3-7).
   - The `stage_run.ended` that applies `pending_intent = cancel` clears it, so no terminal task keeps one.
   - **Lease loss** (replaces "neither queued nor granted"; ADR-0001 §9, event.v1): a view stored while the run is `starting` or `running` stops it (`stopping(lease_lost)` + one `stop_job`) iff its state is `unknown`, or it is neither `queued` nor `granted` and its `end_reason` is not `client_release`, which is faro's own release. Faro's own release settles the projection and nothing else.
4. **Inputs are fully validated and outputs never alias them** (R3-8, R3-12).
   - Every enum value anywhere in `s` is checked before anything else: nested ones such as `failure_class`, gate option effects, actors and context, tier, priority, repo kind, route, routing key, result schema, lease state and end reason, and outcome. An unknown value is an error with exactly `task.Output{}`.
   - After `Apply` returns, changing any value reachable from its output (nullable usage counters included) changes neither `s` nor `in`. Rejections included.
5. **Spec is data, and the oracle derives its expectations** (R3-11, R3-13, R3-15, R3-16).
   - Gate option effects, defaults and actors come from `x-faro-gate-kinds` through a **generated** Go table (ADR-0002 §4). A hand-written core file holds no string literal equal to a gate option id or effect.
   - **`x-faro-gate-kinds` shape** (amendment 3g, R4-1). Nothing is read from `note` text, and no member or value is a `<…>` sentinel. The generator fails on any unknown member and on any ill-typed value.

     | member | kind level | meaning |
     |---|---|---|
     | `actors` | required, array | allowed actors |
     | `agent_default` | required, boolean | true: the gate's default is the agent's `default_option` |
     | `default` | present iff `agent_default` is false | a fixed option id |
     | `agent_options` | present iff `agent_default` is true | `{effect, note?}`: the effect of every agent option |
     | `deadline` | prose | not read |
     | `options` | required, object | the fixed options, **in contract order** (document member order). Each is `{effect, label, requires?, note?}`, where `label` is 1..200 characters and `requires` lists the `gate.answered` members that option needs (`["extend_budget_s"]` for `failure.extend_budget`) |

     The failure options appear in the order of `$defs/options_failure`.
   - The loader (and `graph.New`) accepts a gate edge only from an outcome that carries its kind's context: `decision` ⇐ (`result.research.v1`, `blocked`), the agent's question; `failure` ⇐ (`delivery.v1`, `rejected`), the rejection. Ladder failure gates need no edge.
   - `Ref.SHA256` is SHA-256 over RFC 8785 JCS. Known answers are in `TestRule5ContentHashIsJCS`; `1000000`, `1000000.0` and `1e6` hash alike.
   - Loader diagnostics name the first error in `(instance path, keyword)` order, the same on every load.
   - The oracle computes the settle result (view, generation, lease-loss stop) from the before-state and the input, and compares it whole.

## Rules (amendment 3i, reviews 0010 and 0011)

6. **Persistable output (AC-6).** Validate a successful body against its declared result schema and semantic rules before following the edge. Bad incoming bodies take `invalid_output` with `CloseRun`. A malformed stored body makes `Apply` return an error and zero output. Decision questions containing U+0000 take `invalid_output`. Invocation numbers are unique per run, and transcript end offsets are at least their start offsets. Malformed terminal metadata settles as `failed(protocol_error)` with `CloseRun` and a failure gate unless a recorded cancel wins. Valid terminal metadata is recorded field for field. Keep the exact delivery `path@sha` in both outcomes through the contract's character limit. For an oversized join or a null path or commit, retain delivery success with a null outcome reference.
7. **Guards check identity (AC-7).** A vault admit requires the `second-brain` repo lease and a null route. An execute admit needs a route. A pinned retry with a missing predecessor or null predecessor route fails closed. A run's hostres lease and session are fixed by its first ref or observation. An observation with a conflicting identity is stale. A recorded null ref resolves the lookup and closes the window for a first observation.
8. **Generated gate policy (AC-8).** Validate the agent's default against the agent's own options. For a decision with `agent_default: true`, the table supplies their effect and the fixed options. With `agent_default: false`, the table supplies the entire option list and its fixed default. A fixed stopping default can time out when enabled by the declaration. Reject duplicate JSON members during schema ingestion.
9. **Exact order, time and copying (AC-9).** A gate resume sets the task's enqueue sequence and queue transition time from the answer's envelope and preserves the original seq and creation time. The core exposes that transition time through `updated_at`. The UTC timestamp boundary accepts up to nine fractional digits and rejects longer fractions on both the wire and the typed core boundary. Within that range, comparison and whole-second addition preserve nanosecond precision. Supported typed JSON arrays such as `[]string` and `[]map[string]any` are preserved by value without sharing memory with inputs.
10. **Shared declaration keys (AC-10).** Every stage id, entry and edge endpoint obeys the `common.v1` key rule. Invalid keys fail even when every reference in the graph is consistent. Null remains valid for a non-stage edge target.

## Semantics the tests pin
Sources: ADR-0001 §5, §6, §9, §13; ADR-0002 §3, §4; event.v1 payload descriptions; work-type.v1 and gate.v1 `x-faro-*` tables.

**Rejection precedence** (first match): task-targeted kinds: no task → `unknown_entity` (`task.submitted` on an existing task → `invalid_transition`); task `done`/`cancelled` → `invalid_transition`. Run-targeted kinds (`stage_run.*`, `stage_run_id` names the run): no task or no such run of the task → `unknown_entity`; then, except `lease_observed`, a terminal task → `invalid_transition`.

| input | accepted when | effect |
|---|---|---|
| `task.submitted` | no task | task `queued` from the payload: id = envelope `task_id`, `seq` = `EnqueueSeq` = input seq, `created_at` = ts, `source` = actor |
| `task.claimed` | task `queued` and `stage` = `current_stage` (the entry when unset); else `invalid_transition` | `running`; `stage_run.created` in `waiting`. After a gate resume its `inputs.gate_answer` = the answer's option and reason, and `inputs.extend_budget_s` = the answer's `extend_budget_s` (amendment 3c) |
| `task.cancelled` | see ADR-0002 §3; a task already cancelling (`stop_cause = cancel` or `pending_intent = cancel`) → `invalid_transition` | `queued` → `cancelled`. Current run `waiting` → run `stopped(cancel)`, task `cancelled`, no command. `starting`, or interruptible `running` → `stopping(cancel)` + one `stop_job {cause cancel, grace_s = limits.stop_grace_s}`. Interruptible `stopping(lease_lost)` → `stop_cause = cancel`, no second `stop_job`. Non-interruptible `running`/`stopping` → `pending_intent = cancel`. `blocked` → `cancelled` + `gate.closed(cancelled)` |
| `gate.answered` | gate of the task (`unknown_entity`), open (`gate_closed`), option offered (`unknown_option`), `extend_budget_s` paired with its option (`schema_invalid`, rule 1), actor in `allowed_actors`, or `system` with option = default at or after the deadline (`not_allowed_actor`) | `gate.closed {resolved, option, by_timeout = actor is system, answer_event_id = input id}`; effect `resume` → `queued`, `current_stage` = the stage of the gate's run; `cancel` → `cancelled` with outcome `gate_id`. Cause `gate_resolved` |
| `stage_run.admitted` | run `waiting`, `ts ≥ retry_after`, a deliver with `repo_lease`, a retry with its predecessor's route (rule 2); else `invalid_transition` | `starting`, `route` stored, `repo_lease_fencing_token` = input seq iff `repo_lease`; one `start_job` |
| `stage_run.started` | run `starting` or `stopping` with `started_at` null, else `stale_run`; the ref names the run's observed lease, else `invalid_transition` (rule 2) | `starting` → `running` (`stopping` stays); `started_at` = ts, `unit`, `run_dir`, `hostres_lease` … stored |
| `stage_run.ended` | run `starting`, `running` or `stopping` (`stale_run`); `stopped` only with `stop_cause = cancel` (`invalid_transition`); a result that does not fit its stage takes the invalid_output path (rule 1) | run terminal with `ended_at` = ts; `result` = body, `result_schema`, `routing_key`; or `failure_class`, `failure_signature`; `CloseRun`. Then the task, recorded cancel first (below) |
| `stage_run.lease_observed` | the run's lease: `lease_id` = `hostres_lease.lease_id`, else the stored `lease.lease_id`; a run with neither must be `starting` or `stopping`; else `stale_run` | settle rule (below) |

**Task at `stage_run.ended`** (ADR-0002 §3, V-11). A recorded cancel (`stop_cause = cancel` or `pending_intent = cancel`) → task `cancelled` (outcome `cancelled`), and **no** `stage_run.created` and no `gate.opened`, whatever the run reports. Otherwise `succeeded` follows the edge `(stage, routing_key)`: to a stage → `stage_run.created` (task stays `running`); to an end → `done` (outcome `delivered`, cause `graph_end`); to a gate → `blocked` + `gate.opened`. `failed` follows the ladder.

**Retry ladder** (ADR-0001 §6; `retry` config). Counting is over the consecutive failed runs of the same stage ending with this one; a run that opened a gate ends the streak, so a resolved failure gate resets it (amendment 3c). Every retry is `stage_run.created` in this transaction, attempt + 1, `inputs.previous_failure` = the class.
| class | effect |
|---|---|
| `limit` | retry, `retry_after` = `resets_at`, `resumed_from` = this run; without `resets_at`: `protocol_error`, gate (rule 1) |
| `transient` | n-th consecutive transient: retry with `retry_after` = ts + `transient_backoff_s[n-1]`; beyond the list → `failure` gate |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | execute: the first `resume_attempts` resume (`resumed_from` = this run), the next is fresh (`resumed_from` null), the one after → gate. deliver: one new attempt, then gate. No `retry_after` |
| `auth`, `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` | `failure` gate at once |
Breaker: the same `(stage, class, signature)` as the previous failure in the streak → gate at once, except `limit` and `auth`.

**Gates** (gate.v1 `x-faro-gate-kinds`, Q3). `failure`: options exactly `cancel→cancel`, `retry→resume`, `extend_budget→resume`, default `cancel`, deadline = ts + `gates.deadline_s.failure`, actors `dima`, `randy`; context `retry_ladder` (with class and signature) or `deliver` (with the rejection), plus `stage_run_id`. `decision` (an agent result `blocked`): the agent's options in order, each `resume`, plus `cancel→cancel`; default = the agent's; deadline only with `decision_auto_default` and a `cancel` default; question = the agent's text; context `agent_blocked`. The gate record is appended `open`; the task becomes `blocked` (cause `gate_opened`, `gate_id`).

**Lease settle rule** (G-10, V-5, R-9). The stored view is replaced iff there is none or `(history_gen, rev)` is lexicographically higher than `(LeaseGen, Lease.rev)`, except that a terminal run whose stored view is terminal (`released`, `expired`, `revoked`, `cancelled`, `rejected`, `timed_out`) keeps it. Otherwise ignored. A view that is stored while the run is `starting` or `running` and is lost by rule 3 (`unknown`, or neither `queued` nor `granted` and not ended by faro's own `client_release`) → `stopping(lease_lost)` + one `stop_job {cause lease_lost}`. `stage_run.ended` never touches the stored view.

**Step 3 pins of `start_job`.** The `Job` built at admit is completed in step 4 (route, paths, lease request need the resource profiles). Step 3 checks only `job.schema`, `stage_run_id`, `task_id`, `stage`, `kind`, `attempt`, `interruptible`, `fencing_token`, `timeouts` (rule 1) and the record's ids.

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
| `TestRule1ResultMatchesStageContractAndRoutingKey`, `TestRule1DecisionGateFitsTheContract` | review0007_test.go | rule 1; R3-4, R3-10; FR-29 |
| `TestRule1LimitWithoutResetIsAProtocolFailure`, `TestRule1TimestampArithmeticFailsClosed`, `TestRule1GateAnswerPairsOptionAndValue` | review0007_test.go | rule 1; R3-5, R3-14, R3-9; NFR-4 |
| `TestRule2DeliverTakesItsRepoLease`, `TestRule2LeaseIdentityIsFixed`, `TestRule2RetryKeepsItsRoute` | review0007_test.go | rule 2; R3-1, R3-2, R3-6; G-8; FR-34 |
| `TestRule3ConsumedIntentIsCleared`, `TestRule3OwnReleaseDoesNotStop` | review0007_test.go | rule 3; R3-7, R3-3; ADR-0001 §9 |
| `TestRule4NestedEnumsFailClosed`, `TestRule4ReturnedValuesDoNotAliasInputs` | review0007_test.go | rule 4; R3-12, R3-8; NFR-4 |
| `TestRule5DecisionGateFromGateKinds`, `TestRule5GateKindTableIsGenerated`, `TestRule5GateEdgeNeedsItsContext` | review0007_test.go | rule 5; R3-11; ADR-0002 §4 |
| `TestRule5ContentHashIsJCS`, `TestRule5LoaderDiagnosticsAreStable`, `TestRule5SettleRuleCases` | review0007_test.go | rule 5; R3-13, R3-16, R3-15; FR-12 |
| `TestR41GateKindsAreStructured`, `TestR41GeneratorReadsStructureNotProse` | review0008_test.go | rule 5 (table shape); R4-1; NFR-1 |
| `TestR42AgentOptionIDsAreKeys`, `TestR43AgentOptionCannotTakeAFixedID` | review0008_test.go | rule 1; R4-2, R4-3; common.v1 key |
| `TestR44LimitNeedsAFutureReset`, `TestR45UnknownResumedFromFailsClosed`, `TestR46FailureOptionsFollowTheContract` | review0008_test.go | rules 1, 2; R4-4, R4-5, R4-6 |

The oracle (`oracle_test.go`) runs after **every** transition of every test: rejection changes nothing; terminal task and terminal run are absorbing (except the lease view); one `task.state_changed` per state change; `running` ⇔ exactly one non-terminal run, the last; at most one open gate, `blocked` ⇔ one; new runs and gates match their derived events; allowed run-state edges; `stopped` ⇒ `stop_cause = cancel`; `stop_job` ⇔ a run entered `stopping` from `starting`/`running`; `start_job` ⇔ `waiting` → `starting`; the recorded cancel wins at `ended`; the stored view and generation equal the settle rule computed from the before-state and the input (and so does the lease-loss stop); attempts per stage are 1..n; `pending_intent` only on a non-interruptible current run, never on a terminal task; `start_job` timeouts from config; ids fresh and distinct; payloads and records schema-valid; `Apply` is deterministic and leaves `s` alone; a third `Apply` on deep copies, whose output is overwritten after it returns, must leave both copies unchanged (no aliasing); an error comes with exactly `task.Output{}`.

## Amendments
- **3c (after implementation 5b1b3ba).**
  - Pinned two behaviours the implementation chose and the orchestrator accepted: a failure streak resets across a resolved failure gate, and gate.v1 `answer.extend_budget_s` (optional, 60..86400) reaches the resumed `stage_run.created` `inputs.extend_budget_s` (`amend_test.go`).
  - `isLowerHex` and the import check in `TestPackagesArePure` were rewritten so staticcheck QF1001 no longer fires, which lets the global `-QF1001` in `.golangci.yml` go.
  - Step 1's `TestExhaustiveIgnoresDefault` now writes its fixture into its own package `core/zzexhaustivefixture`, instead of taking a package name from a random core file.
- **3e (review 0007, brief `docs/archive/plan/f3-03e-acceptance-amend.md`).**
  - The five numbered rules above, with tests in `review0007_test.go`.
  - The oracle now:
    - checks aliasing after `Apply` returns;
    - requires exactly `task.Output{}` on an error;
    - computes the settle result instead of only checking monotonicity;
    - drops the cancelled-task exemption for `pending_intent`;
    - checks `start_job` timeouts.
  - Table changes:
    - `admitted` is now the proposed admit, so a deliver takes its repo lease;
    - the new variant `admitted-unfenced` is refused for a waiting deliver (R3-1);
    - `table_test.go:238` is fixed by this.
  - `amend_test.go`: `extend_budget` always comes with its amount.
  - The generator now produces limits without `resets_at`, changed routes at admit, and stray or missing `extend_budget_s`.

- **3g (verification 0008, brief `docs/archive/plan/f3-03g-amend-and-fix.md`).**
  - The `x-faro-gate-kinds` shape is now pinned (rule 5), and one reader of it, `gateKinds`, replaces every substring and `<…>` heuristic. This covers `extendOptions`, `gateKindsFromSchema`, and the two rule-5 tests.
  - New tests in `review0008_test.go` for R4-1 … R4-6: the table's shape; the generator in a copy of the tree (a reworded note changes nothing, dropping `requires` does, and unknown or ill-typed members fail); agent ids against the key rule; Cyrillic character-count boundaries; reserved fixed ids; `resets_at` at, before and one second after ts; unknown `resumed_from`; failure options in contract order with contract labels.
  - Review 0007's expected failures were all closed by `1dd44e3`.

- **3i (reviews 0010 and 0011).** Rules 6–10 apply the reviews' examples across result, terminal metadata, admission, hostres identity, gate policy, time, copying, and work-type declarations. The [3i report](REPORT.md#amendment-3i-reviews-0010-and-0011) lists the expected baseline failures and the defaults for implementation.

### 3j acceptance criteria (review 0012)

- **AC-1** A malformed metadata component settles the terminal report as `protocol_error` with `CloseRun`. Preserve the valid transcript and unambiguous invocation rows independently, including each row's usage. A recorded cancel governs the task outcome.
- **AC-2** Reject invalid UTF-8 and disallowed control characters across agent result strings, including nested values and delivery references, via `invalid_output` before success. Preserve ordinary Unicode and Markdown line breaks. Validate stored result strings on reload.
- **AC-3** The generator rejects a timed default with a non-cancelling effect or a required answer value. A stopping default that needs no value generates successfully.
- **AC-4** A waiting execute retry with a backoff and missing predecessor fails closed at admission. With the shipped policy, enabling `decision_auto_default` allows the generated fixed `cancel` as the default of a blocked report offering `go`. The system can apply it exactly at the deadline.
- **AC-5** Compare transcript and invocation data independently in the oracle. Apply the real SQLite migration and verify the terminal row from the report with `transcript.path = "transcript.jsonl"` can be committed after dropping the transcript.

### 3k acceptance criteria (review 0013)

- **AC-1** The terminal report decoder accepts signed zero wherever the cost schema accepts zero and decodes it as `0`. The accepted invocation and all of its usage survive a successful run. A truly negative cost still fails schema validation.
- **AC-2** A 471-character delivery path and a 40-character commit produce the full 512-character reference in both outcomes. The delivery schema rejects a 472-character path, and a terminal report containing it settles as `invalid_output` without a delivery outcome. Null components still produce a null reference for otherwise valid deliveries.
- **AC-3** A gap in the loaded attempt sequence makes Apply return an error with empty output. An older failed attempt cannot pin a retry to the wrong account. Detect a historical gap even when the waiting retry's immediate predecessor is present.
- **AC-4** The generated research wire contract communicates that `decision_auto_default` permits the fixed `cancel` default outside the agent's offered options. A result matching the wire contract exercises the stopping timeout through core. With the policy disabled, the same unoffered default is invalid.

### 3l acceptance criteria (review 0014)

- **AC-1** A blocked result offering `continue research` with auto-default enabled and `default_option: "cancel"` is rejected by the agent-facing schema or opens a decision gate with that option and the fixed default.
- **AC-2** Apply the same schema-to-core check to string constraints throughout the research result, including nested source, finding, and open-question fields, gate text and labels, and option IDs. Use one changed field per case and retain valid Unicode, Markdown, and gate-boundary controls.

## Expected to fail until step 3h
Measured at `23ef903` (implementation `1dd44e3`) with `go test ./acceptance/step3/`:

| test | why |
|---|---|
| `TestR41GateKindsAreStructured`, `TestR41GeneratorReadsStructureNotProse`, `TestR43AgentOptionCannotTakeAFixedID`, `TestR46FailureOptionsFollowTheContract`, `TestGatesFollowGateKinds`, `TestRule1GateAnswerPairsOptionAndValue`, `TestRule5DecisionGateFromGateKinds`, `TestRule5GateKindTableIsGenerated` | gate.v1 has no `agent_default`, `agent_options`, `label` or `requires` members yet (R4-1); `gateKinds` stops at the first missing member |
| `TestR42AgentOptionIDsAreKeys` (the whitespace and control subtests only; the Cyrillic boundaries pass) | R4-2 |
| `TestR44LimitNeedsAFutureReset` | R4-4 |
| `TestR45UnknownResumedFromFailsClosed` | R4-5 |

Every other test passes on `1dd44e3`.

## K-6 (spec `0006l-k6-limit-signature`, `k6_test.go`)
A limit failure reclassified as `protocol_error` drops the worker's signature (null on the run, absent from the gate context).

| test | AC | pins |
|---|---|---|
| `TestK6ReclassifiedLimitDropsSignature`, `TestRule1LimitWithoutResetIsAProtocolFailure`, `TestR44LimitNeedsAFutureReset` (past/equal resets) | AC-1 | stored `failed/protocol_error`, `failure_signature` null; gate has `failure_class: protocol_error` and no signature |
| `TestK6FutureResetKeepsSignature`, `TestR44LimitNeedsAFutureReset` (future reset) | AC-2 | `limit` with `resets_at > ts` retries and keeps the signature |
| `TestK6OtherClassesKeepSignature`, `TestK6ReclassifiedLimitDoesNotMutateReport` | AC-3 | direct `protocol_error`, `auth`, `invalid_output`, `transient` keep the signature on the run and gate; reported payload unchanged |
| `TestK6SchemaDescribesNullSignature` | AC-4 | `stage-run.v1` `failure_signature.description` mentions reclassification |
