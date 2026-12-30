# task-lifecycle

## Purpose
The pure state machines of a task and its stage runs: transitions, cancellation, the retry ladder, the breaker, escalation.

## Requirements

### Requirement: Task and run states
A task SHALL be `backlog`, `queued`, `running`, `blocked`, `done` or `cancelled`, a stage run `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed` or `stopped`; a `running` task SHALL have exactly one non-terminal run, the last; waits SHALL be computed, never states, with no triage state or automatic reclaim.

#### Scenario: Property oracle (step3: TestRandomSequences, TestDeterminism)
- **WHEN** seeded random input sequences run through `task.Apply`
- **THEN** after every transition a rejection changes nothing; terminal tasks and runs absorb all but a capacity observation; `blocked` iff one open gate; `stop_job` iff a run entered `stopping` from `starting` or `running`; an error comes with exactly `task.Output{}`

### Requirement: Transition table
Each input SHALL apply only from its table state and guard: entering a `human` stage at submit or release opens its gate in the same transaction with no stage run; a claim creates a `waiting` run at `current_stage`; a successful end follows its `(stage, routing_key)` edge to a run, `done(delivered)` or a gate; a terminal task SHALL refuse every input with `event.rejected(invalid_transition)`.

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
A stage's attempts SHALL be contiguous `1..N`, a ladder retry SHALL be created as attempt + 1 in the failure's transaction, and a `transient` retry or any run with `resumed_from` SHALL be admitted only on its predecessor's route `(cli, model, effort, account_id)`, failing closed when that predecessor or route is missing; a `limit` retry that left another route to try SHALL be pinned to none.

#### Scenario: X-9 and X-11 attempts and pins (core/task: TestAnAttemptSequenceGapFailsClosed, TestAPinnedRetryIsAdmittedOnlyOnItsPredecessorsRoute)
- **WHEN** a loaded aggregate has an attempt gap or duplicate; a pinned retry is admitted on another route; its predecessor row is missing or route-less
- **THEN** `Apply` fails closed; `invalid_transition`; an aggregate error
- **AND** fresh session-loss retries and runs after a gate resume are not pinned
- **AND** X-12 residual: a stale `resumed_from` to an older attempt of an intact sequence is followed

### Requirement: Retry ladder
A failure SHALL follow its class: `limit` moves fresh to the next un-limited account or candidate, else resumes at `resets_at`; `route_incompatible` moves fresh to the next candidate not yet refused, else gates; `transient` waits `retry.transient_backoff_s[n-1]`, then gates; session-loss classes resume `retry.resume_attempts` times, then run one fresh (one deliver attempt), then gate; agent-correctable classes retry once; others SHALL gate at once.

#### Scenario: Ladder by class (step3: TestRetryLadder; core/task: TestALimitRetriesOnlyOnAResetAfterItsEnd)
- **WHEN** each class fails repeatedly; a `limit` with no route left lacks `resets_at > ts`; a computed time leaves years 0001..9999
- **THEN** `limit` with no route left and session resumes carry `resumed_from` = the failed run, `transient` and fresh-session retries none, then a gate; `protocol_error` with a null signature, gating at once; `invalid_output`, `permission_violation` and `harvest_refused` retried once fresh, the second gating whatever its signature; an error, never clamped

#### Scenario: A limit keeps its work (step3: TestALimitedRunsNextAttemptContinuesFromItsPartial, TestALimitWithoutAPartialRetriesFresh)
- **WHEN** a limit ends a run that left a partial; another that left none
- **THEN** the retry's session is new and its checkout the partial (run-isolation: "A stage continues from its partial"); today's checkout

#### Scenario: A limit moves on (step12: TestCodexLimitFallsThroughAccountsThenCandidates, TestCodexAuthFailureGatesWithoutFailover)
- **WHEN** the first account of a route is limited with no reset, the next with a reset hours away, the candidate after them has an account; a login expires
- **THEN** each retry starts at once on the next route, fresh with a new session, a disabled account never used and no gate opened; the expired login opens the failure gate on its run, no other account is tried and none is disabled

