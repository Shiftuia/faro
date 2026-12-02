# task-lifecycle

## Purpose
The pure state machines of a task and its stage runs: transitions, cancellation, the retry ladder, the breaker, escalation.

## Requirements

### Requirement: Task and run states
A task SHALL be `queued`, `running`, `blocked`, `done`, `cancelled` or `escalated`, a stage run `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed` or `stopped`; a `running` task SHALL have exactly one non-terminal run, the last; waits SHALL be computed, never states, with no triage state or automatic reclaim.

#### Scenario: Property oracle (step3: TestRandomSequences, TestDeterminism)
- **WHEN** seeded random input sequences run through `task.Apply`
- **THEN** after every transition a rejection changes nothing; terminal tasks and runs absorb all but a capacity observation; `blocked` iff one open gate; `stop_job` iff a run entered `stopping` from `starting` or `running`; an error comes with exactly `task.Output{}`

### Requirement: Transition table
Each input SHALL apply only from its table state and guard: a claim creates a `waiting` run at `current_stage`; a successful end follows its `(stage, routing_key)` edge to a run, `done(delivered)`, an escalation or a gate; a terminal task SHALL refuse every input with `event.rejected(invalid_transition)`.

#### Scenario: Rows and refusals (step3: TestTransitionTable, TestEveryPairIsClassified)
- **WHEN** each row's input meets its guard; an input breaks it; a foreign kind, payload type or `task_id` arrives
- **THEN** the row's state, events and commands; the state unchanged plus one `event.rejected`, `unknown_entity` before `invalid_transition`; an error, no output aliasing an input
- **AND** a second `started`, the `ended` of an inactive run, or an observation naming another reference is `stale_run`

### Requirement: Cancel by run state (FR-106)
`task.cancelled` SHALL end a queued task or a `waiting` run of any kind at once (`stopped(cancel)`, no command), put a `starting` or interruptible `running` run in `stopping(cancel)` with one `stop_job`, give a `deliver` run `pending_intent = cancel` for its end, and close a `blocked` task's gate `cancelled`.

#### Scenario: R-1 cancel during backoff (step3: TestScenarioR1CancelDuringBackoff; step12: TestR1CancelDuringLimitBackoff)
- **WHEN** a `limit` failure left attempt 2 waiting until `resets_at` and the task is cancelled
- **THEN** `stopped(cancel)` at once, no command, task `cancelled`, nothing admitted at `retry_after`

#### Scenario: R-2 cancel of a waiting deliver (step3: TestScenarioR2CancelWaitingDeliver; step6: TestWaitingDeliveryCancel)
- **WHEN** a waiting `deliver` run is cancelled, then a stale admit arrives
- **THEN** `stopped(cancel)`, no command, task `cancelled`; the admit is refused, so nothing is pushed
- **AND** a second cancel is `invalid_transition`; a run in `stopping(capacity_lost)` takes `stop_cause = cancel` with no second `stop_job`

### Requirement: A recorded cancel wins (INV-12)
When a run with `stop_cause = cancel` or `pending_intent = cancel` ends, its result or failure SHALL be stored and the task SHALL become `cancelled` with no successor, retry or gate.

#### Scenario: L-3b cancel against a grace result (step3: TestScenarioL3bRecordedCancelWins; step8: TestCancelWinsAgainstGraceOutcome)
- **WHEN** a valid result arrives in grace after the cancel; b2 a failure; b3 a deliver ends with `pending_intent = cancel`; b4 cancel during `stopping(capacity_lost)`
- **THEN** the outcome is on the run, the task `cancelled`, no deliver, retry or gate

### Requirement: Contiguous attempts and route pins (INV-13)
A stage's attempts SHALL be contiguous `1..N`, a ladder retry SHALL be created as attempt + 1 in the failure's transaction, and a `limit` or `transient` retry or any run with `resumed_from` SHALL be admitted only on its predecessor's route `(cli, model, effort, account_id)`, failing closed when that predecessor or route is missing.

