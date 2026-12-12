# crash-recovery

## Purpose
How each side effect survives `kill -9` and races: intent and probe, outbox claims, reports judged by the writer, collection, restart.

## Requirements

### Requirement: Intent, probe, one event (INV-16, NFR-11)
Every side effect SHALL follow intent, probe, one event (durable intent first, an ambiguous outcome probed, one event recording it), so `kill -9` never duplicates a state-mutating effect and a restart retries what it cannot collect; a notification's claim is its intent and its `command.finished` follows the send, so a crash never loses one.

#### Scenario: Recovery table (daemon: TestServeSIGTERMAndRestart; step8: TestRestartAfterCancelCommit, TestRestartAfterLossSIGTERM)
- **WHEN** Faro is killed around a capacity request, unit start, cancel in `starting`, capacity loss or vault push
- **THEN** its intent (`broker_pending`, `start_job` with `job.json` and `exec.json`, `stop_job`, `stopping(capacity_lost)`, `intent.json`) is probed and one event follows

#### Scenario: Notification across a kill (daemon: TestServeDeliversNotificationAcrossKill)
- **WHEN** `faro serve` dies after claiming a gate's notification, before or during its send
- **THEN** the restart sends it and records one `command.finished`
- **AND** X-54 residual: a death after the send and before its record sends that message once more

### Requirement: Outbox claims (INV-17)
Startup SHALL requeue `dispatched` commands to `pending` keeping `attempts`; dispatch SHALL claim `pending` rows only, re-checking `not_before`, the seen attempt and, for `start_job`, a `starting` or `running` run with no `stop_job`; a `stop_job` SHALL never wait behind its run's `start_job`.

#### Scenario: G-2c and G-2f (step6: TestStartupRequeueAndPendingDispatch, TestCancelAfterDispatchSelection)
- **WHEN** a cancel commits between dispatch selection and claim; a crash follows the cancel's commit; the clock rolls back
- **THEN** the claim affects 0 rows, attempts unchanged, no IO, the `stop_job` dispatches once; the restart runs only the `stop_job`; nothing is claimed early
- **AND** X-33 residual: a handler failing outside its retry loops leaves its command `dispatched` until a restart
- **AND** X-37 residual: an unreadable stored command stops the dispatch pass at that row

### Requirement: A run's end closes its commands (FR-107)
A run's `stage_run.ended` SHALL close every open command of that run in the same transaction: the reporting command `done`, the others `cancelled`.

#### Scenario: L-3 grace result (step3: TestScenarioL3ResultInGraceAfterLeaseLoss; step8: TestGraceResultCompletesClaimedCapacityStop)
- **WHEN** the claimed capacity-loss stop reports `ended(succeeded)` with a result written in grace
- **THEN** the result stays, `deliver` attempt 1 is created; the stop is `done`, the `start_job` `cancelled`

### Requirement: Superseded reports are rejected (INV-18)
A report from a superseded attempt SHALL be `event.rejected(stale_attempt)` and change no state row; a report that does not match its command or names an unclaimed attempt SHALL write nothing.

#### Scenario: G-1f late attempt (step6: TestSupersededStartReport, TestMismatchedCommandReport)
- **WHEN** a superseded attempt reports late; the current one reports the same; a report names another command
- **THEN** `event.rejected(stale_attempt)`, run unchanged; applied; an error writing nothing