#### Scenario: A per-candidate mismatch moves to the next candidate (step12: TestRouteIncompatibleMovesToNextCandidateInsteadOfGating, TestRouteIncompatibleSkipsAllAccountsOfBrokenCandidateAndGatesWhenExhausted)
- **WHEN** a candidate fails `route_incompatible` with another candidate configured, then when every configured candidate has failed `route_incompatible`
- **THEN** the retry skips every remaining account of the broken candidate and moves fresh to the next candidate without opening a gate or signing out any account; once no candidate remains it opens a failure gate

### Requirement: Same-failure breaker (FR-39)
The same `(stage, failure_class, signature)` twice in a row SHALL open a `failure` gate at once, except `limit`, `auth` and `route_incompatible`; a streak SHALL count consecutive failed runs of one stage, and a run that opened a gate SHALL end it.

#### Scenario: Breaker and streak (step3: TestFailureStreakResetsAcrossAResolvedGate, TestK6OtherClassesKeepSignature)
- **WHEN** two runs fail in a row with one signature; a resolved failure gate is followed by the same failure
- **THEN** a `failure` gate; the ladder starts over
- **AND** a capacity loss or vanished payload signs its own run; a repeated launcher exit signs its code

### Requirement: An unfit envelope ends invalid_output
A `succeeded` report SHALL fit its stage's envelope (the schema id, an edge for its routing key, a body `status` equal to the key, a valid envelope question exactly on a decision edge), core reading nothing else of an agent's body but the two members a `test_return` edge names; an unfit one SHALL end the run `failed(invalid_output)`, which the retry ladder retries once, unless a recorded cancel wins, never rejected, as the worker sends one terminal report.

#### Scenario: X-3 unfit envelopes (core/task: TestAResultOffItsStagesSchemaOrRoutingKeyIsUnfit; step3: TestCoreReadsOnlyTheEnvelope)
- **WHEN** a result names another schema, a key without an edge or another `status`; a decision edge's question is missing or breaks its bounds; a non-decision edge carries one; a fitting envelope wraps fields its schema forbids
- **THEN** `invalid_output`, independent usage kept; the fitting envelope is accepted; a malformed stored body fails closed on reload

#### Scenario: The test return reads two members (step3: TestTestReturnPayloadsArePresentExactlyOnTheirOutcome, TestOutcomesOfTheSameNameWithoutAReturnEdgeFollowTheirEdge)
- **WHEN** the implementer or author named by a `test_return` edge ends with `test_wrong` or `test_right` absent or present on the wrong outcome; any other stage, or a declaration without the edge, wraps a member of those names
- **THEN** the first is `invalid_output`; the others are accepted by their envelope alone

#### Scenario: X-5 terminal metadata (core/task: TestTerminalMetadataIsPersistable, TestTerminalMetadataDropsANegativeOrOverLongCostRow)
- **WHEN** invocations share an `n`, offsets are reversed, a transcript path is relative or a cost passes 32 characters
- **THEN** each bad component is dropped, valid ones kept, the run `failed(protocol_error)` unless a cancel wins
- **AND** X-14 residual: the step 3 oracle lets either conflicting duplicate-`n` row survive

### Requirement: Backlog and release
A spec with `release` false SHALL be recorded `backlog`, which the scheduler never reads; `task.released` SHALL re-pin a backlog task to the work type the current config pins (even if its old pin builds no graph) and queue it at the release's own seq — or open its `human` entry gate at once — a refusal leaving it in backlog on its old pin; `task.cancelled` SHALL end a backlog task at once.

#### Scenario: Release from an unbuildable old pin (step6: TestReleaseFromUnbuildableOldPinRepinsToCurrentDeclaration)
- **WHEN** a backlog task pinned to an old unbuildable declaration is released while the current config holds a valid one
- **THEN** it re-pins to the current declaration and enters its entry stage cleanly

