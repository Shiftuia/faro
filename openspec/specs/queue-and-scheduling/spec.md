# queue-and-scheduling

## Purpose
How the writer picks the next claim or admission from one snapshot: order, slots, routes, the repo lease, waits, deadlines.

## Requirements

### Requirement: Priority, FIFO and aging (FR-22)
Claims and waiting agent runs SHALL compete in one order, priority class (`p1`, `p2`, `p3`) then FIFO by `enqueue_seq`, with aging raising a waiter one class per `aging_s`, never into `p1`.

#### Scenario: Order (step4: TestFR22PriorityFIFOAndAging, TestFR22QueuedClaimOrder)
- **WHEN** tasks of several classes and ages wait beside a waiting agent run
- **THEN** the effective class decides, then the writer's enqueue seq; aging stops at `p2`

### Requirement: Agent slots (FR-23)
No claim or agent admission SHALL make active agent runs exceed effective `agent_slots` (the switch, `null` = config); a limit at or below use SHALL block new agent work while active runs drain, and a stage without an `agent` sub-object SHALL take no slot and continue even at `0`.

#### Scenario: Slots drain down (step4: TestFR23AgentSlotsDrainDown, TestFR23RandomSlotSequences)
- **WHEN** a slot override falls below use; random override sequences run; a value outside its bounds is set
- **THEN** an `agent_slots` wait while deliveries go on; never above the limit; refused

### Requirement: No preemption
No switch, limit or decision SHALL stop an active run except the halt (pause 2, INV-14); each other SHALL only withhold new claims or admissions, and an account or cli switched off never stops a run already on it.

#### Scenario: Limits never stop runs (step4: TestFR76PauseStopsClaims, TestFR23AgentSlotsDrainDown)
- **WHEN** pause or a slot cut commits while runs are active
- **THEN** the runs continue and only new work waits

### Requirement: Switched-off accounts
The router SHALL treat an account switched off (`account_off`, or `cli_off` on its cli) or signed out (its `account_signed_out` alert open) as unavailable and fall through to the next account of the candidate, then the next candidate; with none left and none full the run SHALL wait `account_off` or `account_signed_out`, naming those accounts in candidate then config order, a retry pinned to an off account waiting the same instead of failing evaluation.

#### Scenario: Fall through (step4: TestAccountAndCLISwitchesFallThroughTheCandidates, TestPinnedRetryOnAnOffAccountWaits; step12: TestAccountOffLeavesItsRunningRunAlone)
- **WHEN** accounts or a cli are switched off, then on; every usable account is off; the one usable account is only full; a pinned retry's account is off
- **THEN** the next available route; `account_off` naming them; `account_busy`; `account_off` naming the account; the running run untouched

#### Scenario: Around a signed-out account (step12: TestAuthFailureSignsTheAccountOut, TestSignedOutAccountWaitsUntilSignedIn)
- **WHEN** the first codex account is signed out, then the second; the only account is signed out; it is signed in
- **THEN** new work routes to the second codex account, then the subscription account, and to the first again once signed in; it waits `account_signed_out` naming the account, never `account_off`; it is admitted

### Requirement: Check placement
Every pass SHALL place each waiting check run on the first executor with room for its whole need, in `check_executors` order: the host, whose room is what the broker says a request made now would find, or a placeable node, whose room is its totals less the checks faro holds there. A check with no such executor SHALL stay waiting in faro, asking the broker for nothing and holding back no other run, and be placed anew on every pass; an admission always names its placement.

#### Scenario: The first executor with room (step4: TestACheckStartsOnTheFirstExecutorWithRoom, TestAWaitingCheckTakesWhicheverExecutorFreesFirst, TestAWaitingCheckHoldsBackNoOtherRun, TestWaitingChecksAreServedInQueueOrder, TestAHaltStillHoldsACheckBackFirst)
- **WHEN** the host and nodes fit, fill, free, go unhealthy or are too small, with and without nodes or a configured order; the host's room is unknown; later runs fit where the check does not; a halt is on
- **THEN** the first in order that fits, else `check_capacity` naming the checks that hold executors, or `broker_unavailable` while the host's room is unknown; whichever frees first takes the waiting check; the later run starts; the halt holds the check first

#### Scenario: Slots follow tokens (step4: TestANodesSlotsFollowItsTokens, TestTheHostTakesOneUnansweredCheckAtATime, TestZeroCPUTokenCheckUsesNoTokensAndDoesNotBlockTokens, TestZeroCPUTokenCheckAddsZeroNodeTokensUsed)
- **WHEN** several checks fit one node; the broker has not answered yet for a check on the host; a check needs 0 `cpu_tokens`
- **THEN** the node takes as many as its totals hold; the host takes no other check until the answer; the zero-token check takes no tokens and blocks none