### Requirement: The writer judges run reports
The writer SHALL decide each run report on facts read in its own transaction and write nothing for one they no longer allow (a `start_job` report of a `stopping` run, a stop's end before `unit_quiesced` or while capacity is held); only an applied report SHALL prove its transition, and an end with its owed start SHALL commit both or neither.

#### Scenario: Refused reports (step8: TestRejectedCompletionDoesNotCommitStarted, TestFastExitCommitsStartedWithCompletion)
- **WHEN** an end is refused with its owed start; a unit exits before `started` commits; an unfit result meets a stop
- **THEN** neither commits; both commit together; the stop's outcome decides
- **AND** a stop's `started` naming no reference while the request is unanswered is accepted today (Known defects)

### Requirement: Idempotent by ids (NFR-5)
Transitions SHALL be idempotent by event id, command id and attempt, `(generation, version)`, SHA or boot id, never by time window or id order.

#### Scenario: Replays (step8: TestSettledCapacitySurvivesEndAndReplay, TestTerminalRunDropsSubmittedFence)
- **WHEN** an observation, report or command result is replayed
- **THEN** nothing changes a second time

### Requirement: Spawn fence
A per-run mutex SHALL guard only the unit's check-and-submit, a dispatched `stop_job` SHALL cancel its run's running `start_job`, and after an ambiguous `StartTransientUnit` start and stop SHALL reconcile job and unit (`ListJobs`, `CancelJob`, `StopUnit`, `GetUnit`) without assuming absence, unanswered probes raising `liveness_query_failed`.

#### Scenario: G-2g D-Bus timeout (step8: TestStartTimeoutReconcilesJobAndUnit, TestCancelTimedOutStartWaitsForLateJob)
- **WHEN** `StartTransientUnit` times out while Faro stays up; a cancel follows
- **THEN** the start follows, collects, or ends `spawn_error` once absence is confirmed; release and `ended(stopped)` wait for no job in flight and an inactive unit

#### Scenario: X-34 submitted before the cancel (step8: TestSubmittedJobActivatesBeforeStopDispatch)
- **WHEN** a unit submitted before a cancel enters its payload before the stop dispatches
- **THEN** the run stays `stopping` and charged until the stop drains the unit
- **AND** a stop or collection first writes `closed.json`; `Exec` creates `exec.json`, then removes it if closed

### Requirement: Cancel in starting (FR-100)
Cancelling a `starting` run SHALL end its reservation and emit `stopped(cancel)` even with no unit; afterwards nothing SHALL claim `start_job` or submit a unit, and prepared metadata (unit, run dir, temp dir, `broker_ref`) SHALL precede `unit_quiesced`.

#### Scenario: G-2, G-2b and G-2e (step3: TestScenarioG2CancelInStarting; step8: TestCancelPreparedGrantBeforeUnitSubmission, TestCancelBeforeStartedAfterExpiry)
- **WHEN** cancel while the request waits; a prepared grant precedes unit submission; Faro was down past the broker's expiry
- **THEN** `stop_job`, `started(recovered)` with the resolved reference (null if it never landed), `unit_quiesced`, release, `ended(stopped)`; release after quiescence; old credentials read the ended lease, dropped only after the settled observation

#### Scenario: G-2d held and confirmed (step8: TestCancelConfirmedUnit)
- **WHEN** cancel reaches a held, confirmed unit
- **THEN** the unit stops, release follows quiescence, `ended(stopped)` (or `succeeded` with a grace result)

### Requirement: Collection precedence
A quiet unit SHALL be collected first match: a `result.json` fitting its stage; a capacity-loss stop; the payload's typed failure; a cancel stop; the runtime backstop (`budget_exhausted`); with `exec.json` and no complete `exit.json`, `lost`, else `protocol_error`; without it the launcher's meaning, then `lost` for a recorded start with no unit, else `spawn_error`.

#### Scenario: Stop precedence (step8: TestCollectedResultMustFitStageBeforeStopPrecedence)
- **WHEN** an invalid on-disk result meets a recorded stop
- **THEN** the stop's outcome decides
- **AND** X-35: an unusable run dir is retried with backoff after the unit stops, holding capacity until usable

### Requirement: Crash-only daemon start
A later `start_job` attempt SHALL follow a unit it finds active to its own end, never stopping it, closing its run dir or listing jobs, recording a due `started(recovered)`; a unit not active SHALL have its run dir closed and its unit stopped, a result found first collected; either SHALL end by collection precedence, `failed(lost)` with `daemon_restart` only when the payload never entered.

#### Scenario: G-1a, G-1b, G-1c, G-1d and G-1g (step8: TestRestartCollectsResultOnStartup, TestRestartStopsAndRetriesOnStartup, TestRestartStopsLiveUnitWhileResultIsUnreadable)
- **WHEN** a fast unit exited before `started`; a live unit has no result yet, then the owner cancels; a grant file has no submission; the payload began and vanished
- **THEN** `started(recovered)` + `ended(succeeded)`, one CLI run; followed, then stopped at once by a cancel despite a read error; never submitted; `lost` by its own evidence + attempt 2 in one transaction, never two live units
- **AND** X-36, X-38, X-40: a result or typed failure found is collected, even after an earlier daemon died
- **AND** X-39 residual: a dead daemon's late start can run a unit that exits at once after release

#### Scenario: X-48 a turn outlives the daemon (step8: TestRestartFollowsLiveUnitToItsOwnSuccess, TestRestartCollectsLiveUnitFailureByItsOwnExit)
- **WHEN** `faro serve` dies mid-turn and restarts while the unit runs; the turn then ends with a result; with a typed failure
- **THEN** no `StopUnit`, no job listing, no `closed.json` while it runs, one unit and one CLI run; `succeeded`; that failure class, never `lost`

#### Scenario: X-52 a queued start is replaced (step8: TestRestartReplacesQueuedStartWhileResultIsUnreadable)
- **WHEN** a restart finds no active unit, the dead daemon's start still queued, its result unreadable
- **THEN** the queued start is replaced by a stop without listing jobs, and the never-entered run ends `lost` with `daemon_restart` + attempt 2 in one transaction