#### Scenario: Held and released (backlog: TestReleaseQueuesAtTheReleaseSeq, TestReleaseRepinsTheCurrentDeclaration)
- **WHEN** a held spec is submitted beside a queued one; it is released after a task submitted later; the config applied a newer declaration meanwhile
- **THEN** only the queued one is claimed; the released task queues behind the later one; it runs on the newer pin
- **AND** a task not in backlog refuses a release with `invalid_transition`

#### Scenario: Refused release and cancel (backlog: TestReleaseRefusalKeepsTheTaskInBacklog, TestCancelFromBacklogIsInstant)
- **WHEN** the work type is gone or a preview at release; a backlog task is cancelled
- **THEN** intake's code, nothing recorded, the task in backlog on its old pin; `cancelled` with no run and no command

### Requirement: Writes on a pin that builds no graph
The cancel of a task with no stage run, like release, labels, priority and archive, SHALL NOT build the task's pinned stage graph, so such a task can still be cancelled and archived when its pin no longer builds one. A gate answer, or the cancel of a task with a stage run, on such a pin SHALL be refused `work_type_unusable` naming the pin's name, version and sha256, nothing stored.

#### Scenario: Old pin that builds no graph (backlog: TestANeverStartedTaskOnAnInvalidPinCancelsAndArchives, TestAStartedTaskOnAnInvalidPinRefusesTyped)
- **WHEN** a backlog or queued task, and a blocked task, are pinned to a declaration that decodes but builds no graph, and each is cancelled, the blocked task's gate is answered `retry`
- **THEN** the never-started ones cancel and archive; the blocked task's cancel and answer are `409 work_type_unusable` naming the pin, nothing stored, an identical retry answered the same

### Requirement: Labels and priority edits
`task.labelled` SHALL add and remove labels of a task in any state, and `task.priority_set` SHALL change a backlog task's class only; an edit naming no label, a label in both lists or a label breaking the key rule SHALL be `schema_invalid`, a class change outside backlog `invalid_transition`.

#### Scenario: Edits (backlog: TestLabelsAtIntakeAndEdited, TestPriorityEditableOnlyInBacklog)
- **WHEN** labels are set at intake and edited, also after cancel; an edit is empty, overlapping or malformed; a queued task's class is set
- **THEN** the labels in ascending order, a label already there or absent changing nothing; `schema_invalid`; `invalid_transition`

### Requirement: Archive
A done or cancelled task SHALL be archived once, by `task.archived` or by the writer's scheduling pass once 30 days have passed since its `closed_at`, which sets `archived_at`; archive is no state, and lists hide an archived task unless asked.

#### Scenario: Manual and automatic (backlog: TestArchiveHidesATerminalTask, TestTerminalTasksArchiveAfterThirtyDays)
- **WHEN** a cancelled task is archived; a task closed 31 days ago meets a scheduling pass; a task is open or closed 29 days ago
- **THEN** `archived_at` is set and the default list hides them; the others stay listed
- **AND** archiving a task twice, or one not closed, is `invalid_transition`

### Requirement: Found items become backlog tasks
When a run ends accepted and its result body carries `found`, the writer SHALL file in the same transaction one unreleased `p3` backlog task, labelled `found-by-<parent seq>`, for each distinct item and each distinct non-blocking finding, never twice for one item; a failed, refused or stale run SHALL file nothing. A title past 200 characters and a brief past 4000 SHALL be filed clipped, never refused, the brief with a marker naming the run whose stored result keeps all of it.

#### Scenario: Items, findings and retries (step6: TestAnAcceptedImplementFilesEachFoundItemAsABacklogTask, TestNonBlockingReviewFindingsBecomeBacklogTasks)
- **WHEN** an implement result reports two items; the same end is reported again; a later run reports them again; a result is unfit; a review reports non-blocking findings; a `dev.repo` v4 task ends a review
- **THEN** two tasks are filed once each, on the parent's pinned work type, with the kind as a second label, the parent in the brief and a `task.submitted` caused by the run's end; a failed run and a v4 task file none
- **AND** an item naming an unconfigured repo is filed in the parent's primary repo with the named repo in its brief

