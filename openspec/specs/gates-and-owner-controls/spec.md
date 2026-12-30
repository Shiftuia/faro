# gates-and-owner-controls

## Purpose
Typed human stops and the owner's controls: gates, answers, deadlines, switches and their notifications.

## Requirements

### Requirement: One open gate, opened by a typed input (INV-15)
A task SHALL have at most one open gate — `decision` (an agent's `blocked` result), `failure` (an exhausted ladder, the breaker, a delivery rejection, a failed check or an exhausted bounded edge) or `action` (entering a `human` stage, context source `human_stage`, no stage run) — opened only from a typed input, never inferred from prose; a failed check's gate SHALL carry source `check` with `log_tail`, an exhausted edge's source `edge_bound`.

#### Scenario: Action gate on a human stage (core/task: TestHumanStageSubmitAndReleaseOpenActionGate; step6: TestOwnerActionEndToEndOverV1)
- **WHEN** a task whose entry stage is `human` is submitted or released, even while paused
- **THEN** one `action` gate opens in the same transaction with no stage run, no deadline, source `human_stage`, `brief_md` clipped on a rune boundary as question, and the task enters `blocked`

#### Scenario: Gate kinds (step3: TestGatesFollowGateKinds)
- **WHEN** an agent reports `blocked`; a stage fails past its ladder
- **THEN** one `decision` gate with the agent's question and options; one `failure` gate with its context and run id; the task is `blocked`

#### Scenario: A failed check (step10: TestCheckFailureOpensAFailureGateWithTheLogTail)
- **WHEN** a check result `failed` takes an edge to a failure gate
- **THEN** one `failure` gate naming the check run, with that source, stored `log_tail` and question; the task is `blocked`

#### Scenario: An exhausted edge (step3: TestBoundedEdgeCountsTraversalsThenOpensItsGate, TestReviewChangesAreBoundedAndBlockedAsks)
- **WHEN** a bounded edge's outcome comes once more than its `max_traversals` and its `exhausted` is a failure gate
- **THEN** one `failure` gate naming that run, context source `edge_bound`, its question naming the stage, the outcome and the bound; the task is `blocked`; `retry` queues that run's stage again; `one_more_traversal` (effect `edge_resume`, on this gate only) queues the edge's target stage, so one more traversal runs and the next outcome past the bound opens the gate again

#### Scenario: One more traversal (step3: TestOneMoreTraversalQueuesTheExhaustedEdgesTarget, TestOneMoreTraversalIsOfferedOnlyOnAnEdgeBoundGate)
- **WHEN** an `edge_bound` gate is answered `one_more_traversal`; another gate is; it is paired with `extend_budget_s`
- **THEN** the task queues at the bounded edge's target; `unknown_option`, the gate open; `schema_invalid`

#### Scenario: extend_budget on the CLI (step12: TestCLIGateAnswerSendsExtendBudgetSeconds, TestCLIGateAnswerExplainsAMissingOrStrayBudget)
- **WHEN** the CLI answers `extend_budget` with and without `--extend-budget-s`, or another option with it
- **THEN** the seconds are sent; else a usage error naming the flag, nothing sent

### Requirement: Gate content (FR-66)
A gate SHALL carry a question, options, a default, actors, context, optional `notes` and an optional deadline, bounded by their contracts, with option semantics only from the generated `x-faro-gate-kinds` table: `action` and `failure` list the contract's options in order (`rebase_retry` only on a check run's gate; a `protected_partial` gate's are `approve_protected`, `reject_protected`, `cancel`), `decision` the agent's (key-rule ids, never a fixed id) then the fixed ones.

#### Scenario: Options from the table (core/task: TestEnvelopeQuestionValueRules, TestResearchReservedIDsFollowRegeneratedPolicy)
- **WHEN** gates are built; an agent option id has whitespace or equals a fixed id; a core file holds an option literal
- **THEN** options, labels and effects equal the table; `invalid_output`; the source check fails

#### Scenario: extend_budget (step3: TestExtendBudgetReachesTheResumedRun, TestOneMoreTraversalTakesNoBudget)
- **WHEN** a `failure` gate is answered `extend_budget` with an `extend_budget_s` inside the contract's bounds; another option carries the value
- **THEN** the resumed run gets the extension, its job's wall budget the tier's plus it; `schema_invalid`, the gate stays open

### Requirement: Allowed actors from config
A gate's actors SHALL come from config `gates.allowed_actors.{decision,failure}` (`action` reusing `decision`; names under the `actor-name` rule), stored on the gate at opening, and a human answer from anyone else SHALL be `not_allowed_actor`; no actor name SHALL appear in code, schema or DDL.

#### Scenario: Actors (step6: TestGateActorsFromConfig; step5: TestConfiguredGateActorNameBounds)
- **WHEN** a configured and an unconfigured actor answer real gates; a configured name breaks the rule
- **THEN** only the configured answer applies; config load fails

### Requirement: Decision default policy
Under the shipped `agent_default: true` policy a `decision` gate's default SHALL be one of the agent's options, and only a declaration with `decision_auto_default: true` (`research`: `false`) MAY set a `cancel` default outside them; a timed default SHALL only stop.

#### Scenario: X-8 policy (core/task: TestEnvelopeQuestionValueRules, TestAStoppingDecisionDefaultAppliesByTimeoutAtTheDeadline)
- **WHEN** an agent default names no own option; the table gives a timed default a `resume` effect or `requires`
- **THEN** `invalid_output`; `make contracts` fails and core never auto-resumes
- **AND** X-13 residual: with the unshipped `agent_default: false` the wire copy misdescribes `default_option`

### Requirement: Deadline answers
Only a `decision` gate SHALL have a deadline, and only for an applicable stopping (`cancel`) default needing no human field; at it a scheduling decision SHALL answer with that default as actor `system`; a `failure` gate, or any gate without one, SHALL stay open until an allowed actor answers: a `protected_partial` gate shows `reject_protected` as its default and applies it to nobody.

#### Scenario: R-8 deadline while down (step4: TestR8FailureGateTimeout, TestFR66GateWithoutStoppingDeadline)
- **WHEN** a failure gate opens, possibly with a deadline an older binary stored, and Faro is down for days before the scheduler runs; a gate has no stopping default
- **THEN** nothing answers the failure gate and the task stays `blocked`; it stays open

#### Scenario: X-53 only decision gates have deadlines (step3: TestGatesFollowGateKinds)
- **WHEN** a failure gate opens from the ladder; a decision gate's default does not stop
- **THEN** it has no deadline; it has none either

### Requirement: Gate answers
An answer SHALL name an open gate of the task and an offered option from an allowed actor; `resume` SHALL queue the task at the gate's run stage with the answer's `seq` as `enqueue_seq`, `advance` SHALL resolve the gate and end the task with the stage edge's outcome, `note` SHALL require a non-blank `reason`, append to `notes` and keep the gate open with no derived event or notification, and `cancel` SHALL cancel the task, closing the gate `resolved`.

#### Scenario: Action gate answers (core/task: TestActionGateAnswers; step6: TestOwnerActionEndToEndOverV1)
- **WHEN** an `action` gate receives `discuss` (missing, blank or valid `reason`), `done`, `cancel`, a wrong actor or `task.cancelled`
- **THEN** missing or blank `reason` is `schema_invalid` and a failure-only actor is `not_allowed_actor` keeping the gate open; valid `discuss` appends a persistent note on the same open gate with no notification; `done` ends `done(done)`; `cancel` or `task.cancelled` ends `cancelled`

#### Scenario: Answers (step3: TestGateAnswers; core/task: TestGateResumeReentersTheQueueAtTheAnswersSeq)
- **WHEN** an answer names a closed gate, an unknown option or comes from another actor; a valid `resume` arrives
- **THEN** `gate_closed`, `unknown_option`, `not_allowed_actor`, each keeping its key; `queued` at the gate's stage

### Requirement: Rebase and retry
A failure gate whose run is a check stage's SHALL also offer `rebase_retry` (effect `rebase_resume`), and no other gate SHALL; its answer SHALL queue that stage like `retry`, the new run's `repos[0].checkout` naming the same commit and run with `rebase` and, as `diff_base`, the base of the task's oldest recorded output. `retry` SHALL still check the recorded tree.

#### Scenario: Offered on a check's gate (step3: TestRebaseRetryIsOfferedOnlyOnACheckRunsFailureGate, TestRebaseRetryQueuesTheCheckOnARebasingCheckout)
- **WHEN** a check's edge is exhausted or it cannot start; a research or implement run's gate opens; a check's gate is answered `rebase_retry`, later `retry`
- **THEN** every contract option in order; no `rebase_retry`, and answering it is `unknown_option` with the gate open; a check with `rebase` and the task's diff base; the recorded tree again

### Requirement: The rebased check
A rebasing check's Prepare SHALL put every commit its commit holds that the pin does not (a `base_branch`'s work included) on the main branch's pin as one commit whose parent is the pin, held by the run's out ref, and check it, recording it as the run's output and the result's `commit`; a change that does not apply SHALL end `rebase_conflict` before any container, opening a failure gate at once. The input commit, its output and out ref SHALL stay unchanged.

