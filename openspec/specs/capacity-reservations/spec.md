# capacity-reservations

## Purpose
Each stage run's capacity from a broker through Faro's port: request, observation, release, loss, history reset.

## Requirements

### Requirement: Whole need, held before start (FR-40)
Every stage run SHALL take its whole need from the broker through the port and start its unit, and an agent's container inside it, only while the broker confirms the reservation held; a lost reservation stays charged as the broker defines while Faro stops the unit.

#### Scenario: Lifecycle over every broker (step7: TestBrokerPortLifecycle; step6: TestConfiguredBrokerRunsLifecycle)
- **WHEN** one task runs end to end over hostres, the fake and `none`
- **THEN** each start follows a held observation, each end releases; `none` holds every request at once

### Requirement: Broker selection
Config key `broker` SHALL select `none` (serve schedules nothing) or an adapter wired by the composition root (`fake` loads but `faro serve` refuses it); changing brokers SHALL need a drain with every reservation settled, as no reference passes between brokers.

#### Scenario: Selection (step5: TestBrokerNoneLoadsWithoutAdapterSettings; daemon: TestServeNoneLeavesWorkQueued)
- **WHEN** `broker = "none"` loads without adapter settings; `faro serve` runs with it
- **THEN** it loads; intake and reads are served, nothing is scheduled
- **AND** X-28: another broker over unsettled reservations is unsupported; those runs are never released

### Requirement: Durable request intent (INV-19, FR-99)
A request SHALL be identified by the run and its `start_job` id, marked `broker_pending` before the first send and repeated under that identity after any error or restart until answered, even once the run no longer wants it; a run SHALL execute at most once.

#### Scenario: Lost reply (step6: TestCapacityRequestReplayAfterLostReply; step7: TestRunEndingBeforeBrokerIntentClearsPendingRequest)
- **WHEN** a request's reply is lost; the run ends before any intent
- **THEN** the replay returns the same reservation, one run starts; the mark clears with nothing requested

### Requirement: Port calls and the opaque reference
`Request`, `Observe` and `Release` SHALL return a confirmed observation with the reference to use next, or an error (`ErrUnavailable` when nothing was decided); `broker_ref` SHALL be a JSON object only the adapter reads, stored byte for byte; `ErrRefused` SHALL end the unstarted run `failed(spawn_error)`, settled.

#### Scenario: Reference and refusal (step1: TestBrokerReferenceKeepsExactBytes; step7: TestDefinitiveSubmitRefusalThroughPortIsSpawnError)
- **WHEN** a reference round-trips; a submit is definitively refused; `stage_run.started` names a reference neither current nor adopted
- **THEN** exact bytes; `spawn_error` with one signature; `invalid_transition`
- **AND** a repeat under which nothing was held answers `ended`, settled, with no reference

### Requirement: Launcher exits (FR-109)
By the launcher's exit codes, a refused reservation SHALL map to `capacity_lost` and an unavailable broker or a bad invocation to `spawn_error`, never `lost`, releasing the reservation, when lease and unit evidence attribute the exit to the launcher.

#### Scenario: L-5 and R-3 (step8: TestLauncherRefusalWithoutPayload, TestPayloadExitCodesDoNotImpersonateLauncher)
- **WHEN** the launcher refuses a stale grant; reports an unavailable broker; the payload itself exits with one of those codes
- **THEN** no `exec.json`, `failed(capacity_lost)`, no CLI; `failed(spawn_error)`, released; the payload's own failure

### Requirement: Release after quiescence
The engine's pass SHALL request for a claimed, unstarted start, observe open reservations and release one only once its run is over or its `stopping` unit is recorded quiet (`stage_run.unit_quiesced`), repeating every second and when capacity may free.

#### Scenario: Stop release (step7: TestStopEndRequiresQuiescenceWithSettledCapacity; step8: TestRestartLateGrantWaitsForDurableQuiescence)
- **WHEN** a stop is claimed while the unit may run; a late grant reaches a run a restart is stopping
- **THEN** capacity stays charged until `unit_quiesced` commits

### Requirement: Settle rule (INV-22, FR-93)
A run SHALL store its latest accepted observation, ordered by `(generation, version)` with the generation always 0 and never stored, a terminal run keeping a settled one; a first observation SHALL be accepted only while the start is unresolved, later ones only for the same reference.

#### Scenario: L-6 and the settle cases (step3: TestScenarioL6LeaseViewWhileStopping, TestScenarioR9SettleRule)
- **WHEN** a settled observation arrives in `stopping`, then `ended`; a replay or lower version; the first of a new generation
- **THEN** stored and kept by the end, with usage and `waited_ms`; ignored; stored whatever its version

### Requirement: A lost reservation stops the run (FR-101)
In `starting` or `running`, an observation `lost` for any reason but `released` SHALL put the run (a declined check aside) in `stopping(capacity_lost)` with one `stop_job`, and no new attempt SHALL start until the old unit is inactive.