#### Scenario: Over-long text is clipped (step6: TestAnOverLongFoundBriefIsClippedNotDropped)
- **WHEN** an item's brief runs past 4000 characters; another is exactly 4000
- **THEN** the first is filed cut at 4000 with a marker naming its run, the run's stored result whole; the second is filed whole

### Requirement: A declared failure ends the task
A failure whose class the pinned declaration lists in `ends_on_failure` SHALL end the task `done(failed)` in the failure's transaction, with no retry and no gate, unless a recorded cancel wins; a task spec's `gate_on_failure` listing the class SHALL open the failure gate instead; every other class SHALL follow the retry ladder, and a limit with no route left SHALL leave the task `running` with a waiting run.

#### Scenario: Client failures end, owner failures gate (agentrun: TestOutputBreakingTheClientSchemaEndsTheTaskFailed, TestAgentRunAuthFailureStillOpensTheFailureGate)
- **WHEN** an `agent.run` run ends `invalid_output`; another ends `auth`
- **THEN** the task is `done(failed)` with no gate and no `send_notification`; the failure gate opens and notifies as for any type

#### Scenario: A spec keeps the gate (step3: TestDevRepoV9BudgetExhaustedEndsTheTaskUnlessItsSpecAsksForTheGate)
- **WHEN** a `dev.repo` v14 `implement` run (v9 to v15 list `budget_exhausted`) exhausts its budget, and again in a task whose spec lists it in `gate_on_failure`
- **THEN** the first task is `done(failed)` with no gate and no retry; the second opens the failure gate on the run

#### Scenario: A budget stop asks the owner (step3: TestABudgetStopKeepsItsPartialAndOpensTheGateNamingTimeAndBudget, TestABudgetStopWithoutAPartialGatesAndRetriesFresh)
- **WHEN** an `implement` run of a declaration that does not list `budget_exhausted` exhausts its budget with or without a partial; the gate is answered `extend_budget`, that run exhausts its budget too, and the gate is answered `retry`
- **THEN** the task is `blocked` on a failure gate offering `retry`, `extend_budget` and `cancel`, its question naming the seconds run and the budget; the resumed run continues from the partial with the extension added to its wall budget and its stop's gate names the extended budget; the retry continues from the newest partial with the tier's budget, or starts fresh when no partial was kept

#### Scenario: A limit is a wait (agentrun: TestAgentRunLimitWithNoRouteLeftIsAWait, TestAgentRunWithoutCapacityIsAWait)
- **WHEN** every route of an `agent.run` run is limited with a reset ahead; the broker holds a run's capacity request back
- **THEN** the task stays `running` with no gate, its result read shows `running`, not final, with a `retry_backoff` wait until `resets_at`; with a `broker_waiting` wait

#### Scenario: Cancel (agentrun: TestCancelEndsAQueuedOrRunningAgentRun)
- **WHEN** a queued `agent.run` task and a running one are cancelled by the client that submitted them
- **THEN** both end `cancelled`, the running one after its `stop_job` and quiesced unit, and their result reads are final with no output

### Requirement: A client's failure streak alerts
When one source's last `limits.client_failure_alert_after` ended tasks of client-result declarations all ended `done(failed)`, the writer SHALL raise one `client_failures` alert whose subject is the source's actor id; that source's next `done` end of another outcome SHALL clear it, and a cancelled task SHALL neither count nor reset.

#### Scenario: Streak (agentrun: TestAClientsFailureStreakRaisesOneAlert)
- **WHEN** with the threshold 3, one client's tasks end failed, failed, cancelled, failed, failed; another client's task fails meanwhile; then the first client's next task succeeds
- **THEN** one open alert for the first client from its third failure on, with one alert notification, none for the other; the success clears it

### Requirement: An agent-correctable failure retries once with its detail
`invalid_output`, `permission_violation` and `harvest_refused` are agent-correctable: one fresh retry, whose job SHALL carry `previous_failure_detail`, the run's `failure_detail`, what the end named (each validator error's path and keyword, a refused path, a reason) within 1000 characters, shown as written in the prompt; a second end of the class at the stage SHALL gate, and a retry after any other class carries none.