### Requirement: Repo lease (FR-25)
At most one run per repo SHALL hold its repo lease, taken by a run of any kind whose stage declares a `repo_lease` (the task's primary repo, or a configured one) and fenced by the admitting envelope `seq`; an admit SHALL carry that lease exactly when declared and a route exactly when the stage has an agent, and a result for a non-holder or older attempt SHALL be rejected.

#### Scenario: One holder (step4: TestFR25RepoLease; core/task: TestAdmissionChecksTheStagesRouteAndRepoLease)
- **WHEN** two deliveries target one repo; a deliver admit carries a route or another repo
- **THEN** the second shows `repo_lease` until the first ends; `invalid_transition`

#### Scenario: A lease on an agent stage (step4: TestFR25ExecuteStageWaitsForItsDeclaredLease; step3: TestExecuteStageHoldsItsDeclaredRepoLease)
- **WHEN** an execute stage declares a `task_primary` lease while another run holds that repo; it is admitted without the lease, or with it
- **THEN** it shows `repo_lease` naming the holder until that run ends; `invalid_transition`; the run and its job carry the admitting `seq` as fencing token, and its end frees the repo

### Requirement: Typed waits (FR-26)
Every queued task and active run SHALL expose typed waits (the contracts' wait kinds) from one snapshot by the same `queue.Evaluate` that schedules.

#### Scenario: One evaluator (step12: TestQueueAgreesWithTaskDetail, TestQueueContentionWaits)
- **WHEN** queue and task detail are read for contended work
- **THEN** the same waits; an unanswered request shows `broker_unavailable`, a waiting reservation `broker_waiting`
- **AND** `broker_waiting` carries the adapter's opaque live sample only while it names the run's current reservation, else null, never stored columns (TestBrokerWaitMatchesReservation)

### Requirement: Wait splits from durable rows (FR-91)
`task.claimed` and `stage_run.admitted` SHALL record `waited_s` split into `paused_s`, `retry_backoff_s` and `contention_s` from durable rows only: a claim counts its overlap with past pause rows, an admission zero pause, and broker wait comes from the settled observation.

#### Scenario: Attribution (step4: TestFR91DurablePauseAttribution, TestR10RetryDeadlineWithFreeAccount)
- **WHEN** a claim waited through a past pause; an admission waited out a backoff behind a busy account
- **THEN** the overlap counts for the claim only; the full backoff and contention split is recorded

### Requirement: Deterministic decisions (FR-27)
The same snapshot SHALL give the same decision and waits whatever the map insertion order, and derived ids SHALL follow INV-6.

#### Scenario: Replay (step4: TestFR27DeterministicReplay, TestFR27GateNotificationReplay)
- **WHEN** one snapshot is evaluated with shuffled maps; a gate notification is replayed
- **THEN** identical decisions, waits, ids and bytes

### Requirement: Routing table (FR-31)
Routing `(work_type × stage × tier) → ordered candidates` SHALL resolve by most specific match, needing a `*/*/*` fallback and an enabled account per candidate CLI, an unknown selector, duplicate triple or tie failing load and evaluation; an unpinned execute run SHALL use its role's default model, else the first eligible candidate.

#### Scenario: Routes (step4: TestFR31ExecuteRoute, TestFR31AmbiguousRoutingRows)
- **WHEN** rows overlap, tie or lack a fallback; an execute run is admitted
- **THEN** load and evaluation fail; the most specific row and the role's model decide

### Requirement: Stored route and busy accounts (FR-34)
The resolved `(cli, model, effort, account_id)` SHALL be stored on the run with `effort` resolved against the model catalog (`none` when unsupported), and a full account SHALL block only its own waiters (`account_busy`).

#### Scenario: Account concurrency (step4: TestFR34PinnedAccountConcurrency, TestX16DisabledAndMissingRetryPin)
- **WHEN** a pinned account is full; a retry pin names a missing or disabled account
- **THEN** that waiter shows `account_busy` while others proceed; refused, even with a spare for the same CLI
- **AND** X-16 residual: `core/task` given an unknown `route.account_id` directly emits an empty `token_file`

### Requirement: One decision per transaction
Each scheduling iteration SHALL be one `BEGIN IMMEDIATE` transaction that samples `now`, reads a fresh snapshot and applies one decision through its aggregate, carrying nothing across transactions; a decision the aggregate rejects SHALL roll back and stop `Run` rather than spin.

#### Scenario: Writer reservation (step6: TestOneTransactionPerDecision, TestIntakeBeforeSchedulerReservation)
- **WHEN** a claim, admission or idle evaluation races intake, a cancel or a slot cut in either commit order
- **THEN** each decision sees only facts committed before its own reservation

### Requirement: Deadlines on their owners (FR-105)
Deadlines SHALL live on `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after` and `outbox.not_before`, with no timer table; the writer SHALL drain due work to a fixed point, then sleep until the earliest deadline strictly after `now`, woken at once by any committed input.

#### Scenario: R-10 elapsed retry behind a busy account (step4: TestR10ElapsedRetryBehindBusyAccount; step6: TestElapsedRetrySleepsUntilGate)
- **WHEN** a retry's `retry_after` passed behind a busy account and a gate deadline lies later; an input commits while idle
- **THEN** no decision at the retry deadline, the engine sleeps until the gate and closes it while the retry keeps `retry_after`; it wakes at the same virtual instant

### Requirement: A candidate above the task's data-use ceiling is skipped
Routing SHALL skip a candidate whose `data_use` is above the task's `model_data_use` ceiling (`none` < `retains` < `trains`; no ceiling allows only candidates without `data_use`), at admission and at the limit failover alike, and SHALL record the skipped candidates in order on `stage_run.admitted`; a pinned retry SHALL not be filtered again.

#### Scenario: Ceilings (opencode: TestCandidatesWithinEnforcesDataUseOrder, TestRepoDataUseCeilingControlsRoutingAndRecordsSkips)
- **WHEN** a row lists candidates of every term and a paid one, for tasks with no ceiling, `none` and `trains`
- **THEN** only the paid one, the `none` ones and the paid, then all are walked, and the skipped ones are recorded

### Requirement: A limit without a stated reset takes the account's window
A limit failure that states no `resets_at` SHALL take `limit_reset_after_min` of its account from the run's end, when the account declares one, as the retry's wait and as the rejected `limit` window's reset; the event SHALL keep what the CLI said.

#### Scenario: A default window (opencode: TestOpencodeLimitWithoutResetSetsDefaultWindowAndFailsOverWithPartial, TestOpencodeLimitWithoutResetRetriesAtDefaultWindowWhenNoFallbackRemains)
- **WHEN** an opencode limit states no reset, with a paid candidate left, then with none left
- **THEN** the account is blocked in the quota read until the end plus the window, the stage moves to the paid candidate from its partial commit, or waits until that time

### Requirement: A model request narrows routing and is never swapped
For a stage that takes it, a task's model request SHALL replace the role default and narrow the routing table's candidates to those resolving to the model through the catalog with an enabled account, the matched row's first, a requested effort replacing the candidate's and dropping a `(cli, model)` that does not take it, nothing else tried at admission or failover; such a run SHALL name the model in its account waits and wait `model_unroutable`, never fail, when no enabled account serves it.

#### Scenario: Admission picks the model's candidates (modelrequest: TestARequestedModelRunsOnTheCandidateServingIt, TestARequestReachesOtherRowsAndSetsTheEffort)
- **WHEN** tasks request Gemini, Sonnet at `max` effort and Gemini under a role with a Haiku default, and one requests nothing
- **THEN** each runs on the CLI's spelling of its model, the effort of the request when given, and reports `requested_model`; the unrequested task routes as before with no `requested_model`

#### Scenario: A limit stays inside the model (modelrequest: TestALimitFailsOverOnlyInsideTheRequestedModel)
- **WHEN** the run's account hits a limit, with a second account of the model configured, and with none
- **THEN** the retry runs on the second at once; with none it waits for the reset on its pinned route, though another model's account is free

#### Scenario: Waits (modelrequest: TestABusyAccountIsAWaitForTheModelNeverASwap, TestAModelLostOnReloadWaitsUntilItIsRoutable)
- **WHEN** the model's only account is busy, switched off, or disabled by a reload after intake
- **THEN** the task waits `account_busy`, `account_off` or `model_unroutable` naming the model, other work goes on and the task runs once the account is free, on or enabled again

#### Scenario: Effort support narrows candidates and records the effort used (modelrequest: TestModelRequestRefusesUnsupportedEffortAndRoutesSupportedCandidate, TestRouteResolutionOmitsUnsupportedEffortAndRecordsEffortUsed)
- **WHEN** a model request pins an effort only one CLI supports or none supports, or a role default names an unsupported effort for its `(cli, model)`
- **THEN** intake refuses when no enabled candidate supports the requested effort, picks the supporting CLI when one does, and admission resolves an unsupported effort to `none` on the stored route and start job

### Requirement: Per-repo landing queue
Each repo SHALL run at most one landing batch at a time, ordered by `created_seq` (split halves before unbatched runs, never priority). When idle with the repo lease, the scheduler SHALL admit the carrier with up to `[[repos]].landing_batch_max` (default 5, reloadable) runs in `stage_run.admitted.batch`; batch riders SHALL wait `landing` naming the carrier in `holders`, queued runs SHALL carry 1-based `position`, and if the carrier leaves the next active member SHALL carry.

#### Scenario: Batch formation, order and per-repo isolation (step4: TestLandingBatchFormsAtConfigCapDefaultAndCustom, TestLandingQueueOrdersByCreatedSeqNotPriority, TestLandingBatchWaitsForRepoLeaseAndFormsWholeBatchOnceFree, TestLandingQueuesAreIndependentPerRepo)
- **WHEN** waiting integrate runs exceed the cap, differ in priority, wait on a repo lease, or span two repos
- **THEN** up to `landing_batch_max` join one batch in `created_seq` order once the lease is free, excess runs carry 1-based `landing` positions, and another repo proceeds independently

#### Scenario: Split halves, carrier failover and live cap reload (step12: TestSplitHalfPrecedesUnbatchedQueueAndCarrierFailover, TestLandingBatchMaxReloadsLiveWithoutRestart)
- **WHEN** a split half waits beside an unbatched ready run; a batch's carrier is cancelled; `landing_batch_max` changes on reload
- **THEN** the split half precedes the unbatched run; the next active member carries the batch; the new cap applies without restart
