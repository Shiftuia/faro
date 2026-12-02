---
name: work-types-and-tasks
description: Use when changing work-type declarations or the loader, stage graphs, the research work type, the task and stage-run lifecycle in core/task, gates and their options, the retry ladder and route pins, the queue evaluator and waits, switches, alerts and maintenance in core/ops, or notify.
---
# Work types and the task model

The rules are in `docs/SPEC.md` ("Task lifecycle", "Gates and notifications", "Work types, roles and research", "Scheduling, capacity, routing and retries", INV-12 to INV-15). The pinned semantics of `core/task` (rejection precedence, transition rows, the oracle) are in the acceptance-tests skill, `.agents/skills/acceptance-tests/references/step3.md`.

## Pieces
- `config/work-types/research.json`: the only Ф3 declaration. Its execute stage uses the read-only `research` role and has no Internet access. FR-13 is the target (a work type is a declaration, result schema, role and tests); today a new result schema still needs generator and core wiring, and DDL enums name it, until the data-only work types item in `docs/status.md` lands. A new stage kind needs an enum value and a `StageAdapter`.
- `worktype.Load(files)` (`worktype/load.go`): strict byte decoding through `contract/decode`, `graph.New` per declaration, the two cross-file rules (alias names unique; file name = name), and `Ref.SHA256` over RFC 8785 canonical JSON (`worktype/canonical.go`). It does no IO.
- `core/graph`: per-declaration loader rules and graph evaluation (`Entry`, `Stage`, `Next`, `DecisionAutoDefault`, `Interruptible`). A gate edge is accepted only from an outcome that carries its kind's context: `decision` from (`result.research.v1`, `blocked`), `failure` from (`delivery.v1`, `rejected`).
- `core/task.Apply(state, input, env, ids)`: the task aggregate (task, runs, gates) for `task.submitted`, `task.cancelled`, `task.claimed`, `gate.answered`, `stage_run.admitted`, `stage_run.started`, `stage_run.ended`, `stage_run.capacity_observed`. Any other kind, a payload of the wrong Go type, a foreign `task_id` or an unknown enum anywhere in the state is an error with exactly `task.Output{}`.
- `Apply` in `core/ops`: switches, alerts and maintenance completions. `Evaluate` in `core/queue`: the one decision and the wait map. `notify.For`: notification commands.

## Signatures
```go
func task.Apply(s State, in Input, env Env, ids IDSource) (Output, error) // core/task
func ops.Apply(s State, in task.Input, matched *contract.CommandPayloadRunMaintenance, cfg contract.Config, ids task.IDSource) (Output, error) // core/ops
func queue.Evaluate(s Snapshot) (*Decision, WaitMap, error) // core/queue
func notify.For(in contract.EventRecord, derived []contract.EventRecord, target string, nextID func() contract.UUID) []contract.CommandRecord
```

## Rules that are easy to break
- A refused input returns the state unchanged plus exactly one `event.rejected`; outputs never alias inputs.
- A report that does not fit its stage (`result.schema` other than the stage's `output_contract`, a `routing_key` the stage cannot produce, a body `status` other than the key, a decision question that cannot become a valid gate) takes the `invalid_output` path: the run fails, `CloseRun` is set, a failure gate opens unless a recorded cancel wins. Never reject it: the worker sends one terminal report, and a rejection would strand the run.
- Terminal metadata (invocations and transcript pointer) is checked per component (`sanitizeTerminalMetadata` in `core/task/validate.go`, applied in `core/task/ended.go`). Discard invalid rows and all valid rows sharing an `n` with another valid row. Preserve independently valid rows and transcript. An invalid or ambiguous component settles the run as `failed(protocol_error)`, subject to recorded cancel.
- An end sets the run's `session_id` from its last invocation that has one. A `start_job` of a resumed run carries that handle with `previous_total_cost_usd` (`committedTotal`: the greatest total recorded for the session in the task; a lower report never becomes the baseline); without a handle it starts a new session. Every agent job carries the declaration's `decision_auto_default`, which the payload validates under.
- Gate options, labels, effects and defaults come only from the generated table (`contract/gate_kinds_gen.go`); no hand-written core file may hold an option id or effect literal. Failure gates list the contract's options in contract order.
- Allowed gate actors come from config `gates.allowed_actors.{decision,failure}` and are stored on the gate at opening; no actor name is written in code, schema or DDL.
- Computed timestamps (deadlines, `retry_after`) use checked arithmetic within `0001-01-01T00:00:00Z`..`9999-12-31T23:59:59Z`; out of range is an error, never clamped.
- Agent text goes through `validAgentText` (valid UTF-8, no NUL, disallowed C0, DEL or C1); option ids follow the `common.v1` key rule and may not equal a fixed option id.
- Waits are computed, never stored; aging never lifts into `p1`; deliver consumes no agent slot.

## Tests
`acceptance/step3/` (table, scenarios, ladder, gates, 60-seed property oracle, determinism), `acceptance/step4/` (queue, ops, notify, derived ids), `acceptance/h2/` and `acceptance/kfix/` (carry-overs), unit tests in `core/*`. `go test -short ./acceptance/step3/` runs 12 seeds; `-run 'TestRandomSequences/seed=17'` replays one.