#### Scenario: The detail reaches the retry (step3: TestInvalidOutputIsRetriedOnceWithItsValidatorErrors; step6: TestInvalidOutputRetryJobCarriesTheStoredDetail)
- **WHEN** a run fails `invalid_output` with validator errors or by core's own judgement, `permission_violation` on `contracts/job.v1.json`, `harvest_refused` for `limit`, `gitlink` and `no_change`, or with 200 long errors; a detailed retry then fails `transient`; a new engine builds the retry's job from the store
- **THEN** the retry's job names each path and keyword (core's judgement: a non-empty reason), the contract's path, the reason and gitlink path; within 1000 characters starting with the first error; the run keeps the same `failure_detail`; the `transient` retry carries none; the stored detail reaches the rebuilt job
- **AND** the same signature again, or the class again, opens the `failure` gate

#### Scenario: Through the worker (step9: TestPromptShowsThePreviousFailureDetailAsWritten; step10: TestNoTestsWithAChangedTreeIsRefused)
- **WHEN** a job carries a detail with quotes and a line break; a real harvest refuses a gitlink, a changed `no_tests` or an unchanged `done`, and the retry does the same
- **THEN** the prompt shows the detail unescaped after the stage inputs; the retry's job and prompt name the path, `changed` or `no_change`, and the retry's refusal opens the one gate

### Requirement: Quota observations
In a run's `stage_run.ended` transaction the writer SHALL store each reported window of the run's account as an observation of source `turn` at the run's `ended_at` (pool `default` unless named) and make it the window's state only when newer than the stored one; a `limit` failure whose run reported no rejected window SHALL be a rejected observation of window `limit` with the failure's reset.

#### Scenario: Observations (step12: TestLimitFailureIsARejectedQuotaObservation, TestQuotaKeepsTheNewestObservation)
- **WHEN** a run reports windows with a rejected one; limits end with and without a reset and no windows; an older end arrives after a newer one
- **THEN** one observation each and no `limit` window; a rejected `limit` window with that reset or none; the newer state kept, both in the history, a window only the older one reported current

### Requirement: Quota probes
An enabled account that is neither `account_off` nor signed out, on a CLI whose runner reports usage, with no probe in flight SHALL get one probe once `quota.probe_after_h` hours pass after the newest of its newest observed window, its last probe's submission and the first `config.applied`. A probe SHALL be one attempt of a task no list shows, pinned to the account at effort `low` (`none` where unsupported), read-only, at most 300 s.

#### Scenario: Probed once per window (step12: TestQuotaProbeStartsOneCheapRunOnAnAccountUnknownFor24Hours, TestFailedQuotaProbeIsRetriedOnlyAtTheNextWindow)
- **WHEN** an enabled account has no observation for 24 h; its probe reports windows, or fails; a normal run observes it; it is off, disabled or on a CLI reporting no usage
- **THEN** one probe starts (a hidden task of the first active declaration whose entry stage is read-only with no repo lease, labelled `faro:probe:<account>`, no repo, ended cancelled with its run) and no second while it is in flight; its windows are the account's fresh limits and the next probe is 24 h after them; a failed probe is not retried before the next window; a normal run's observation moves the next probe to 24 h after it; no probe in the other cases

### Requirement: Usage probes
An enabled account that is neither `account_off`, nor on a switched-off CLI, nor signed out, on a CLI with a usage prober, SHALL be asked for its usage once per `quota.usage_probe_every_min` whether the last attempt answered or failed, in the daemon with no broker lease; an answer SHALL be one `quota.probed` event and its windows observations of source `probe`, with no run, at the event's time; a failure SHALL be logged and store nothing.

#### Scenario: Probed hourly (step12: TestUsageProbeSkipsOffDisabledSignedOutAndUnprobedAccounts, TestUsageProbeFailureRecordsNothingAndWaitsFullInterval)
- **WHEN** agy accounts are on, off, cli-off, disabled or signed out and a codex one has no prober; time passes 59 and 60 minutes; a probe fails
- **THEN** only the on, signed-in agy accounts are asked, at first sight and every interval, and one `quota.probed` event each; a failed one is asked again after the interval and records nothing; a switched-on account is asked at the next tick