#### Scenario: L-1, L-2 and L-7 (step8: TestCapacityLossStopsBeforeRetry, TestCapacityLossFencesStaleTerminalReport)
- **WHEN** the broker expires or revokes a running reservation; a crash follows the SIGTERM; Faro releases its own
- **THEN** one stop, `ended(failed: capacity_lost)` only after unit inactivity, then attempt 2; one terminal event; settled, no stop

### Requirement: A repo sizes its check
A stage on the `check` capacity row (a check, a merged check) SHALL take its need from the task's primary repo's `check_cpu_tokens` and `check_mem_mib` where set, else from the row; placement and the broker request SHALL use it, and a reload SHALL change only the next admission.

#### Scenario: Repo check size (step3: TestCheckJobCapacityUsesRepoCheckSizeOrFallsBackToCheckRow; step6: TestTwoFourTokenRepoChecksFitOneEightTokenNodeTogether, TestReloadChangesNextCheckAdmissionWhileRunningCheckKeepsItsNeed)
- **WHEN** repos set a check size, one sets none, two 4-token checks meet an 8-token node, then a reload changes the size
- **THEN** each takes its repo's value or the `check` row; both fit the node and the broker is asked for the repo's need; the next admission uses the new size and a running check keeps its own

### Requirement: A check asks for what its placement takes
A check placed on a node SHALL ask its broker for the `remote-check` row alone, waiting without bound; one placed on the host SHALL ask for its whole need, granted at once or declined (`wait_timeout_s` 0), so it never holds a place in the broker's queue. A declined check (its reservation ends on that timeout without having been held) is no outcome: it stops `not_placed` with no failure, retry or gate, a fresh run waits to be placed, and the host takes no check for a minute.

#### Scenario: Request by placement (step7: TestLeaseRequestFollowsTheJobsPlacement; step3: TestOnlyACheckOnTheHostAsksToBeGrantedAtOnce)
- **WHEN** a check is placed on a node; on the host
- **THEN** the host share, waiting; the whole need, at once or declined

#### Scenario: A check waits in faro (step6: TestACheckNoExecutorHasRoomForWaitsInFaro, TestAWaitingCheckStartsOnWhicheverExecutorFreesFirst, TestACheckStartsOnTheHostAtOnceWhenOnlyTheHostHasRoom, TestAnAgentIsGrantedWhileALargerCheckWaits, TestTheDaemonStartsAWaitingCheckOnceTheHostHasRoom)
- **WHEN** no executor has room, then a node or the host frees; an agent asks for less while the check waits
- **THEN** one waiting run with no job and no request, which starts on the one that frees first, still attempt 1; the agent is granted at once

#### Scenario: A declined check (step6: TestADeclinedCheckWaitsAgainAndLeavesTheHostAloneForAMinute; step3: TestADeclinedHostCheckEndsNotPlacedAndWaitsForPlacementAgain, TestADeclinedHostCheckConsumesNoRetry, TestOnlyADeclinedRequestIsNotPlaced)
- **WHEN** the host fills up between the sample and the request; a held, expired or running reservation is lost
- **THEN** `stopped(not_placed)` and one fresh waiting run without `previous_failure`, counted in no streak; `capacity_lost`

### Requirement: Room for a check
`Room` SHALL answer what a request made now would find free: on hostres the free capacity less every queued request's need, on `none` and `fake` anything. It SHALL be read at the end of every capacity pass, wake the scheduler when it changes, and be forgotten before a request is sent. Without an answer (an outage, recovery, a halted adapter) the room is unknown and no check starts on the host; past `alert_after_s` an outage raises `broker_unreachable` about the host until the next answer.

#### Scenario: Known and unknown room (step7: TestHostresRoomIsWhatEveryQueuedRequestLeavesFree, TestHostresRoomIsUnknownWithoutAnAnswer, TestAnUnlimitedBrokerHasRoomForAnyCheck; step6: TestACheckTakesNoHostWhoseRoomIsUnknown)
- **WHEN** requests are queued, class `work` is paused, capacity is lowered below its charge; hostres stops answering, then returns
- **THEN** what is left, never below zero, and zero under the pause; `ErrUnavailable` and one alert, cleared by the next answer; meanwhile a check starts on a node with room only

### Requirement: A wait for capacity is not run time
A run SHALL wait for its grant in `starting`, shown as `broker_waiting` and never charged to its wall budget (agent-turns). An agent run's wait has its own limit, `limits.grant_wait_s` (`0`: none), which its job carries and its request sends as `wait_timeout_s`; every other run but a check on the host waits without bound. The wait ends with the grant, a stop, or the broker ending the reservation, on that timeout too: a loss (`capacity_lost`), never `budget_exhausted`.

