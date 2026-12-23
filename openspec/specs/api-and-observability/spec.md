# api-and-observability

## Purpose
The `/v1` write and read API and its callers, the CLI, health, alerts, insights and logs.

## Requirements

### Requirement: Node health and `GET /v1/nodes`
Faro SHALL probe every configured node every minute through its Prober port: a node takes a check only while its probe reached it, its container runtime answered and its home had `limits.node_min_free_disk_mib` free; a failed check start keeps it out for 5 minutes unless a probe follows. `GET /v1/nodes` (no query) SHALL list each node's status, reason, totals, tokens used, running checks and probe facts; 30 minutes unhealthy SHALL raise `node_unhealthy` until a good probe.

#### Scenario: Health and read (step4: TestAProbeDecidesANodesHealth, TestAStartFailureMarksANodeUnhealthyUntilAProbeOrFiveMinutes, TestANodeUnhealthyForThirtyMinutesIsOverdue; step12: TestNodesReadShowsEachNodesHealthCapacityAndProbeFacts, TestCLINodesPrintsTheNodesRead)
- **WHEN** probes answer, fail or stop; a check start fails; the read and `faro nodes` run
- **THEN** ok or unhealthy with its reason; skipped 5 minutes or until a probe; the shape of the read, printed unchanged

### Requirement: Validated intake (FR-1, FR-2)
`faro task create`, `faro task submit` and `POST /v1/tasks` SHALL validate a `task-spec.v1` by one path, a spec failing the schema or the declaration's intake rules (a repo's `base_branch` only on the primary repo of a type with an `rw-main` stage) getting typed `422` errors and an unknown `rerun_of_task_id` `404 unknown_task`, storing nothing and consuming no key; the CLI SHALL write only through this API on the Unix socket.

#### Scenario: Intake (step6: TestFreshIntakeValidation, TestDeclarationIntakeRules)
- **WHEN** a spec breaks the schema or an intake rule, a `base_branch` included; the CLI submits with `FARO_URL` set
- **THEN** `422`, the key unused; the write goes over the Unix socket

#### Scenario: Rerun link (step6: TestRerunLinksItsEarlierTask)
- **WHEN** a rerun names a known or an unknown task; a spec names `parent_task_id` or `escalation`
- **THEN** the link in task detail, else `404 unknown_task`; `422 schema_invalid`, nothing stored