#### Scenario: Migration 0025 (epoch2: TestMigrationRetiresOnlyCurrentThirdPartyWindows)
- **WHEN** a database at 0024 holds rejected windows and observations of the pools `gemini` and `3p`
- **THEN** only the current windows of `3p` are gone; every observation is kept

#### Scenario: Migration 0014 (epoch2: TestMigration0014AddsQuotaSourceAndDropsClaudeGPTCurrentWindows)
- **WHEN** a database at 0013 with a run's observations of two pools, one of them `claude_gpt`, is migrated
- **THEN** every observation and current window is source `turn` with its run, the current windows of `claude_gpt` are gone, a probe row has no run, and a probe with a run or a turn without one is refused

### Requirement: Signed out on auth
A run on an account that ends failed `auth` SHALL raise that account's one `account_signed_out` alert (subject: the account id) in its end's transaction, notified as any alert, and SHALL still open its failure gate with no other account tried; a later `auth` end on a signed-out account SHALL raise nothing more.

#### Scenario: An expired login (step12: TestAuthFailureSignsTheAccountOut, TestCodexAuthFailureGatesWithoutFailover)
- **WHEN** a codex login expires, then another account's
- **THEN** the gate opens on that run and no other run starts for the task; one alert and one alert notification per account; `/v1/quota` shows each `signed_out` since its end

### Requirement: A refused route alerts
A run that ends failed `route_incompatible` SHALL raise one `route_incompatible` alert in its end's transaction, subject `<cli>/<model>`, its detail the account, the effort and the CLI's own text on one line; a later refusal of the pair SHALL raise nothing more while it is open. The pair's next succeeded run, or a newly applied configuration whose routing table does not name the pair, SHALL clear it. It SHALL switch no account, CLI or route off.

#### Scenario: Raised once, cleared by a success (step12: TestRouteIncompatibleAlertsOnceAcrossAccountsUntilSuccess)
- **WHEN** two tasks' runs of one agy model on two accounts are refused, the first with a text holding a line break and an escape; a third run of it succeeds
- **THEN** one open alert and one alert notification to the agent sink, with the first refusal's account, effort and text on one line; no switch is written; the success clears it, the chat sink takes neither

#### Scenario: One per pair, cleared by a reload (step12: TestReloadClearsOnlyRetiredRouteAlerts)
- **WHEN** a task's runs are refused on two agy models, one with no text, and on another CLI's candidate of the same name; a reload keeps one pair
- **THEN** three open alerts, the one with no text naming its account and effort alone; the kept pair's stays open

### Requirement: A resumed task continues from an ended task's output
A task that ended without landing and recorded an output SHALL be resumable into a new task with the old spec, `rerun_of_task_id`, the note's line `Resumed from #<seq> (ended <code>): <note>` before the old brief and a `resume` record of its newest output, entering at a check or `rw-main` agent stage (the request's, else the work type's entry). Until a run of its own records an output, its checkouts are that change rebased onto main's pin. A task with input files SHALL NOT be resumed.

#### Scenario: Resume after a spent test return (step10: TestResumeAfterTestReturnExhaustedStartsAtWriteTestsOnTheOldOutputRebasedOnMain)
- **WHEN** a task ended `test_return_exhausted`, main moved, and one resume with a note is made
- **THEN** the new task has the old spec, the note line, `rerun_of_task_id` and the resume record, and its first run is `write_tests`, on a checkout holding main's fix, the old test and the old code over main's new head; no branch appears on origin
- **AND** the same key and request answers the same task, the same key with another note is `idempotency_conflict`, a stage the work type lacks is `schema_invalid`

#### Scenario: Resume at the check (step10: TestResumeAfterCheckExhaustedFromCheckChecksTheOldOutputRebasedOnMain)
- **WHEN** a task ended `check_exhausted`, main was fixed, and the resume names `check`
- **THEN** the check runs first, on the old output rebased onto main's new head, that head its output's one parent and base