#### Scenario: A long wait (step8: TestWallBudgetExcludesTheWaitForAGrant, TestALongWaitTheBrokerEndsIsCapacityLostNotBudgetExhausted; step3: TestOnlyACheckOnTheHostAsksToBeGrantedAtOnce; hostres: TestLeaseRequestCarriesTheJobsGrantWait)
- **WHEN** a request stays queued for longer than the run's wall budget; the broker then grants it, or times it out
- **THEN** meanwhile no unit, CLI process or end; the run starts with its whole budget; `failed(capacity_lost)` with reason `timeout` and no run time, then a new attempt and no gate
- **AND** an agent's request carries the configured limit, a check's on the host 0, any other none

### Requirement: Broker unavailable (FR-41)
While the broker is unavailable no new run SHALL start: an unanswered request keeps its run's state with a `broker_unavailable` wait and a `broker_unreachable` alert after `alert_after_s`, running units continue, and Faro SHALL never fall back to another broker or mode.

#### Scenario: Outage (step7: TestQueuedWatcherOutageAndRecovery, TestStaleOutageRaiseCannotReopenClearedAlert)
- **WHEN** the broker stops answering and comes back
- **THEN** waits and one alert while down; the next definitive answer clears it for good

#### Scenario: Quiet pending request (step12: TestPendingRequestWarnsOnceAfterThreshold, TestFailingCapacityPassStillWarns)
- **WHEN** the broker leaves a run's request unconfirmed; a run's exchange fails another way
- **THEN** the run waits on the broker, no log line for 15 minutes, then one WARN naming the run; a WARN on that pass

### Requirement: Adapter boundary (FR-104)
An adapter SHALL validate what it sends against its broker's pinned contract, and inbound data SHALL reach Faro only as the port's typed observation, event reference and opaque wait sample, unknown values becoming `unknown`.

#### Scenario: Projections (step7: TestPinnedInboundCapacityProjections, TestFutureMinorInboundCapacityProjections)
- **WHEN** every pinned lease, wait and event example and a later minor's state arrive
- **THEN** port values; an unknown state is `lost(unknown)`, unsettled
- **AND** X-27: that lease is neither watched nor released, so it stays charged until Faro's session ends

### Requirement: Only confirmed answers decide (INV-20)
Only a reply with the status the broker's contract gives it and a decoded body SHALL decide, applied only while the run's reference is the one asked about and the version is higher; the port SHALL return anything else as an error.

#### Scenario: Unconfirmed answers (step7: TestSubmitRetriesMismatchedDefinitiveStatus, TestWatcherFencesInFlightView)
- **WHEN** a code arrives under a status the contract does not give it; a lower or replaced view reaches the writer
- **THEN** the call is retried; nothing changes

### Requirement: Journal writes are fenced
An adapter that follows its broker SHALL write through `broker.Journal`, every write comparing what the caller observed (reference, cursor) in one `BEGIN IMMEDIATE` transaction and changing nothing when it moved.

#### Scenario: Fenced cursor (h2: TestH2_AC_7_FencedBrokerCursor, TestH2_AC_6_OpenCapacityAndPartialIndex)
- **WHEN** a cursor advance or observation races a newer write
- **THEN** the stale write changes nothing

### Requirement: History regression fails closed (INV-21)
A broker history regression the adapter detects SHALL raise one `broker_contract` alert with the host id as subject and stop the adapter until Faro restarts: it SHALL cancel every request already sent, send none carrying a session secret, and settle, release, replace, hand off or import nothing more and open no session, so every run keeps its state and waits (FR-41).

#### Scenario: R-9 fail closed (step7: TestHistoryRegressionFailsClosed)
- **WHEN** a regression is detected with a holding, a waiting and an unanswered run, and a grant answers afterwards
- **THEN** one alert; each run keeps its state and observation, no stop, retry, session, import or `lease.json`
- **AND** residual: nothing recovers by itself; the operator stops Faro before restoring its broker

#### Scenario: In-flight requests end (step7: TestHistoryRegressionCancelsInFlightRequests)
- **WHEN** a submit, a release, a lookup and a lease read are in flight at the regression
- **THEN** each is cancelled; no later request carries a session secret

### Requirement: An unanswered request is resolved before its run ends
The writer SHALL refuse the end of a run that never started while its request is unanswered, and the capacity pass SHALL give back an ended run's unanswered request by lookup, never by replay, and settle it once the broker holds nothing.

#### Scenario: Failed Prepare (step8: TestPrepareFailureReleasesTheHostresLease; engine: TestEndOfAStartingRunIsRefusedWhileItsRequestIsUnanswered)
- **WHEN** Prepare fails with `spawn_error` after the grant, or while the request's reply is lost; a request is sent after the worker read the run and before its end commits
- **THEN** the run ends once the request resolves, its lease is released once, and no submit follows; the early end is refused and the worker looks again

#### Scenario: Ended run with an unanswered request (hostres: TestReleaseOfAnEndedRunsUnansweredRequestLooksItUpAndGivesItBack)
- **WHEN** an ended run with no recorded lease is released and hostres holds a grant for its request, or never received it
- **THEN** the grant is released or nothing is, no lease is submitted, and the answer is ended and settled, which settles the run's request