#### Scenario: Rebased on main (step3: TestRebasedCheckIsWhatTheTaskDelivers; step10: TestRebaseRetryChecksTheRecordedChangeOnCurrentMain)
- **WHEN** a check fails, main gets the fix, `retry` fails again and `rebase_retry` passes; a rebased check fails
- **THEN** one commit on main's head holding the fix and the change, the check's output under its out ref, the implement output unchanged, the delivery at that commit; implement continues from it

#### Scenario: Conflict (step3: TestRebaseConflictOpensAFailureGateAtOnce; step10: TestRebaseConflictFailsTheCheckBeforeAnyContainer)
- **WHEN** the task's change and main's edit the same lines
- **THEN** `failed(rebase_conflict)` with no container, result, output or out ref, and a failure gate at once offering `rebase_retry`; main and the implement output unchanged

### Requirement: Pause levels (INV-14, FR-76)
The `pause` switch SHALL be 0 (off), 1 (drain) or 2 (halt); while it is 1 nothing SHALL be claimed or admitted, waiting runs of running tasks included, and no run SHALL be stopped. Queued tasks and waiting runs SHALL show `paused` (`halted` at 2), and intake SHALL queue while paused unless a fresh key sets `reject_if_paused`. `faro drain on|off` SHALL set pause 1 or 0.