### Requirement: A task snapshots its model data-use ceiling
A task SHALL carry `model_data_use`, the lowest of its repos' `model_data_use` read from `faro-contract.toml` at main at intake and again at release, null when a repo declares none, has no readable contract or no repo is named; the task read SHALL show it, and a contract that declares a ceiling no `data_use` value names SHALL be refused.

#### Scenario: Snapshots (opencode: TestJointDataUsePicksStrictestCeiling, TestRepoDataUseCeilingControlsRoutingAndRecordsSkips)
- **WHEN** tasks name one repo, two repos, an unreadable repo, or a backlog task is released after its repo opted in
- **THEN** the task shows the declared, the lowest, null, and the ceiling re-read at release

### Requirement: A protected partial gates at once
A run that ends `failed(permission_violation)` holding `partial_output.protected_edit` SHALL open one `failure` gate at once, source `protected_partial` naming its paths and with its question naming them, the run's reason and as much of the diff as fits, and SHALL create no retry run. The gate offers `approve_protected`, `reject_protected` and `cancel`, `reject_protected` its default; the next attempt continues from the partial with the answer's verdict and reason.

#### Scenario: The gate and its answers (step3: TestAProtectedPartialOpensTheOwnersGateAtOnce, TestRejectProtectedContinuesFromThePartialWithTheEditsReverted)
- **WHEN** a protected refusal keeps its tree, a second one follows an approved continuation, and the gate is answered each way; a `permission_violation` keeps no partial
- **THEN** one open gate with the three options in order, no deadline and the reason before the diff, at the first end and never behind the breaker; `approve_protected` and `reject_protected` queue the stage with the verdict and `gate_answer`, `cancel` cancels the task; the end without a partial takes the ladder's one retry

### Requirement: Every failed run says why
Every failed run SHALL store a non-empty `failure_detail`: its validator errors, else the end's `detail` (the CLI's error text or the classifier's reason, with the last stderr line), else its typed facts. The worker SHALL redact and bound a `detail` before the end is reported.

#### Scenario: Stored for every class (step3: TestEveryFailureKeepsItsReasonAndOnlyCorrectableRetriesReceiveIt, TestInvalidTranscriptRecordsWhyCoreRejectedTheEnd)
- **WHEN** each class ends with a detail, an end carries none, core rejects its metadata, or a `limit` has no reset ahead
- **THEN** the run stores the reason, the typed facts, core's reason, or one starting "limit with no reset ahead"

#### Scenario: Redacted at the worker (step9: TestCollectionAndRestartRedactBeforeValidatingTheFailure, TestFailureDetailIncludesOnlyTheLastNonblankStderrLine)
- **WHEN** a detail holds an MCP token, a bearer word, an address, a long token run, control characters or over 1000 characters, collected or drained after a restart
- **THEN** each secret is `[redacted]`, the text is one bounded line and the failure keeps its class

### Requirement: Landing batch membership and rider settlement
`stage_run.batched` (system actor, caused by the carrier's event) SHALL apply only to a `waiting` run to record `joined`, `left` or `settled` (with its result, ending the run `succeeded` with null `started_at`, `unit` and `broker_ref`). A red `merged_check` on a shared tip SHALL NOT follow `failed` or charge its bound, instead creating a waiting `integrate` run in the member's split half; a solo red `merged_check` SHALL follow `failed` and charge its bound.

#### Scenario: Rider lifecycle and shared-tip split (step3: TestStageRunBatchedJoinedLeftAndSettled, TestSharedTipRedMergedCheckSplitsWithoutChargingAnyTask)
- **WHEN** a waiting run joins, leaves or settles via `stage_run.batched`, or a non-waiting run receives it; a shared-tip or solo `merged_check` fails
- **THEN** waiting transitions succeed and non-waiting or malformed ones reject; shared-tip failures split uncharged into fresh `integrate` runs while solo failures follow `failed` and charge bound 1