### Requirement: One idempotency namespace (INV-11, FR-3)
One `(actor, idempotency_key)` namespace SHALL span the four writes, resolved in the write transaction before admission rules: intake compares `submit_sha256` (RFC 8785 of the caller's request), other writes their caller-supplied identity; a match SHALL return the original outcome, a different request `409 idempotency_conflict`.

#### Scenario: Replay matrix (step6: TestUnifiedWriteReplay, TestGateAndSwitchReplayIdentity)
- **WHEN** each write replays after success and after a domain rejection; a key is reused on another endpoint; a cancel fails mid-transaction
- **THEN** `200` or the mapped error again, unaffected by a later pause; `409`; all rolled back, key free
- **AND** X-20 residual: a task under the 1 MiB caller limit that serializes larger fails on replay and scheduling

### Requirement: Rejection mapping
Domain rejections SHALL map to the codes and statuses the `api-write.v1` `error` lists, `idempotency_conflict` → `409`; a replayed rejection SHALL never be `200`.

#### Scenario: Mapped errors (step6: TestRejectedWriteReplay, TestGateDomainErrorsKeepTheirKeys)
- **WHEN** each rejection occurs and is replayed
- **THEN** its status and code, the key consumed; a body failing its schema is `422` before the engine, no key used

### Requirement: Callers and permissions
A same-UID Unix peer without `Authorization` SHALL act as the configured owner with every permission; a header SHALL be exactly one valid bearer, another UID SHALL get 403, each write SHALL need its permission (intake `submit`, answers `answer_gates`, switches `control`, cancel `control` or `submit` for the caller's own task), the socket SHALL be `0600` in a private directory, and loopback TCP SHALL take bearer clients alone.

#### Scenario: Listeners (faro: TestUnixSocketRefusesAForeignPeer; daemon: TestServeRejectsEmptyAndRepeatedAuthorization)
- **WHEN** another UID, a forged or repeated header, a bearer without the permission, or a wildcard TCP bind arrives
- **THEN** 403; refused; 403; startup refuses

#### Scenario: A client cancels its own task (agentrun: TestCancelEndsAQueuedOrRunningAgentRun)
- **WHEN** a client with `submit` alone cancels its own task, then another client's
- **THEN** `200`; `403 forbidden`, the other task unchanged

### Requirement: Reads and paging (FR-74)
The versioned `/v1` API SHALL serve seven read routes (tasks, a task, a stage run, the queue with every configured account, events `since=`, insights, health), each answer schema-valid and keyset-paged on writer `seq`; a malformed, unknown or repeated query parameter or bad bound SHALL be `422 schema_invalid`, an unknown id `404`.

#### Scenario: Read routes (step12: TestReadAuthAndSchemas, TestTaskListKeyset)
- **WHEN** each route is read with and without a `read` bearer; pages are walked while tasks arrive; a query is malformed
- **THEN** 401, 403 or a valid answer, health needing no credential; no gap or repeat; `422`

#### Scenario: A run's partial (step12: TestLimitEndStoresItsPartialApartFromTheOutput, TestLimitEndWithoutAPartialRecordsNone)
- **WHEN** a run ends `limit` with a `partial_output`; another without
- **THEN** a task's detail and `/v1/stage-runs/{id}` serve it on the first, apart from `output`, and none on the other

#### Scenario: Accounts (step12: TestQueueAccounts, TestEndedRunWindowsReachTheQueue, TestHugeExponentCost)
- **WHEN** accounts ran inside and outside the last 24 h and 7 d and reported windows or none
- **THEN** config order, holders, usage per window, the latest reported windows
- **AND** residual: an unwritable account sum refuses the queue

### Requirement: Read-answer budget
A read answer SHALL be at most 64 MiB (`decode.MaxReadAnswerBytes`), one constant for server and client: an events page SHALL end early where the next event would not fit, the reader continuing from `last_seq`, and the read client SHALL follow no redirect.

#### Scenario: Large pages (step12: TestEventsPageLimits, TestCLIAcceptsLargeEventsPage)
- **WHEN** events exceed one budget; the server redirects
- **THEN** the page ends early and paging continues; the CLI refuses
- **AND** residual: other answers are built whole before the cap applies

### Requirement: Timeline from events (FR-71)
A task's stage timeline (states, run time, wait time per run) SHALL be computed from events only.

A timeline row's `running_s` SHALL be the run's real time: `started_at` to the detail's `computed_at` while it is live; its stored value, the sum of its invocations, when it had an invocation or never started; otherwise, for a check or a run that failed before its agent started, `started_at` to `ended_at`. The totals and every summary SHALL sum the same rows.

#### Scenario: Timeline (step12: TestTotalsRunningOnce)
- **WHEN** a task with several runs and invocations is read
- **THEN** each run's timeline row and the totals agree

#### Scenario: Real running time (step12: TestTaskReadReportsRealRunningTime)
- **WHEN** a check ended 161 s after it started; a run failed after 45 s with no invocation; a run is live; one never started
- **THEN** 161 s, 45 s, the time to `computed_at`, 0; the totals and the list summary add up the same

### Requirement: Exact totals (FR-72)
Tokens and `cost_usd` SHALL be summed exactly in Go per run, stage, task and insight (all NULL → null, NULL beside a number adds nothing, partial stays `partial: true`, `running_s` once per run), the adder bounding the exponent before expanding digits and failing `internal` past 32 characters.

#### Scenario: X-18 sums (step12: TestExactDecimalSums, TestCostNullAndPartial)
- **WHEN** costs in any notation, nulls, partial usage and a 32-character huge exponent are summed
- **THEN** exact sums; null; partial kept; the read ends at once within an allocation budget

### Requirement: Insights (FR-73)
`GET /v1/insights/{usage,time,failure_rate,models}` SHALL answer over a closed `from`/`to` window compared as instants: usage by work type and stage or any other dimension, time with nearest-rank p50 and p90 and settled broker wait, each claim or admit decision counted once, failure rate per stage kind and class, and models per resolved model, stage and task tier; `cost` no longer exists.

#### Scenario: Insight queries (step12: TestInsightTimePercentileRanks, TestInsightFailureRate, TestInsightModels)
- **WHEN** each insight is read; bounds are missing or reversed; another name or `cost` is asked
- **THEN** the defined figures; `422 schema_invalid`; `404 not_found`

#### Scenario: Model statistics (step12: TestInsightModels, TestCLIInsightsModels)
- **WHEN** models is read over the agent runs that ended in the window
- **THEN** each row has the runs, `first_attempts`, `first_pass` (attempt-1 runs that succeeded with no later attempt of that stage), `landed` (succeeded runs that are the stage's last attempt on a task now `done`), `rounds_to_land` (those runs' attempts summed), exact usage and run time p50 and p90; a run with no CLI is not counted
- **AND** residual: `first_pass` is read now and MAY flip while a task is open

### Requirement: Health (FR-80)
`GET /v1/health` SHALL answer the `api-read.v1` `health` document: red for a failed schema check or a bad broker, yellow for an open alert, else green; it SHALL carry `config`, the digest of the configuration in force and the outcome of the last read of the config file, `switches.draining` (pause is 1) and `running_runs` (runs starting, running or stopping); a missing host fact SHALL be `internal`.

#### Scenario: Health report (step12: TestHealthIdleDatabase, TestHealthAlertsStatusAndWarnings)
- **WHEN** health is read idle, with an open alert, with broker warnings, without a host fact
- **THEN** green; yellow; warnings never colour it; `internal`

#### Scenario: Backlog (daemon: TestServeReportsFailingNotifications)
- **WHEN** every send fails
- **THEN** the backlog, its last error and an alert; the webhook in no log, event or answer

### Requirement: Alerts (FR-81)
Health degradations SHALL raise and clear typed alerts through `notify`, open alerts unique by `(kind, subject)` and cleared only by an open alert id; broker outage and contract alerts take the run id as subject, a history regression's `broker_contract` the host id.

#### Scenario: Alert lifecycle (step4: TestFR68AlertLifecycle; boundary: TestAlertAndEventKinds)
- **WHEN** an alert is raised twice; cleared by a closed id; kinds are inspected
- **THEN** one open alert; refused; kinds speak port words only

### Requirement: CLI and logs (FR-90)
One command table SHALL drive the CLI's dispatch and help, only `faro serve` starting the daemon, reads going to `FARO_URL` with `FARO_TOKEN` when set, else the socket; logs SHALL be JSON lines on stderr with `ts`, `level`, a fixed `msg` code and the `seq`, `task_id`, `stage_run_id` or `command_id` they concern.

#### Scenario: CLI (daemon: TestCLIHelpDoesNotStartDaemon, TestServeTypesEarlyConfigRefusals)
- **WHEN** bare `faro` runs; startup refuses its config; the server errs
- **THEN** help, no daemon; a typed `msg` code; the code on stderr, status 1, no token leaked; a usage error sends nothing, status 2

### Requirement: Previews are listed and refused
Health SHALL list each work type of the latest `config.applied` by name with its version, status and gaps, a preview never colouring it, and the UI screen SHALL show each preview with its gaps. Intake SHALL refuse a task naming a preview or its alias with `409 work_type_preview`, one detail per gap in the declaration's order, storing nothing and consuming no key.

#### Scenario: Preview visible, never run (daemon: TestServeListsAPreviewAndRefusesItsTasks)
- **WHEN** the shipped research and `dev.repo-lite` are applied; a valid `dev.repo-lite` task is submitted twice with one key
- **THEN** health is green and lists both, the UI shows the preview's gaps; both answers are `409 work_type_preview` with the four gaps, and no task exists

### Requirement: Task pipeline in reads
Every task summary (`/v1/tasks` items and `/v1/queue` tasks) and every task detail SHALL carry `pipeline`: one node per stage of the task's pinned work type in graph order (breadth-first from `entry`, each stage's edges in declaration order, each stage once), naming the stage's kind, its latest attempt's state and number (null and 0 while it has no run) and the class of its latest failed attempt (null when none failed).

#### Scenario: Graph order (step12: TestTaskListCarriesPipelineInGraphOrder)
- **WHEN** a work type lists its stages out of graph order; a graph branches, loops back and holds a stage no edge reaches
- **THEN** each summary's and detail's nodes follow `entry` and the edges, each with its declared kind; each stage once, an unreached one after the rest in declaration order

#### Scenario: Node per stage (step12: TestPipelineNodeIsLatestAttemptWithLastFailure, TestUnrunStagesAreNullAttemptZero, TestQueuedSummaryHasPipeline)
- **WHEN** a stage failed twice and waits to retry, failed then succeeded, or never ran; a task is queued
- **THEN** the latest attempt's state and number, with the latest failure's class kept after a success; null, 0 and null; the queue's summary equals the list's

### Requirement: Summaries without a detail read
A task summary SHALL carry `closed_at`, its outcome's `delivery_ref`, a `running_s` and `usage` equal to its detail's totals (FR-72), and an open gate's `question`, `opened_at`, `deadline` and `stage` (the stage of the run it names, null without one). A list whose usage sum cannot be written SHALL be refused `internal`, as the queue is.

#### Scenario: Summary equals detail (step12: TestSummaryTotalsEqualDetailTotals, TestSummaryCarriesClosedAtAndDeliveryRef, TestOpenGateCarriesStageQuestionAndOpenedAt, TestHugeExponentCost)
- **WHEN** tasks report exact, null, partial and no costs; end delivered or cancelled; block on a gate naming a run or none; one sum is unwritable
- **THEN** usage and run time equal the detail's totals; closed time and delivery ref, else null; the gate's text, times and stage, else null; the list is refused `internal`

### Requirement: List reads in constant queries
`/v1/tasks` and `/v1/queue` SHALL read their task summaries in a number of store queries that grows neither with the tasks they list nor with their distinct pinned declarations: the runs, usage, gates and pinned declarations of every listed task are read together, and a task list reads no result schema. A page SHALL be built from its own rows only; the row past the limit only sets the cursor.

#### Scenario: No query per task (step12: TestListReadQueryCountIsConstant, TestReadAnswersValidateAgainstApiRead)
- **WHEN** both lists are read over a few tasks of two pins and over 40 more, each on its own revision, in every state; each answer is decoded
- **THEN** the same number of store queries, none of them a task list's read of a result schema; every answer is valid `api-read.v1`
- **AND** residual: the queue still loads each task that owns an active run on its own

#### Scenario: Page from its own rows (step12: TestTaskPageNeverReadsBeyondItsLimit)
- **WHEN** the task just past a page's limit has a usage sum no 32-character literal can write, or pins a declaration under a retired work-type contract
- **THEN** the page reads with its own tasks and its cursor; the page holding the unwritable sum is refused `internal`

### Requirement: Read-only UI with one script
The `/ui/` pages SHALL be HTML built only from strictly decoded in-process `/v1` reads under the caller's `Authorization` (ADR 0022), with relative links, no form, button or write, no inline script, `on*` or `style` attribute, `static/faro.js` as their only script and a CSP allowing script and fetch from `self` only; a failed read SHALL show its error in the blocks it feeds, never empty rows or a zero cost.

#### Scenario: Pages (step12: TestUITaskPage, TestUITaskTitlesAreLinkText, TestUIRefusesCallersWithoutRead, TestUIFragmentRefusesCallersWithoutRead, TestUILinksResolveUnderAPrefix, TestUIBlockErrors, TestUITaskPageReadErrors; daemon: TestServeUIAuth; ui: TestUIUnknownPathIsNotFound)
- **WHEN** a task page; a page or fragment without a read bearer; links, fragments and the script under a stripped prefix; any read fails; the task page's own read fails; an unknown `/ui/` path; a write method
- **THEN** its header, pipeline, open gate with `faro gate answer` lines, last failed check log, run history and waits, links titled by task; 401 or 403; all 200; errors only in the blocks a read feeds; its live region still names that task's fragment; 404 with no read; 405 at the daemon's mount
- **AND** residual: an unknown wait kind fails its whole read (INV-3)

#### Scenario: One script (step12: TestUIOnlyScriptIsFaroJS, TestUICSPAllowsSelfScriptAndConnectOnly; ui: TestUIServesStylesheet)
- **WHEN** any UI answer, a 404 or 405 included; agent text holding markup; the stylesheet
- **THEN** CSP `default-src 'none'; style-src 'self'; img-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'self'; form-action 'none'; base-uri 'none'` with `nosniff` and `no-store`; a page's one script is `static/faro.js`; the text escaped; every circle state, the account rows and reduced motion styled

#### Scenario: Header (step12: TestUIHealthIsOneHeaderLine, TestUIAsOfIsTheHealthChecksClockTime, TestUIMoneyIsDollarsWithCents; ui: TestUIMoneyHasOneNullableProducer)
- **WHEN** the screen shows health, open alerts and costs; the queue read fails; an account's 24 h invocations reported no cost or a zero one
- **THEN** a status dot, `N of M agent slots busy` (`M agent slots` without the queue), the revision and "as of" muted, "paused" only while paused, the broker only when not ok, alerts as kind and subject; "as of" the health check's clock time in a `<time>` the browser localizes; `$` with two decimals from one producer of a nullable decimal; the spend count "—" and an account's row showing no spend

### Requirement: Owner screen
The `/ui/` screen SHALL show a header, counts by state, Now (running and blocked tasks, gated first, each with its stage circles, one status phrase, route and cost), Queue (queued tasks in scheduling order, how long each waited, first wait) and Recent (closed tasks newest closed first, at most 20), each block headed and each task in one block only, from a fixed set of list reads and never a per-task read; an unknown cost SHALL read "—". Task tables SHALL lead with a `#<seq>` link.

#### Scenario: Blocks (step12: TestUINowShowsRunningRetryingStartingAndGated, TestUIQueueShowsPositionAndFirstWait, TestUIRecentShowsOutcomeRefDurationCost, TestUITaskShownInOneBlockOnly, TestUICountsByState)
- **WHEN** tasks run, retry, start, wait on a gate, queue, end and are cancelled; a check or delivery runs; one task is answered by two reads
- **THEN** each shows in its block with its phrase, first wait and every wait in the title; a lane keeps the task's total cost unless an agent run is active; Recent newest closed first with the ref split at `@`; the task only in its first block of Now, Queue, Recent; counts match, agent runs counting only execute runs that are not waiting, as the scheduler does
- **AND** residual: Recent and the failed count see only the 20 latest-submitted done and the 20 latest-submitted cancelled tasks, so a long-open task that closes after 20 later ones, or a 21st failure in a day, is missing until a closed-order read exists

#### Scenario: Task number and title (step12: TestUITaskTablesLeadWithTheSeq, TestUITaskTitleColumnIsAboutFortyPercentNarrower, TestUITablesFitTheScreen)
- **WHEN** the screen lists tasks at a 1280 px viewport in HQ and at the 1600 px HQ iframe
- **THEN** Now, Queue, Backlog and Recent lead with `#<seq>`, linked and sorted as a number, wide enough for five digits; the title column is about 40% narrower (45% to 75% of its former width), ends in an ellipsis and its cell carries the full title

#### Scenario: Constant reads (step12: TestUIScreenReadCountIsConstant, TestUINullCostIsDashNotZero)
- **WHEN** the screen renders over 0 and over 40 tasks; a task or run's cost is null
- **THEN** the same six reads, none of `/v1/tasks/{id}`; "—" in Now, Recent and the task page, never `$0.00`

### Requirement: Task page
`/ui/tasks/{id}` SHALL show, from its one task read, a header with the delivery, the pipeline as the screen's circles, the open gate with a copyable `faro gate answer` line per option, the newest failed check's log tail and a sortable run history with one verdict and a real duration per run; times SHALL read as short local times with the full timestamp in a `title`.

#### Scenario: Task page blocks (step12: TestUITaskHeaderShowsDeliveryTimesAndTotals, TestUITaskPipelineShowsCirclesWithAttempts, TestUITaskOpenGateShowsAnswerLines, TestUITaskShowsLastFailedCheckLogTail, TestUITaskHistoryShowsOneVerdictPerRun, TestUITaskHistoryNamesALimitedRunsPartial, TestUITaskHistoryShowsRealDurations, TestUITaskHistoryIsSortableInTheLiveRegion, TestUITaskPageReadsOnceAndFitsAPhone)
- **WHEN** a delivered task, a looping one with a failed check, one waiting on a decision and one on a failure gate are shown; 5 and 40 runs
- **THEN** the header holds title, work type, repos, state in words, created, updated and closed (the date when not today, a relative hint), cost, running time and the delivery; circles in graph order, a stage run more than once marked `<stage> ×<n>`, with the legend; the gate's kind, question and deadline, the default option marked recommended; the last 60 lines of the log in a bounded scrolling `<pre>`; per run the routing key, `retried`, `failed`, `cancelled`, `running` or `waiting` with a failure's class beside it and, for a run holding a `partial_output`, `partial <7 hex>` with the commit and ref in a `title`; no answer line without an open gate, no `<pre>` without a failed check, exactly one `/v1/tasks/{id}` read per page or fragment, a device-width viewport

### Requirement: Timeline runner and limit detail
Each timeline row SHALL carry `route` (`null` without an agent), `model_reported` only when it differs from `route.model`, and `limit` (`pool` when non-default, `resets_at` when known; else `null`). `/ui/tasks/{id}` SHALL show a sortable `runner` column after `verdict` (`<account> · <model> · <effort>`, `—` with empty `data-v` when null) and append known account, pool and reset (`until <time>`) to a `limit` failure's detail, omitting unknown parts.

#### Scenario: Timeline read route, reported model and limit (step12: TestTaskTimelineCarriesRouteReportedModelAndLimit)
- **WHEN** a task's timeline holds agent runs that failed `limit` (with a named pool, a default pool, a reset, or unknown parts), a succeeded run whose CLI reported a matching or differing model, a non-limit failure and an agent-less or waiting run
- **THEN** each row's `route` is the recorded route or `null`, `model_reported` is set only when it differs from `route.model`, and `limit` carries only the rejected non-default pool and reset for a `limit` failure (else `null`)

#### Scenario: Task page runner column and limit detail (step12: TestUITaskHistoryShowsRunnerColumnAndLimitDetail)
- **WHEN** `/ui/tasks/{id}` and its live fragment render those runs
- **THEN** `history-table` has a sortable text `runner` column after `verdict` showing `<account> · <model> · <effort>` (and `—` with empty `data-v` when null), and each `limit` row's detail appends only its known account, non-default pool and `until <short local time>` from the single task read

### Requirement: Stage circles
Each pipeline node SHALL be shown as one circle whose state is the first match of: the task's open decision or failure gate on its stage, a running or stopping run, a starting or waiting run, succeeded, failed, stopped or unrun on a closed task, else pending; its title SHALL name the stage and an attempt above 1, Now SHALL label each circle with its stage, and every page with circles SHALL carry a legend naming each state in words.

#### Scenario: Node states (step12: TestUINodeStatePerCondition)
- **WHEN** nodes under each condition in Now and Recent
- **THEN** `gate`, `gatefail`, `run`, `wait`, `retry`, `done`, `fail`, `skip` or `pending`, in pipeline order, each Now circle labelled by its stage; a starting run, or a waiting run with no failed attempt, is `wait` (waiting for resources); a waiting run after a failed attempt is `retry`

### Requirement: Live region
Except the Pipelines page, each page's live content SHALL be one `<main id="live">` element whose relative `data-src` names its fragment (`/ui/live`, `/ui/tasks/{id}/live`), which SHALL answer exactly that element from the same template and reads; `static/faro.js` SHALL refetch it every 10 s while visible and on becoming visible, keep each table's sort across refreshes and show the stale or signed-out banner while a refresh fails; without script a `<noscript>` refresh reloads the page.

#### Scenario: Fragment and sort contract (step12: TestUIFragmentIsThePagesLiveRegion, TestUISortableTablesDeclareKeysAndValues)
- **WHEN** a page and its fragment are read at one instant; Queue and Recent render
- **THEN** equal bytes, no document around the fragment, the stale and signed-out banners hidden outside it, refresh meta only in `<noscript>`; every sortable header a key, a type and keyboard focus, every sortable cell a value to compare, Recent's pipeline by the fraction of stages done as a plain decimal, a "—" cell by an empty value
- **AND** residual: the script's own behaviour is verified on the host, not by a test: a sort cycles ascending, descending, server order, empty values last; a header sorts by click, Enter or Space; storage that refuses never stops a refresh; a refused or redirected refresh shows "signed out"

### Requirement: Work-type read
`GET /v1/work-types` SHALL list every declaration of the latest `config.applied` sorted by name, each with its version, sha, status as declared, gaps, summary, `notify_on_end`, entry, stages in graph order, edges with their bounds, terminal outcomes and the tasks pinned to it, in a number of store statements that grows with neither declarations nor tasks, under the read permission.

#### Scenario: Declarations (step12: TestWorkTypeReadListsEveryLoadedDeclaration, TestWorkTypeReadStatusAsDeclared, TestWorkTypeReadNeedsTheReadPermission)
- **WHEN** the shipped work types are applied, one a preview with gaps, one without a status; a caller lacks the read permission
- **THEN** one item per declaration valid against `api-read.v1`, each stage with its kind, role, permissions, capacity row, a deliver stage's target, the routes the router tries for tier `*` in its order, each candidate once per enabled account of its cli (none when routing resolves none or the stage has no agent; switches and limits not applied), and the gate kinds its edges open; a missing status reads active; 401 or 403

#### Scenario: Pinned counts and constant reads (step12: TestWorkTypeReadCountsPinnedTasks, TestWorkTypeReadQueryCountIsConstant)
- **WHEN** tasks in each state pin a declaration or another revision of its name; 12 more declarations are applied
- **THEN** open counts queued, running and blocked tasks and total every task pinned to that sha, another revision counting for neither and listed by no read; the same number of store statements

### Requirement: Pipelines page
`/ui/work-types` SHALL show, at desktop width from the work-type, queue and quota reads, one block per work type, active ones first, each group by name: a head line with name, version, preview and the open and total pinned counts, a one-line summary, a closed `<details>` with the whole summary, gate kinds and terminal outcomes, a strip of stage boxes in graph order and one line of loops `from → to ≤max`; the screen's header and the task page's work type SHALL link to it.

#### Scenario: Blocks (step12: TestUIWorkTypesShowsOnePipelinePerLoadedTypeActiveFirst, TestUIWorkTypesSummaryIsOneLineAndTheRestIsBehindClosedDetails, TestUIWorkTypesLoopsAreOneLineUnderTheStrip, TestUIWorkTypesIsADesktopStripWithoutNewScript)
- **WHEN** active types, a preview and an older revision only tasks pin are shown
- **THEN** active blocks by name then the preview, no older revision; the summary one line ending in an ellipsis; the rest in a closed `<details>`; the loops one line under the strip; the strip one row; no script but `static/faro.js`

#### Scenario: Stage boxes (step12: TestUIWorkTypesStripShowsEveryStageWithWhatRunsIt, TestUIWorkTypesGreysAnAccountTheRouterCannotUse)
- **WHEN** agent stages over several clis and accounts, one unresolved, and agent-less stages are shown; accounts are switched off, signed out and at a limit
- **THEN** each box its stage in bold; an agent stage its role, permission and the read's routes in order, each with its account, later ones marked fallback, an unusable account's greyed with the reason in its title; an agent-less stage `repo check`, `merge` or its deliver target and `<n> cpu`; no "—"

#### Scenario: Links, reads and errors (step12: TestUIWorkTypesIsLinkedFromTheScreenAndTheTaskPage, TestUIWorkTypesReadsAreConstant, TestUIWorkTypesReadErrors)
- **WHEN** the screen and a task page are read; the page renders over 4 and 16 types; its read fails or the caller may not read
- **THEN** each links to it; exactly the `/v1/work-types`, `/v1/queue` and `/v1/quota` reads; the error in place of the blocks; 401 or 403 with no work type

### Requirement: Pipelines page without refresh
The Pipelines page's `<main id="live">` SHALL set `data-refresh="off"` and carry no `data-src` or `<noscript>` refresh, as declarations change only at a restart and a refresh would fold open details; `static/faro.js` SHALL then keep only its table sorting.

#### Scenario: Opt-out (step12: TestUIWorkTypesReadsAreConstant)
- **WHEN** the page is read
- **THEN** only its own three reads are made and no fragment route is served for it
- **AND** residual: the attribute and the script's skipping of a refresh are verified on the host, not by a test

### Requirement: Work-type CLI line
`faro work-type list` SHALL print one line per work type: its name, `v` and version, status, a colon, the stages in graph order joined by `→`, then each bounded edge as `↺ from→to ×bound`; a command line it does not take SHALL be a usage error that sends nothing.

#### Scenario: Lines and refusals (step12: TestCLIWorkTypeListPrintsOneLinePerType, TestCLIWorkTypeListRefusals)
- **WHEN** the types are listed; `work-type` alone, with an extra argument or an unknown subcommand runs; the answer is refused or undecodable
- **THEN** one line per type; status 2 with nothing sent; status 1 with nothing on stdout and the failure on stderr

### Requirement: Backlog writes
`POST /v1/tasks/{id}/release`, `/labels`, `/priority` and `/archive` SHALL need `submit`, each applying its one input and answering `accepted`, a repeat of a key replayed; a task path SHALL take the task's id or its seq in decimal, an unknown task being `404 unknown_task`.

#### Scenario: Writes (backlog: TestBacklogWritesNeedSubmit, TestTaskPathsTakeTheSeq)
- **WHEN** a client that may only read posts each write; a write and a read name the task by seq; the seq is unknown
- **THEN** `403 forbidden`, nothing recorded; the same document and task as by id; `404 unknown_task`

### Requirement: Task list filters
`GET /v1/tasks` SHALL take `state`, `repo`, `label`, `work_type`, `text` and `archived`, each at most once and ANDed, hide archived tasks unless `archived=true`, and report the read clock as `computed_at`; `text` SHALL match when every word of it (letters and digits, case-folded) is a word of the title or the brief, compared in Go.

#### Scenario: Filters and paging (backlog: TestTaskListFilters, TestTaskListTextIsAWordMatch, TestFilteredListPagesLikeTheWholeList, TestTaskListRefusesBadFilters)
- **WHEN** filters combine; a text names a part of a word or several words; a filtered list is paged; a filter is empty, repeated or malformed
- **THEN** only matching tasks, newest first, `next_before_seq` set while more match; `422 schema_invalid`

### Requirement: One-line navigation
`faro task list` SHALL print one tab-separated line per task (seq, state, work type, repo, labels, age, title, hint) unless `--json` asks for the document, `--fields` choosing columns; `faro ready` SHALL list the whole backlog by class then seq and `faro attention` the gated tasks and those cancelled in the last `--hours`; a task argument SHALL take `#seq`.

#### Scenario: Lines and views (backlog: TestCLITaskListPrintsOneLinePerTask, TestCLITaskListFiltersAreQueryParameters, TestCLITaskListFieldsAndJSON, TestCLIAcceptsSeqForAnID, TestCLIReadyListsTheBacklogInReleaseOrder, TestCLIAttentionShowsGatesAndRecentFailures)
- **WHEN** the list, `ready` and `attention` run over filtered and paged tasks; a command takes `#seq`
- **THEN** byte-exact lines, the filters as query parameters, the document with `--json`, the same task for a seq as for its id

#### Scenario: Backlog writes and usage (backlog: TestCLIBacklogWrites, TestCLIUsageErrorsSendNothing)
- **WHEN** `task release|archive` name several tasks and one refuses; a command line is malformed
- **THEN** the others still go and the exit is 1 naming the code; exit 2, nothing sent

#### Scenario: Token budget (backlog: TestCommonQuestionsFitTheTokenBudget)
- **WHEN** 200 tasks exist and `attention`, `ready --repo` and `task list --text` run
- **THEN** each prints at most 4,000 bytes

### Requirement: Backlog section
The screen and its live fragment SHALL show backlog tasks in a collapsed `details` section below Queue, one link each, and count them in the counter strip; the section SHALL write nothing.

#### Scenario: Section (backlog: TestUIShowsTheBacklogCollapsedBelowQueue)
- **WHEN** the screen is read with backlog, queued and running tasks
- **THEN** `id="backlog"` below `id="queue"` without `open`, links for the backlog tasks only, `count-backlog` 3, no form or button

### Requirement: Task cancel command
`faro task cancel <id|#seq>... --reason TEXT` SHALL post one `faro.task-cancel.v1` request per named task, in order, carrying the reason; a refusal SHALL NOT stop the remaining tasks and SHALL end the command with exit 1 naming its code; a missing, empty or repeated `--reason`, or no task, SHALL end with exit 2 before any request.

#### Scenario: Cancel posts (backlog: TestCLITaskCancelPostsTheCancelWithItsReason, TestCLITaskCancelTakesABareSeq, TestCLITaskCancelRefusalStillCancelsTheRest)
- **WHEN** `task cancel` names tasks by id, `#seq` or a bare seq; one of them refuses
- **THEN** each task gets its own request with the reason, the others are still cancelled, and the exit is 1 naming the refusal's code

#### Scenario: Cancel usage (backlog: TestCLITaskCancelUsageErrorsSendNothing)
- **WHEN** the command has no task, no reason, an empty reason or two reasons
- **THEN** exit 2 and no request is sent

### Requirement: Task result read
`GET /v1/tasks/{id}/result` SHALL return `faro.api.v1.task_result` under the read permission: the task state, a status derived from it and its outcome, `final` exactly for `done` and `cancelled`, the validated `output` exactly on `succeeded`, the failure class and message on `failed`, and the live waits, in a number of store statements independent of the task's runs. Only a task with `intake.client_result` SHALL be answered; any other gets `409 no_client_result`.

#### Scenario: Every state (agentrun: TestTheResultReadDerivesStatusFromStateAndOutcome, TestAgentRunDeclinedIsFinal)
- **WHEN** an `agent.run` task is read held in backlog, queued, running, blocked on a gate, succeeded, failed, declined and cancelled; a caller lacks the read permission; the id is unknown
- **THEN** a body valid against `api-read.v1` with status `queued`, `queued`, `running`, `blocked`, `succeeded`, `failed`, `failed`, `cancelled` and `final` on the last four; `403 forbidden`; `404 unknown_task`

#### Scenario: A task without a client result (agentrun: TestTheResultReadRefusesATaskWithoutAClientResult)
- **WHEN** the result of a research task is read by id or by seq
- **THEN** `409 no_client_result`, while an `agent.run` task still answers

#### Scenario: The contract alone (step1: TestOpenAPIRefsResolve, TestOpenAPIDocumentsTheClientFlow)
- **WHEN** `api.v1.yaml` is walked
- **THEN** it holds `getTaskResult` among 20 operations, `createTask` takes `application/json` and `multipart/form-data` with the `spec` and `input` parts, and every `$ref` resolves

### Requirement: MCP servers at intake
A spec of a work type that takes a client result MAY name at most 8 `mcp_servers` of `{name, url, bearer_token}`, which Faro never interprets; any other work type SHALL refuse them `option_not_allowed`. The bearer token SHALL live only in an owner-only file under `<run_root>/mcp/<task hex>/`, removed once the task is done or cancelled, and the stored spec, reads, events and logs SHALL carry the literal `redacted` in its place.

#### Scenario: Checked (agentrun: TestMCPServersAreCheckedAtIntake)
- **WHEN** a research task names a server; a name is repeated or holds anything but ASCII letters, digits, `-` and `_`; a url has no scheme, another scheme than http or https or no host; a token has a line break
- **THEN** `option_not_allowed` for the first, else `422 schema_invalid` at `/mcp_servers/<i>/<member>`, with no task, event or file kept and the key free

#### Scenario: A route without MCP (agentrun: TestMCPServersOnARouteWithoutMCPAreRefusedAtSubmit)
- **WHEN** servers are named by a task whose role's default model is on agy, or whose routing row fails over to agy
- **THEN** `422 option_not_allowed` at `/mcp_servers` names the CLI and nothing is kept; without servers the same task is admitted

#### Scenario: The token stays secret (agentrun: TestMCPTokenIsRedactedEverywhereAndGoneWhenTheTaskEnds)
- **WHEN** a task with a server ends succeeded, failed or cancelled
- **THEN** until then one `0600` file holds the token and no database file, log, read or event does; afterwards no file does
- **AND** a task with MCP servers cannot be resumed: its token is gone and its stored spec holds only the redaction

### Requirement: Input files at intake
`POST /v1/tasks` SHALL take `multipart/form-data`: the `spec` part, then one `input` part per manifest entry in its order, named as the entry. Intake SHALL stream each part to disk while hashing it, refuse a part that disagrees with its entry or a missing or extra part with `schema_invalid` at `/inputs/<i>`, keep no file on a refusal or repeat, and store a created task's files under `<run_root>/inputs/<task hex>/`, never in the database.

#### Scenario: Stored (agentrun: TestAgentRunIntakeStoresInputFilesOnDisk)
- **WHEN** a spec with a binary file and a text file is submitted
- **THEN** `201`; both files hold their bytes under the task's input dir, read-only; no table holds their content

#### Scenario: Bounds and mismatches (agentrun: TestAgentRunIntakeBoundsInputs, TestAgentRunIntakeRefusesPartsThatDisagreeWithTheManifest)
- **WHEN** a manifest holds 101 entries, a 20 MiB + 1 entry, 25 MiB + 1 together, a repeated or ill-formed name; a part's bytes, size or name differ from its entry, a part is missing or extra
- **THEN** `422 schema_invalid` with a detail under `/inputs`; no task, event or file is kept and the key stays free

#### Scenario: Streamed (agentrun: TestAgentRunIntakeStreamsInputs)
- **WHEN** 24 MiB of files are submitted from a reader that is never held whole
- **THEN** `201`, the files are stored, and intake allocated less than the bytes it received

### Requirement: Quota read
`GET /v1/quota` (read) SHALL list every configured account in config order with its cli, its state (`signed_out` while its alert is open), `last_success_at` (null when none) and its pools, each with its windows by name, a window being its newest observation with its `source` (`turn` or `probe`) and its run (null for a probe); any query parameter SHALL be `422 schema_invalid`.

#### Scenario: Quota by pool (step12: TestQuotaFoldsEndedRunWindowsByPool, TestQuotaReadRefusesQueryParameters, TestReadAuthAndSchemas)
- **WHEN** a run reports windows of two pools; the quota is read with a query parameter; without a read bearer
- **THEN** config order, an account never observed without pools, each window under its pool with its share, reset, end and run; `422`; 401 or 403

### Requirement: Quota freshness
Each quota window SHALL carry `age_s` from its observation to the read clock and `freshness`: `unknown` for a null status, a reset at or before the read clock, or a rejection observed before the account's `last_success_at`, else `fresh` up to 3600 s, else `stale`; each pool SHALL carry `blocked_until`, the latest reset after the read clock among its rejected windows observed no earlier than the account's `last_success_at`, else null.

#### Scenario: Age and reset (step12: TestQuotaAgeFreshnessAndBlockedUntil)
- **WHEN** the quota is read before the end, before and after a window's reset, at 3600 s and 3601 s, and at the last reset
- **THEN** age 0 then the elapsed seconds; `fresh`, `stale` and `unknown` by age and reset; `blocked_until` the later reset until it passes, then null

### Requirement: Quota fields hold no free text
No field of a quota document (a reported window, the quota read, the signed-in write, the alert it clears) SHALL hold free text, a credential or an email: every object SHALL close its members and every string SHALL be an enum, a const, a timestamp, an id, a config key or a quota name of 1 to 64 lowercase ASCII letters, digits and `_`, checked by the decoder.

#### Scenario: Closed quota fields (step1: TestQuotaFieldsHoldNoFreeText, TestQuotaNamesRefuseTextEmailsAndCredentials, TestSchemaFormatsAreKnown)
- **WHEN** the quota schemas are walked; a pool or window name in a run's end or the quota read is an email, a token, spaced, dashed, upper-case, empty or 65 bytes
- **THEN** no open string or object; each refused, a lowercase name of up to 64 bytes accepted

### Requirement: Quota in the header
The screen SHALL show the accounts in one block: one row per account naming it and its CLI, one status word (`working`, `available`, `limited until` a local time, `off`, `signed out`), its 24 h cost unless zero, as an API-price estimate, and last every window `/v1/quota` gives it as its own bar, or `no data`. An account SHALL be limited only while every pool with windows is blocked. Rows go usable, limited soonest back, then off and signed out behind one `N off` disclosure.

#### Scenario: Account rows (step12: TestUIAccountsUsableFirstThenLimitedSoonestThenOffCollapsed, TestUIAccountRowStates, TestUIABlockThatEndedAMinuteAgoReadsAvailable, TestUIAccountRowIsOneLineAndOnlyALimitIsRed, TestUIAccountCostStaysOnItsRowOnAPhone, TestUIAccountThatWorkedReadsAvailableWithItsLastSuccess, TestUIAccountColumnsShareOneTemplateOnADesktop, TestUIAccountsWrapOnAPhone)
- **WHEN** accounts are fresh, stale, off, limited, past a reset, a minute past a block's end, never observed, signed out and running a slot-holding run
- **THEN** one row each in rank order, off and signed out inside `#accounts-off`; an ended block is no limit; the header says "used" once; rows share one grid on a desktop and stack one line per window on a phone; a completed turn after the last rejection reads `available` with `last ok` and its age; a stale reading carries its age; no data carries the age of the last observation, when there is one; the 24 h spend shows only when known and not zero, on its row on a phone too; on a desktop the header, account and pool rows share one grid whose last, right-aligned column holds the windows and a pool indents only its name; on a phone each window is a full-width line; of the status words only a limit is red, working teal, off and signed out muted; never a window id, a fake 0 % or "—"; the status line names no account

#### Scenario: A dollar sum is an estimate (step12: TestUISubscriptionDollarFiguresSayAPIPriceEstimate)
- **WHEN** account rows and the 24 h counter show a cost, on `/ui/` and `/ui/live`
- **THEN** each says in words or tooltip that it is an API-price estimate, never money paid

### Requirement: Resume is an intake write
`POST /v1/tasks/{id}/resume` (permission `submit`) SHALL create the task through intake's path: `201 intake_response`, or `200` with the first task for the same key and request. A refusal SHALL store nothing and consume no key.

#### Scenario: Refusals (backlog: TestResumeWithoutARecordedOutputIsRefusedNoOutput, TestResumeRefusesTasksThatHaveNotEndedAndMalformedRequests)
- **WHEN** a task cancelled before any run, a queued task, an unknown task, a reader or a malformed body is resumed
- **THEN** `409 no_output`, `409 invalid_transition`, `404 unknown_task`, `403 forbidden` or `422 schema_invalid`, nothing stored
- **AND** a task not ended or ended landed is checked first, then the recorded output, then a `from_stage` the work type lacks or whose run checks out no output (`422` at `/from_stage`)

### Requirement: The resume command
`faro task resume <id|#seq> [--from-stage S] [--note TEXT]` SHALL post one `faro.task-resume.v1` for exactly one task, each flag at most once and non-empty; a usage error SHALL exit 2 before any request and a refusal exit 1 naming its code.

#### Scenario: The command (backlog: TestCLITaskResumePostsTheResumeWithItsStageAndNote, TestCLITaskResumeUsageErrorsSendNothing)
- **WHEN** `faro task resume #N --from-stage check --note why` runs, or a flag is repeated, empty or unknown
- **THEN** one request carries the stage and note given; a refusal exits 1, a usage error exits 2 with nothing sent

### Requirement: An end that left work names the resume
The `task_ended` notice of an end whose `delivery_ref` names an out ref SHALL name `faro task resume #<seq>` before the show command.

#### Scenario: The end notice (step10: TestResumeAfterTestReturnExhaustedStartsAtWriteTestsOnTheOldOutputRebasedOnMain)
- **WHEN** a task ends `test_return_exhausted` with a notice asked for
- **THEN** the chat notice names `faro task resume #<seq>`

### Requirement: A refused event does not stop a stream reader
`faro events` SHALL check the answer's envelope as the page contract has it, failing the whole answer when it is not an events page, then decode each item as `faro/event.v1`: an item it refuses SHALL be one standard-error line naming `event <seq>` and the reason and SHALL be left out of the printed page, which keeps the server's `last_seq`; the exit status SHALL be 0.

#### Scenario: One refused item (step12: TestEventsReportsANonConformingItemAndPrintsTheRest, TestEventsRefusesAnAnswerThatIsNoEventsPage)
- **WHEN** a page holds a kind a newer daemon emits among conforming events; a page whose envelope is not an events page is answered
- **THEN** the conforming items print unchanged and in order with the server's `last_seq`, one stderr line names each refused seq, exit 0; the second answer prints nothing and exits 1

### Requirement: A task's opaque notify_ref
A task spec MAY carry `notify_ref`, 1 to 256 printable characters, anything else `422 schema_invalid` with nothing stored. Faro SHALL keep it with the task unchanged, show it in the spec and read no meaning into it. A resume request MAY set its own, else the ended task's carries over.

#### Scenario: Created and shown (backlog: TestTaskSpecNotifyRefIsStoredAndShownByTaskShow, TestTaskSpecNotifyRefOutOfBoundsOrUnprintableIsRefused, TestTaskNotifyRefIsImmutableAfterCreate; step10: TestAResumeKeepsTheEndedTasksNotifyRefUnlessItSetsItsOwn)
- **WHEN** a spec is filed with a notify_ref of any printable text, 256 characters, none, a control character, 257 characters or a non-string; the same key is filed with another one; a task is resumed with and without its own
- **THEN** the task and `faro task show` keep it byte for byte, or show none; the rest `422` with nothing stored; `idempotency_conflict`; the resume carries its own, else the ended task's

### Requirement: Events carry and filter by notify_ref
Every event the read API answers SHALL carry its task's notify_ref (absent for an event of no task or of a task without one), and `GET /v1/events` and `faro events` SHALL keep the events of tasks whose notify_ref is exactly a given value.

#### Scenario: Carried and filtered (backlog: TestEventsCarryTheirTasksNotifyRef, TestEventsFilterByNotifyRef, TestEventsRefusesAMalformedNotifyRefFilter, TestCLIEventsTakesANotifyRef)
- **WHEN** events are read with and without `notify_ref=R`, with `task`, `since` and `limit`, with a ref that only starts with R, an empty, over-long, unprintable or repeated value, and `faro events --notify-ref R`
- **THEN** each event of a task with a ref carries it and others carry none; only the events of tasks whose ref is R, whole; `422`; the CLI sends the value whole, and exits 2 on an empty, valueless or repeated flag before any request

### Requirement: Pool lines
An account with one pool SHALL show its windows on its own row, never naming the pool; one with more SHALL show a sub-row per pool in the same columns, `limited until` a local time while blocked. Each window SHALL read its name in words (`5h`, `week`, `Opus week`) with its percent used: a blocked window a full red bar `until` its end, one whose reset passed `0%` and `reset`, any other its share, reset and stale age; a window with no share SHALL not be shown, never as 0 %.

#### Scenario: Pool lines (step12: TestUIEveryCLIShowsEachOfItsWindows, TestUIABlockedWindowIsAFullLimitBarUntilItsEnd, TestUIAResetWindowShowsZeroUsedAndStays, TestUIWindowLabelsNameTheirSpan, TestUIQuotaAPoolBlockThatEndedIsNoLimit)
- **WHEN** a Claude subscription, a Codex, an agy and an OpenCode account are read from their captures; the agy account has `gemini` blocked with its 5h window not applying and `3p` at 17.3 %; a window is blocked with and without a share; windows reset before the read; windows are named `five_hour`, `5h`, `seven_day`, `weekly`, `seven_day_opus` and an unknown name; the blocks ended a minute before the read
- **THEN** Claude and Codex show `5h` and `week` on their rows; agy reads `available` with a `3p` sub-row (`5h` 0 %, `week` 17.3 %) and a `gemini` sub-row (a full red `week` until its end, no 5h, no 0 %); OpenCode shows no bar; a blocked window is a full red bar until its end; a reset one reads `0%` and `reset`; the labels read `5h`, `week`, `Opus week` and the unknown name's words, the plain week last; with ended blocks nothing says limited

#### Scenario: Usage shown before a limit (step12: TestUIAgyAccountShowsGroupWindowsBeforeAnyLimit; daemon: TestServeProbesAgyUsageBeforeAnyLimit)
- **WHEN** agy accounts were probed before any limit holds, one two hours ago and one whose probe fails
- **THEN** each pool shows its weekly and five-hour windows with share and reset, the old ones with their age; the failed one reads `last ok` and its age

### Requirement: Bar colour
A window bar's colour SHALL follow its share used by one rule for every CLI: calm below 70 %, warning from 70 %, alarm from 90 %, so a blocked window's full bar is alarm. The screen SHALL draw bars itself, never as the browser's native meter.

#### Scenario: Bar colour (step12: TestUILimitBarColourFollowsUsedShareAndLimitStateAcrossCLIs)
- **WHEN** Claude, Codex and agy windows are at 23, 80 and 92 %, blocked, or past their reset
- **THEN** 23 % and a reset one are calm, 80 and 92 % are not, a blocked one is alarm, alike for every CLI at 1280 px and on a phone

### Requirement: Estimates are derived at read time from the catalog in force
An invocation's list-price estimate SHALL be derived on each read from its stored tokens and the catalog price in force at its start, never stored and never merged into the CLI-reported `cost_usd`: null with the name shown when the model is unresolved or unpriced, a lower bound when usage is partial or a class has no rate.

#### Scenario: Pricing rules (usage: TestAnAliasAndTheReportedNameResolveToOneModel, TestAnUnresolvedReportedNameIsShownNeverGuessed, TestAPriceChangeOnDayDRepricesOnlyFromD, TestNoPriceInForceGivesNull, TestPartialUsageGivesALowerBound, TestEstimateIsExact, TestReasoningIsPricedApartOnlyWhenTheRowSaysSo, TestSumMarksALowerBoundAndListsUnpriced, TestACodexInvocationWithoutReportedCostGetsAnEstimate)
- **WHEN** a route alias and a reported name, an unknown reported name, a price changing on a day, a date before the first row, partial usage, one token at 0.3 per million, a reasoning rate and mixed sums are priced
- **THEN** one model and price; null with `unresolved`; only invocations from that day re-priced; `no_price`; a lower bound; exactly 0.0000003; reasoning priced apart only where the row says so; a lower bound listing each unpriced name once; a codex invocation priced with `cost_usd` null

#### Scenario: Reads (step12: TestCodexAndAgyRunsGetAnEstimateWithoutAReportedCost, TestReportedCostAndEstimateStandSideBySide, TestAnUnknownModelIsShownUnpricedNeverGuessed, TestPartialUsageMakesTheEstimateALowerBound, TestAPriceChangeRepricesOnlyInvocationsStartedFromItsDay, TestASwappedCatalogRepricesTheStoredInvocation, TestUITaskHeaderShowsReportedCostBesideTheEstimate)
- **WHEN** a stage run, a task and the task page are read, with the catalog swapped between reads
- **THEN** each shows the reported cost and the estimate side by side, labelled, a lower bound prefixed `>=` and unpriced names with their reason; the swapped catalog re-prices with no write

### Requirement: Usage grouped by any dimension
`GET /v1/insights/usage?group_by=` SHALL group the runs that ended in the window by a comma list of `work_type`, `stage`, `model`, `cli`, `account`, `billing`, `repo`, `tier`, `faro_version`, `outcome` and `run_state`, each row giving its runs, invocations, reported usage and estimate; an unknown or repeated dimension is `422 schema_invalid`.

#### Scenario: Grouping (step12: TestUsageInsightGroupsByBilling, TestUsageInsightGroupValuesFollowTheRequestOrder, TestUsageInsightGroupsByFaroVersionAndModel, TestUsageInsightRefusesABadGroupBy, TestInsightUsageByWorkTypeAndStage, TestReadUnknownEntities, TestCLIReadCommands)
- **WHEN** usage is grouped by billing, by cli and account in either order, by faro version and by model; a bad `group_by` is sent; `cost` is asked
- **THEN** rows sum exactly and a run without invocations still counts in `runs`; billing is the account's mode in the configuration in force, null when unset; a model is its canonical id, else its name as recorded; `422 schema_invalid`; `cost` is `404 not_found`

### Requirement: A model request is judged at intake and release
Intake and release SHALL refuse a task's `model` as `option_not_allowed` when no agent stage of its work type takes one, `schema_invalid` at `/model/effort` for an unknown effort, `unknown_model` at `/model/id` naming the choosable ids unless the id is a canonical catalog id (an alias is none), and `model_unroutable` when no enabled account can serve it inside the data-use ceiling; all are 422.

#### Scenario: Refusals (modelrequest: TestAnUnknownModelIsRefusedNamingTheChoosableIDs, TestAModelNoEnabledAccountCanServeIsRefused, TestAWorkTypeWithoutModelOverrideRefusesAModel, TestAMalformedModelRequestIsSchemaInvalid, TestReleaseRechecksTheModelRequest)
- **WHEN** a client submits an unknown id, an alias, a model no enabled account serves, a model on `research`, an unknown effort, and releases a backlog task whose account was disabled
- **THEN** each is refused with its code and records nothing; the release leaves the task in backlog

#### Scenario: The request is stored (modelrequest: TestAModelRequestIsStoredWithTheTask)
- **WHEN** a task with a model is submitted again, and with another model
- **THEN** the spec stores the model, the same spec replays and the other is an idempotency conflict

### Requirement: Models read
`GET /v1/models` SHALL list, in catalog order, the models that some routing candidate resolves to and whose cli has an account enabled in the configuration in force (id, family, label); it needs read permission and takes no query parameter, and a switched-off account keeps its models listed.

#### Scenario: The list follows reloads (modelrequest: TestTheModelsReadListsTheChoosableModels, TestTheModelsReadFollowsReloads, TestTheModelsReadNeedsReadAndNoParameters)
- **WHEN** a client reads it, an account is switched off, a reload disables or enables an account or drops a model from the catalog, and a client without read reads it
- **THEN** the list follows the configuration and catalog in force; the switch changes nothing; the read is forbidden without read and 422 with a parameter

### Requirement: Generic blocks
A generic block (a rejection naming no window, `limit`) SHALL not be shown as a window: while it holds, its account or pool reads `limited until` its end with one full red bar `until` it, no name and no percent, beside the windows it reported; once passed it SHALL not be shown. On a desktop each window and block bar SHALL sit on a line of its own in the right-hand windows column.

#### Scenario: Generic blocks (step12: TestUIAGenericBlockThatHoldsIsTheStatusAndOneFullBar, TestUIAGenericBlockThatPassedIsNotShown, TestUIEveryWindowSitsOnALineOfItsOwnInTheWindowsColumnOnADesktop; uishots: TestUIAccountsFitA1280DesktopInAlignedColumns, TestSeedWritesEveryRowTheShotsNeed)
- **WHEN** a Codex account holds a `limit` rejection still ahead alone and beside its 5h and week windows; an agy pool holds one; another account's ended five minutes before the read, beside two windows and alone; rows hold three windows; the screen is framed at 1280 px
- **THEN** each blocked row reads `limited until` the end with its reported windows and one full red bar until it, never the word `limit`; the passed one shows only its two windows, or none, never `limit`, `0%`, `reset` or `until`; every window and bar starts and ends at one x, each on its own line