#### Scenario: Pause (step4: TestFR76PauseStopsClaims, TestFR23SwitchValueBounds)
- **WHEN** pause 1 commits; a waiting run is due; a fresh intake sets `reject_if_paused`; an earlier intake replays; pause 3 is set
- **THEN** no claim, a `paused` wait; not admitted, a `paused` wait; `409 paused`, nothing stored; the original `200`; refused

#### Scenario: Drain (step12: TestDrainLetsTheRunningRunEndAndStartsNothingNew, TestCLIDrainSetsAndClearsTheDrain)
- **WHEN** pause 1 commits with a run running; it ends; the writer restarts and schedules; pause 0 commits
- **THEN** no stop, health `draining` with 1 running run; its own outcome, its next stage waiting `paused`, 0 running; nothing claimed or admitted; both start

### Requirement: Emergency stop
While pause is 2 nothing SHALL be claimed, admitted or retried and no gate answer SHALL queue-progress beyond `queued`; in the transaction that sets it, each starting run, and each running interruptible one, SHALL get one `stop_job` with cause `halted` and `stop_grace_s`, end `stopped` with no failure, retry or gate, and its task SHALL be `queued` at that stage with its enqueue position; a running delivery is never cut off. Clearing SHALL start that stage as a fresh run.

#### Scenario: Halt (step12: TestHaltStopsTheRunningRunAndRequeuesItsStage, TestHaltSurvivesRestart)
- **WHEN** pause 2 commits with a run running; the writer restarts and schedules; pause 0 commits
- **THEN** one stop, `stopped/halted`, the task `queued` with a `halted` wait and nothing started, however often it schedules; the stop still owed after a restart; a fresh run (new session, no `previous_failure`, the owner's gate answer kept) whose first transient failure takes the first backoff step; open gates stay open, no timed default fires; a delivery reporting other than stopped keeps its outcome

### Requirement: Halt notification
An operator `switch.set` that moves the pause switch into or out of 2 SHALL queue one `halt` notification naming its actor and reason, through the switch notification path; a halt set again while on, pause 1 and other switches SHALL queue none.

#### Scenario: One message each way (step6: TestHaltOnAndOffNotifyOnce)
- **WHEN** the halt is set and cleared; pause 1 is set and cleared
- **THEN** two `halt` notifications naming the actor and reason; none

### Requirement: Account and cli switches
The kinds `account_off` (subject: a `routing.accounts` id) and `cli_off` (subject: a runner cli some account names) SHALL take 0 or 1 and a subject; the global kinds SHALL take none; each active row is per kind and subject, and an expiry SHALL restore only its own subject. `GET /v1/switches` SHALL list the rows not at their default, and `/v1/queue` SHALL carry the halt, the off clis and each account's `switched_off`.

#### Scenario: Subjects and reads (step4: TestSwitchSubjectsAndValues; step12: TestReadsShowTheOwnerSwitches)
- **WHEN** a subject is unknown, missing or given to a global kind; the switches are listed; the CLI shortcuts run; the screen is read
- **THEN** `422 schema_invalid` storing nothing; kind then subject order; one `POST` each, usage errors sending nothing; a `HALTED` banner and `off` account chips

### Requirement: Switch expiry (FR-84)
Every switch SHALL store actor, reason and optional `expires_at`; expiry SHALL revert to the default through `switch.set {cause: expired, expires_set_seq}`, applied only while that row is active and due, and notify; a replacement earlier than the active switch's creation SHALL be `invalid_transition`.

#### Scenario: R-11 stale expiry (step4: TestR11StaleSwitchExpiry, TestSwitchReplacementCannotPredateCreation)
- **WHEN** an expiry names a replaced row; a replacement predates the active switch; a slot override expires
- **THEN** `event.rejected(invalid_transition)`, the newer row stays; refused (the same timestamp succeeds); config slots return with one notification
- **AND** X-19 residual: after a clock rollback `core/ops` rejects an already-due expiry the queue proposes, loudly

### Requirement: Notifications (FR-68)
Gate openings, accepted alert changes, imported broker warnings, switch expiry, a task's end (`done` or `cancelled` with its recorded `notify_on_end` true) and the halt SHALL produce `send_notification` commands built by pure `notify.For` from the input's timestamp, id and the shared id cursor, one per configured sink whose templates take it, each naming its sink's target and no adapter; other operator switch writes, rejected inputs and no sink SHALL produce none.

#### Scenario: Notification inputs (step4: TestFR68NotificationInputs, TestFR68AlertLifecycle)
- **WHEN** each kind of input applies; an operator sets a switch; an input is rejected
- **THEN** one deterministic command each; none

#### Scenario: Sinks and task ends (step4: TestTaskEndNotifiesEachSinkThatTakesIt; step6: TestReplayedTaskEndNotifiesOnce)
- **WHEN** a task becomes `done` or `cancelled`, its `notify_on_end` true or false; a gate opens with an agent sink taking only `task_ended`; the end is replayed after a restart
- **THEN** one `task_ended` per sink about the state change, with its own notification id, or none; no row, the chat taking none; no further row and one send per sink

### Requirement: Chat digest and breakage alert
The chat sink SHALL take only the `digest`, the `no_runnable_account` alert's raise and clear, and `gate_opened` for gate kind `action` (no other gate or per-event notification). With `[notify.discord]` set, the writer SHALL record one `digest.composed` per local day once `digest_at` has passed in `timezone`, and SHALL raise `no_runnable_account` after `no_account_after_min` with every waiting run's accounts unusable.

#### Scenario: Action gate reaches chat while other gates stay off it (notify: TestActionGateReachesChatAndAgentWhileOtherGatesReachAgentOnly; step6: TestOwnerActionEndToEndOverV1)
- **WHEN** an `action`, `decision` or `failure` gate opens with chat and agent sinks configured
- **THEN** `action` notifies both chat and agent (with `--reason <note>` on `NeedsReason` options); `decision` and `failure` notify the agent sink alone

#### Scenario: Digest (step6: TestDigestReportsTheLast24Hours, TestDigestGoesOutOncePerDayAcrossRestarts)
- **WHEN** the slot passes, before and after restarts, on a missed day and in another zone; a bad slot or zone is configured
- **THEN** one post a day with the 24 hours' counts of every closed task by outcome, cost, the tasks past `stuck_after_h` counted from their stage's latest claim, and the accounts, or one quiet line; refused at load; a send lost between its receipt and its record repeats under X-54

#### Scenario: Breakage alert (step6: TestNoRunnableAccountPostsOnceWhenItStartsAndOnceWhenItClears, TestDiscordGetsNoPerEventPost)
- **WHEN** the only account is off while work waits, then comes back; nothing waits; any other alert, a halt and a task end occur
- **THEN** one post after the delay, counted from the switch, sign-in alert or quota observation so a restart keeps it, with an account off, signed out or inside a rejected quota window unusable, and one at the clear; none for the rest; the agent sink alone gets the others

### Requirement: Notification messages
`faro serve` SHALL send each sink's due `send_notification` rows one at a time in `seq` order through that sink's Notifier as one message of at most 2,000 characters mentioning no one: a gate's task title, stage, kind, question, options, default, failure class and source and `faro gate answer <gate-id> <option>` per option; an alert's kind, subject, severity and detail; a task end's title, seq, work type, outcome, delivery ref, failure class, cost, duration and `faro task show <task-id>`.

#### Scenario: Messages (step6: TestGateNotificationMessage; daemon: TestServeSendsChatAlertOnce; step12: TestRouteIncompatibleAlertsOnceAcrossAccountsUntilSuccess)
- **WHEN** a failure gate's notification is due, also with a 4,000-character question; an alert is raised, then cleared
- **THEN** one message and one `command.finished` with its reference; the question cut on a character, every answer kept; each state, the raise with its detail and the clear without

#### Scenario: Task-end message (step6: TestTaskEndedMessageReportsTheDelivery, TestTaskEndedAtAFailureGateNamesItsClass)
- **WHEN** a research task is delivered; a task blocked at a failure gate is cancelled by its answer
- **THEN** its title, work type, `delivered`, the delivery ref, the summed cost, the duration and the hint; `cancelled`, the gate, the failed run's class, no delivery and no cost

#### Scenario: Adapter (step6: TestNotifierAdapterPostsWithoutSecrets)
- **WHEN** the webhook answers 2xx, 400, 503 or too late
- **THEN** its message id; `rejected`; `unavailable`; `timeout`, never naming the webhook

### Requirement: Notification retries and rate limit
A failed send SHALL close its command `failed` and, unless the message was refused (`rejected`), queue it again for the same task after the `retry.transient_backoff_s` step of its failure count; a third failure in a row or a refusal SHALL raise `notification_failed` for the target, the next sent message clearing it; a template other than `gate_opened` SHALL wait `notify.per_kind_min_interval_s` after its last message sent to the same sink, and no sink's send SHALL wait on another's.

#### Scenario: Retry and alert (step6: TestNotificationFailureRetriesThenAlerts, TestRefusedNotificationIsNotRetried)
- **WHEN** sends fail three times, then succeed; a message is refused
- **THEN** retries after 60 s and 300 s, each with the task, the third failure alerts, the success clears; no retry, an alert at once

#### Scenario: Rate limit (step6: TestNotificationRateLimitPerKind, TestNotificationRateLimitWithinOnePass)
- **WHEN** a second alert falls due inside the interval, also in the same pass as the first; a gate opens meanwhile
- **THEN** it stays unclaimed until the interval passes; the gate is sent at once

#### Scenario: Independent sinks (step6: TestHungWebhookNeverHoldsTheChat, TestRefusedWebhookAlertsOnlyItsTarget)
- **WHEN** the agent webhook hangs while two alerts are due to both sinks; it refuses a message; an alert falls due for both sinks under a 600 s interval
- **THEN** the chat sends both before the webhook answers; the chat's row is done and only the agent's target alerts; both send it in one pass

### Requirement: Signed agent sink
`[notify.agent]` SHALL add a sink that posts, through a webhook at an http(s) URL naming a host, each notification it takes as `common.v1` `notification` JSON (with the task's `notify_ref`, absent when it has none), with `X-Webhook-Timestamp`, `X-Webhook-Signature-V2` (hex HMAC-SHA256 of `<timestamp>.<body>` keyed by its secret file's line) and `X-Request-ID` (the notification id); serve SHALL read the private secret file once at startup, never logging it, and refuse to start without it.

#### Scenario: Signed webhook (step6: TestWebhookSinkSignsEachPost, TestWebhookSinkRefusesAnUnsafeSecretFile)
- **WHEN** a notification is posted; the receiver answers 2xx, 400, 503 or too late; the secret file is group-readable, a symlink, empty or two lines; config names the chat's target, an unknown template or a URL with no host; serve runs with both sinks
- **THEN** a signature an independent HMAC verifies, the timestamp in unix seconds, and the notification id; ok, `rejected`, `unavailable`, `timeout`, never naming the secret; refused (the file must be `0600` and no symlink); refused; a cancelled task reaches the agent sink once and the chat none, and an unsafe secret stops serve and validate

#### Scenario: Webhook body (step6: TestWebhookNotificationCarriesTheTasksNotifyRef)
- **WHEN** two tasks end, one with a notify_ref and one without, and the signed sink posts each `task_ended`
- **THEN** the first body carries the ref byte for byte and the second has no `notify_ref` member

### Requirement: Sink ownership and send timing
Each `send_notification` row SHALL name its sink, `chat` or `agent`, which its retries keep; that sink, never the row's target, SHALL send it, and a row whose sink is no longer configured or no longer takes it SHALL close `failed(rejected)` unsent. Each sink SHALL take up rows queued while another sink's send is pending, never two sends of its own at once; a send's `command.finished`, its retry's due time and its template's interval SHALL count from the send's answer.

#### Scenario: Sink ownership (step4: TestSinksFollowTheConfiguredTemplates; step6: TestQueuedRetryStaysWithItsSink)
- **WHEN** a notification is built for both sinks and fails; the restarted config drops the agent sink, renames its target or renames the chat's; an alert is raised while the webhook hangs
- **THEN** each row and its retry name the sink; `failed(rejected)`, never the chat, the webhook, the chat; the chat sends it at once, the webhook after its first answer; a chat row the chat no longer takes, or a digest a newer one replaced, closes `failed(rejected)` unsent

#### Scenario: Slow sends (step6: TestSlowFailedSendBacksOffFromItsAnswer, TestSlowSentAlertStartsItsIntervalWhenItEnds)
- **WHEN** a send fails 90 s after it began; an alert's send takes 300 s under a 600 s interval
- **THEN** its retry falls due 60 s after the answer; the next alert waits 600 s from the answer

### Requirement: Signing an account in
`POST /v1/quota/{account}/signed-in` (control; `faro account signed-in <id>`) SHALL append `alert.cleared` for the account's open `account_signed_out` alert by the caller's actor under the request's idempotency key, so the account rejoins routing; an unconfigured account SHALL be `404 not_found`, one not signed out `409 invalid_transition`, a body with any other member `422 schema_invalid`, and nothing refused SHALL clear an alert.

#### Scenario: Signed in (step12: TestSignedInWriteRefusals, TestCLIQuotaAndSignedIn)
- **WHEN** the write comes without a token or control, for an unknown account, one signed in, without a key or with free text; then twice under one key, once for another account and under a new key; the CLI signs in, reads the quota and is misused
- **THEN** 401, 403, 404, 409, 422, no alert cleared; one `alert.cleared`, replayed, `idempotency_conflict`, `invalid_transition`; one POST, `faro quota` prints the read, usage errors send nothing