#### Scenario: X-9 and X-11 attempts and pins (step3: TestAttemptSequenceGapFailsClosed, TestRule2RetryKeepsItsRoute)
- **WHEN** a loaded aggregate has an attempt gap or duplicate; a pinned retry is admitted on another route; its predecessor row is missing or route-less
- **THEN** `Apply` fails closed; `invalid_transition`; an aggregate error
- **AND** fresh session-loss retries and runs after a gate resume are not pinned
- **AND** X-12 residual: a stale `resumed_from` to an older attempt of an intact sequence is followed

### Requirement: Retry ladder
A failure SHALL follow its class: `limit` resumes on its route at `resets_at`; the n-th `transient` retry waits `retry.transient_backoff_s[n-1]`, beyond the list a gate; `stalled`, `lost`, `spawn_error`, `git_fetch_timeout` and `capacity_lost` resume the session `retry.resume_attempts` times, then run one fresh session (a deliver: one new attempt); exhausted, a `failure` gate; every other class SHALL gate at once.

#### Scenario: Ladder by class (step3: TestRetryLadder, TestRule1LimitWithoutResetIsAProtocolFailure)
- **WHEN** each class fails repeatedly; a `limit` lacks `resets_at > ts`; a computed time leaves years 0001..9999
- **THEN** `limit` and session resumes carry `resumed_from` = the failed run, `transient` and fresh-session retries none, then a gate; `protocol_error` with a null signature, gating at once; an error, never clamped

### Requirement: Same-failure breaker (FR-39)
The same `(stage, failure_class, signature)` twice in a row SHALL open a `failure` gate at once, except `limit` and `auth`; a streak SHALL count consecutive failed runs of one stage, and a run that opened a gate SHALL end it.

#### Scenario: Breaker and streak (step3: TestFailureStreakResetsAcrossAResolvedGate, TestK6OtherClassesKeepSignature)
- **WHEN** two runs fail in a row with one signature; a resolved failure gate is followed by the same failure
- **THEN** a `failure` gate; the ladder starts over
- **AND** a capacity loss or vanished payload signs its own run; a repeated launcher exit signs its code

### Requirement: Unfit reports end invalid_output
A `succeeded` report whose result schema, routing key, body `status` or decision question does not fit its stage SHALL end the run `failed(invalid_output)` with a `failure` gate unless a recorded cancel wins, and SHALL never be rejected, as the worker sends one terminal report.

#### Scenario: X-3 and X-7 unfit results (step3: TestRule1ResultMatchesStageContractAndRoutingKey, TestAgentResultStringsAreValidated)
- **WHEN** a result breaks its schema, key or question bounds; agent text holds invalid UTF-8, NUL, C0, DEL or C1
- **THEN** `invalid_output`, independent usage kept; a malformed stored body fails closed on reload

#### Scenario: X-5 terminal metadata (step3: TestTerminalMetadataIsPersistable; kfix: TestOverLongCostIsProtocolError)
- **WHEN** invocations share an `n`, offsets are reversed, a transcript path is relative or a cost passes 32 characters
- **THEN** each bad component is dropped, valid ones kept, the run `failed(protocol_error)` unless a cancel wins
- **AND** X-14 residual: the step 3 oracle lets either conflicting duplicate-`n` row survive

### Requirement: Escalation (FR-110)
An `escalate {work_type, reason}` edge SHALL make the parent `escalated` and submit one child in the same transaction (key `escalation:<parent>`) with the target's current declaration, `parent_task_id` and `spec.escalation {reason, last_result}`; a task SHALL never change work type, and a rerun SHALL be a new intake naming `rerun_of_task_id`.

#### Scenario: Child and links (step6: TestEscalationCommit; step8: TestEscalatedChildPromptCarriesTypedInput)
- **WHEN** a run escalates; a fault hits either write; the report replays; a rerun names an escalated task
- **THEN** one child whose prompt carries the escalation; both roll back; still one child; the rerun names the child as `parent_task_id`, a caller's own `escalation` being `schema_invalid`
- **AND** X-26 residual: a target gone or incompatible at report time fails the whole report until fixed or cancelled
- **AND** X-31 residual: an escalated spec near 1 MiB makes a `start_job` over the decode cap
