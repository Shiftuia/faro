# agent-turns

## Purpose
One agent CLI turn behind the Runner port: credentials, stream decoding, classification, repair, watchdogs, cost.

## Requirements

### Requirement: Official CLIs on subscription credentials (FR-28)
Agents SHALL run only through official CLIs on subscription credentials from the runner's owner-only `token_file`, validated when `faro serve` starts and before each turn, its value reaching only that turn's `podman exec` environment; Faro SHALL never pin or install CLI versions.

#### Scenario: Token file (step10b: TestRunnerOwnsTokenFileValidation, TestRuntimeTokenAndPerRunCLIDir)
- **WHEN** the token file is missing, group-readable or replaced between turns; a turn launches
- **THEN** startup or that turn fails first; the token is on `podman exec`'s environment only, never in `podman create`, argv or a file
- **AND** from the host environment the CLI child gets only `RuntimeEnv` names (the container adds `PWD`, `CLAUDE_CONFIG_DIR` and `TMPDIR`); `RuntimeEnv` admits no name that can carry a credential

### Requirement: Native structured output and one repair (FR-29)
The CLI SHALL get the job's derived wire copy through its native schema flag (`--json-schema`, `stream-json`); the worker alone SHALL validate the candidate, once, against the job's result schema, its agent text rule and the envelope, and a refusal SHALL get one repair turn resuming the confirmed session with typed errors, each naming the bound (a `maxLength`, `minLength`, `maxItems` or `minItems` value) its schema sets at the path, a second refusal ending `invalid_output`.

#### Scenario: Repair (step10: TestContainerLaunchAndRepair; step9: TestClaudeRunner)
- **WHEN** a candidate is missing or breaks the schema; the repair succeeds; it fails again
- **THEN** one `repair` invocation in the same container; `result.json`; `invalid_output`, no `result.json`
- **AND** no repair once `closed.json` exists or the wall budget is spent

#### Scenario: The job's schema decides (step3: TestStartJobCarriesTheStageResultSchema; step9: TestWorkerValidatesAgainstTheJobSchema)
- **WHEN** an agent stage is admitted; a job names a non-research result schema; its candidate breaks that schema's text rule, then fits; a second job's candidates break it twice
- **THEN** its start job carries the declared schema's id, digest, bytes and wire; the CLI gets that job's wire; one repair naming the path and, for a length or size keyword, its bound, then `result.json`; `invalid_output` with the violations

#### Scenario: A stopping run's result is checked once (step8: TestGraceResultIsCheckedOnce, TestCollectedResultMustFitStageBeforeStopPrecedence; results: TestASchemaHasOneBodyCheck)
- **WHEN** the last turn of a run with `closed.json`, or a `result.json` found at collection, breaks the text rule or the envelope's question rules
- **THEN** no result is reported and the stop decides; a cancel keeps the turn's `invalid_output`

### Requirement: Typed terminal fields classify (FR-30)
Only typed terminal-event fields SHALL classify a turn: a success or typed `auth` or `limit` stands whatever ended the process; else a stall is `stalled`, the wall budget `budget_exhausted`, anything else `protocol_error`; without a terminal event, stream usage SHALL be summed with `partial: true`. The session's last non-empty result SHALL be the terminal event; every `protocol_error` of Claude SHALL record the failed check and the exit status in `detail`.

#### Scenario: Classifier (step2: TestAC11Classifier, TestPart2FiveHour429)
- **WHEN** recorded streams end in success, 401, a five-hour 429, a malformed line or a truncation
- **THEN** `succeeded`, `auth`, `limit` with `resets_at`, `protocol_error`, partial usage

#### Scenario: Last result decides, protocol errors say why (step9: TestClaudeLastSuccessfulResultDecidesWhateverTheExitStatus, TestClaudeExitOneAfterASuccessfulResultIsHarvestedDone, TestClaudeProtocolErrorRecordsWhichCheckFailed, TestClaudeProtocolErrorReasonReachesTheStageRun)
- **WHEN** a stream's last result is a success with structured output after an earlier success, and the CLI exits 1
- **THEN** the run succeeds from the last result's output, the exit status only a warning, and each `protocol_error` names its failed check and exit status in `detail`

#### Scenario: Empty trailing results decide nothing (step9: TestClaudeEmptyResultsAfterTheRealOneAreIgnored, TestClaudeTrailingEmptyResultsAreHarvestedDone, TestClaudeOnlyEmptyResultsStayAFailureWithAReason, TestClaudeEmptyResultsAfterAFailureChangeNothing)
- **WHEN** empty results (no turns, no text, no structured output) follow the last result that carries output, and the CLI exits 1
- **THEN** the run succeeds from that output with no repair, one warning names each ignored result, and a stream of empty results only, or empty results after a typed failure, decides as before

### Requirement: Resume only a confirmed session (FR-36)
A fresh launch SHALL get a candidate session id, and a resume SHALL use only a session id a stream event named and a record durably keeps; a resume whose session has no transcript in the run's CLI directory SHALL start a fresh session, that invocation `initial` with `session_fallback: session_missing`, and every later turn of the run SHALL count from it; the run's `session_id` SHALL come from its last invocation that has one.

#### Scenario: X-43 confirmed session (step9: TestClaudeTurnsThroughTheWriter; step2: TestAC2ResumeKeepsSession)
- **WHEN** a retry follows a turn that confirmed its session; one whose CLI never confirmed it
- **THEN** it resumes that session; it starts a new one
- **AND** X-47 residual: a payload killed before its first `exit.json` leaves no confirmed handle, so that turn's usage is lost

#### Scenario: X-51 missing session starts fresh (step9: TestResumeOfMissingSessionStartsFresh, TestRepairAfterSessionFallbackChargesFromTheFreshSession)
- **WHEN** a resume finds no transcript of its session; a repair follows that fresh turn
- **THEN** a fresh session marked `session_missing`, never `protocol_error`; the repair resumes it, charged from its total, never the missing session's
- **AND** residual: each attempt has its own CLI directory, so a ladder resume starts fresh; `session_fallback` is kept in `exit.json` and the `stage_run.ended` event, not the invocations table; a fallback run records no transcript pointer

### Requirement: Watchdogs and wall budget (FR-37, FR-38)
The CLI's spawner SHALL stop it after `stall_s` without a typed event (`stalled`), kill it `exit_grace_s` after its terminal event, and end it when the wall budget, counting only `running` time per tier (`S`, `M`, `L`, at most 604800 s), runs out (`budget_exhausted`), the unit's `RuntimeMaxSec` above their sum.

#### Scenario: L-4 stall (step10: TestClaudeWatchdogParity, TestContainerExitGraceDoesNotResume)
- **WHEN** the CLI goes silent; outlives its terminal event; a tier exceeds 604800 s
- **THEN** `exit.json {watchdog: stall}`, `failed(stalled)`, across a restart `lost`; killed, no repair; load fails
- **AND** X-45 residual: a descendant leaving the process group outlives the CLI until the unit ends

### Requirement: Raw streams and transcript pointer (FR-95, FR-96)
Each invocation's stdout and stderr SHALL be written byte for byte to `inv-<n>.std{out,err}` (`0600`) as they arrive; each run SHALL record a `transcript_ref` to the native transcript under `<run dir>/cli`, re-read at collection and `null` when gone, shrunk, linked or another session's; once the run ends it points at the transcript's store object, its digest and size still those of the file.

#### Scenario: Capture and provenance (step2: TestAC9Killed; worker: TestTurnStreamsReachTheRunFilesAsTheyArrive, TestCollectionReadsOnlyTheTranscriptOfTheAssignedConfirmedSession; claudecli: TestOnlyTheConfirmedSessionsOwnTranscriptIsRead, TestTheTranscriptIsHashedAtCollectionKeepingTheTurnsOffsets)
- **WHEN** a payload is killed mid-stream; the transcript is linked or names another session
- **THEN** both prefixes stay on disk; the pointer is `null`
- **AND** residual: two invocations sharing one `n` still authorize the transcript read

### Requirement: Usage and cost per invocation (FR-98)
Usage SHALL be stored per invocation with the CLI's reported model, `cost_usd` being the change of the CLI's cumulative total from the greatest total committed for the session (zero for a new one), with `reported_total_cost_usd`; a lower report SHALL be evidence with a null change, and signed zero `0`.

#### Scenario: X-44 and X-10 cost baseline (claudecli: TestATurnChargesOnlyWhatItAddsToTheKnownTotal; worker: TestARepairStartsFromTheHighestTotalKnown; core/task: TestTerminalMetadataStoresNegativeZeroCostAsZero)
- **WHEN** a resume reports a lower total; a turn's commit is lost; a cost is `-0`
- **THEN** the baseline never falls; the next recorded change carries the lost spend (none without a later turn); `"0"`

### Requirement: Replay corpus (NFR-18)
Recorded raw CLI streams SHALL form a replay corpus that pins classification, and a fake of the CLI SHALL replay a capture from the real producer.

#### Scenario: Fixtures (step2: TestAC5Sanitized, TestAC6Readme)
- **WHEN** the fixtures under `testdata/claude/` are replayed
- **THEN** each is sanitized, has recorded provenance and classifies as recorded

### Requirement: Usage windows
Each usage window a run's CLI reports, in its stream or, for the Codex CLI, in the `token_count` snapshots the turn appended to its rollout (the last one, never an earlier turn's), SHALL reach `stage_run.ended` once, in first-seen order with its last state, an unknown status null and an invalid name dropped.

#### Scenario: Windows (step9: TestRunEndsWithEveryLimitWindow, TestRunWithoutLimitEventsReportsNoWindows; codex: TestCodexRolloutRateLimitsBecomeWindows, TestCodexRolloutWindowAtItsLimitIsRejected, TestCodexResumeReportsOnlyItsOwnSnapshots)
- **WHEN** a turn and its repair report windows in any status; none are reported; a Codex turn's rollout holds snapshots, one at 100 %, or none of its own
- **THEN** each once with its last state; none; `five_hour` and `seven_day` with percent and reset, `rejected` at 100 %; none

### Requirement: The Runner port
Each turn SHALL run through the Runner its route's `cli` selects from one registry, which plans the process and reads its stream, the host or container framing it naming no CLI; a `cli` without a runner SHALL stop startup.

#### Scenario: Runners (step9: TestClaudeCLIPassesTheRunnerSuite, TestFakeRunnerPassesTheRunnerSuite, TestJobWithoutItsRunnerStartsNoProcess; step10: TestContainerRunsTheRunnersOwnCommand; faro: TestServeAdmitsExactlyTheRegistrysRunners; archcheck: TestCLINamesStayInTheRunnerAdapter)
- **WHEN** both runners meet success, typed failures, a warning, a broken stream, silence and a missing session; a container runs another runner; a `cli` has no runner
- **THEN** the same typed results; that runner's command; startup fails, a job naming it ends `protocol_error` with no process

### Requirement: MCP servers of a task
A job naming `agent.mcp_servers` SHALL give every turn of its run those servers and no other, as `--mcp-config` with `--strict-mcp-config` and one `mcp__<server>` entry per server in `--allowedTools`, a token never in an argv; a runner whose CLI gives a turn no MCP servers SHALL refuse such a job before any process starts. A job naming none SHALL get no `--mcp-config` and no `mcp__` entry.

#### Scenario: The turn's servers (step10: TestAgentRunTurnGetsTheTasksMCPServersAndNoOther; agentrun: TestAgentRunMCPServersReachTheJobByTokenFile)
- **WHEN** an `agent.run` task names a server and its Claude `ro` or `rw` turn runs; a task names none
- **THEN** its job names the server's `token_file`, never the token; the runner writes a streamable HTTP config naming that server alone, with its bearer header, to a `0600` file under the run's CLI directory for the life of the process; no argv holds the token
- **AND** the turn's `--allowedTools` holds `mcp__studio-media` with `--strict-mcp-config`, beside `Bash`, `Edit` and `Write` on an `rw` turn and nothing else; a task naming none has no `mcp__` entry

#### Scenario: MCP tools are pre-approved (step9: TestClaudeRunnerPreapprovesTheTurnsMCPServers)
- **WHEN** Claude turns with and without MCP servers run `ro` and `rw`
- **THEN** each server contributes one `mcp__<server>` entry to `--allowedTools` beside `--strict-mcp-config`, the other pre-approved tools are those of the same turn without servers, and a job naming none has no `mcp__` entry

#### Scenario: A runner without MCP (agy: TestAgyGivesNoMCPServersAndRefusesAJobNamingOne)
- **WHEN** an agy job names a server
- **THEN** the turn is refused before any process starts, and the runner registry's MCP CLIs hold Claude's alone

### Requirement: Writable turns
A turn of a run whose stage declares `rw` SHALL run the CLI non-interactively with `Bash`, `Edit` and `Write` pre-approved and no MCP server it was not given, never bypassing permissions: the container is the boundary (ADR 0026). A turn without `rw` SHALL keep its arguments.

#### Scenario: Writable turn replay (step9: TestClaudeRunnerReplaysAWritableTurn)
- **WHEN** the Claude runner plans an `rw` turn over a recorded tool-use capture, then an `ro` turn of the same job
- **THEN** the `rw` command has `--allowedTools` with `Bash`, `Edit` and `Write`, `--strict-mcp-config`, no denied tool and no permission bypass, and classifies as success with its candidate; the `ro` command has neither flag
- **AND** X-59 residual: the replayed capture is `tool-use-ok` (`--allowedTools Read`); the `rw` flags meet the installed CLI first in the first real run

### Requirement: What the writable prompt names
An `rw-main` run's prompt SHALL name its checkout's commit and source (the base branch, or the run whose output it continues, or the run whose partial commit it continues, with that run's cli and model and its base), its protected entries and protected output paths as paths whose change fails the run, and its contract's check argv as one compact JSON array, stating no outcome the check should reach: the stage's guidance states it.

#### Scenario: Prompt names the rules (step10: TestRwTurnMountsTheWholeCheckoutWritable, TestRwCheckoutClonesTheJobCheckoutElseTheBasePin)
- **WHEN** an `rw-main` run is prepared from a run's output; from a base branch; with a check argument holding a space
- **THEN** its prompt names every protected entry and the argv as one JSON array; the commit and that run; the commit and that branch

#### Scenario: Continuation named (step10: TestALimitedRunsPartialIsContinuedByTheNextCandidate)
- **WHEN** an `rw-main` run is prepared from a stopped run's partial commit
- **THEN** its prompt names that run, the partial commit, the base, the cli and model, and says to continue the stopped work

#### Scenario: Protected output paths named (step10: TestRwRunRefusesAChangeToAProtectedOutput)
- **WHEN** an `rw-main` run is prepared with a protected output
- **THEN** its prompt names each path the output changed

#### Scenario: Check outcome left to the stage (step10: TestRwPromptNamesTheCheckWithoutItsOutcome)
- **WHEN** an `rw-main` run is prepared with a check argv
- **THEN** no prompt line naming the argv says the check should pass or fail

### Requirement: Only the terminal event is strict
Every stream line SHALL be checked before dispatch (valid UTF-8, one object with a `type`, no duplicate member, this session's `session_id`, at most 1 MiB). A refused line SHALL add no result, usage, confirmation or progress and SHALL be logged as a warning and skipped, but a refused line that still reads as a `result`, or a `result` of another session, SHALL forbid success.

#### Scenario: Skipped lines (claudecli: TestAnUnreadableOrForeignLineIsSkippedWithAWarning; step10: TestClaudeStreamParity)
- **WHEN** a line of plain text, one the strict decoder refuses, one with no `type` or another session's event precedes a valid result, on the host and in a container; such a line is the whole stream
- **THEN** the turn succeeds with the result's candidate, session and usage, and one warning names each skipped line's reason; `protocol_error` with no session, as for any stream without its terminal event

#### Scenario: A strict terminal event (claudecli: TestARefusedOrForeignResultForbidsSuccess, TestRefusedAndForeignLinesNeverMoveTheStallDeadline)
- **WHEN** a `result` holding a lone surrogate, or another session's `result`, precedes a valid result; such a `result` is the whole stream; refused heartbeats repeat
- **THEN** `protocol_error` with no candidate; no terminal event, session, tokens or cost; `stalled` with no session, model or usage
- **AND** X-46: an endless writer is bounded only by the wall budget, a full disk ending the run `lost`; a line over 1 MiB is skipped

### Requirement: What the review prompt names
An `ro-main` run whose job carries a checkout SHALL name in its prompt the checkout's commit, the run whose output it is, and its `diff_base` as the commit the change is reviewed against, and SHALL carry the patch `git diff --no-renames <diff_base> <commit>` from Faro's clone, since the agent image has no git and a deleted file is absent from the checkout. The prompt SHALL stay within 950000 bytes, below the reviewer CLI's input limit, the patch taking what the rest leaves.

#### Scenario: Review prompt (step10: TestReviewRunReadsTheJobCheckoutReadOnly)
- **WHEN** an `ro-main` run is prepared with a checkout and a diff base, the change deleting one file and editing another
- **THEN** its prompt names the commit, that run and the diff base, and holds the patch: the deleted file's removed lines and the edited file's added ones

#### Scenario: A huge deletion (step10: TestAHugeDeletionReviewPromptStaysBelowTheReviewerInputLimit; worker: TestBudgetSummarisesDeletionsAndNamesWhatDoesNotFit)
- **WHEN** the change deletes many files and adds a file larger than the reviewer's limit
- **THEN** the prompt stays below the limit, names every deleted file without its removed lines, names the oversized file with its line count as omitted, and keeps the source and test hunks whole
- **AND** hunks that only remove lines are listed by path with line counts and the file's mode change, a file's other hunks stay, source and tests (by the weakening check's test-file rule) before other files and the smaller first, and a file that no longer fits is listed as omitted for size
- **AND** the stage inputs are cut at 200000 bytes with the cut named, a prompt that leaves no room for the patch names it omitted for size, and one still over the budget is refused before any container
- **AND** both lists, headings included, are counted before a hunk is kept, so every path is named whenever the lists fit

### Requirement: A home account is checked, never handed over
A Runner whose CLI keeps its account in a home directory SHALL check the account's `token_file` before each turn by its own rule (Codex: the home's `auth.json`, owner-only, a regular file, never a link, a login; agy: the home itself, never a link, never the faro user's own HOME or a parent of it), never read it into a secret, and name the home in the turn's environment instead.

#### Scenario: A login (codex: TestCodexAccountLoginIsCheckedNeverHandedOver)
- **WHEN** a login file is group-readable, a link, not a login or not named `auth.json`
- **THEN** each is refused and no error names a token

#### Scenario: An agy home (agy: TestAgyAccountIsItsHomeCheckedNeverHandedOver; agycli: TestAccountHomeThatHoldsTheFaroUsersHomeIsRefused)
- **WHEN** a home is missing, a file, a link or relative, or is or holds the faro user's own HOME
- **THEN** each is refused and no error names what the home holds; a dedicated home passes

### Requirement: A turn of a second CLI
A turn of the Codex CLI SHALL be one non-interactive invocation with the stage's wire schema as its output schema, the route's model and effort and no sandbox or approval of the CLI's own; its final agent message SHALL be the candidate, its tokens the invocation's usage and its cost null.

#### Scenario: A codex turn (codex: TestCodexCLIPassesTheRunnerSuite, TestCodexTurnCommandPinsRouteAndPermission, TestCodexResumeNamesTheConfirmedThread, TestCodexFinalMessageIsTheCandidate, TestCodexUsageIsRecordedAndCostIsUnknown)
- **WHEN** a route names the Codex CLI for a stage of each permission, a later attempt resumes, and the final message is a result, then a plain sentence
- **THEN** the turn is the same command apart from the model and effort, resumes the thread the first confirmed, yields the result, then neither a result nor a failure; usage has cached input apart and a null cost

### Requirement: A CLI that names its own session
A CLI naming its own session SHALL have its confirmed one resumed, and collection SHALL trust a transcript of it by the runner's own read of that session's record, never by the session the job assigned.

#### Scenario: A thread (codex: TestCodexTranscriptIsTheThreadsRollout, TestCodexRouteRunsAStageThroughTheWorker)
- **WHEN** a stage runs through the worker; the rollout is swapped for a link
- **THEN** the invocation records the CLI's thread and the transcript is that thread's rollout under the home; the swapped one is not trusted

#### Scenario: Typed failures of the message (codex: TestCodexRecordedFailuresAreTyped)
- **WHEN** recorded streams end in a usage limit, a 429, an exhausted quota, a 401 and an expired refresh
- **THEN** the first three are `limit` (429), the others `auth`, each with its terminal event and no reset or window the protocol never stated
- **AND** the protocol has no error code, so the one terminal failure's message is the only text ever read (ADR 0033)

#### Scenario: An input over the CLI's length (codex: TestCodexInputTooLargeIsAProtocolErrorNamingItsCode)
- **WHEN** the CLI refuses a turn because its input exceeds the maximum length, in the terminal failure or only on stderr before exit 1
- **THEN** the failure is `protocol_error` with error code `input_too_large`, so the ladder gates it at once instead of running the same input again

### Requirement: A turn of a third CLI
A turn of the agy CLI SHALL be one print-mode invocation (`--print=`, stream-json in and out) whose prompt is one stream-json user message on stdin, a result with status ERROR a failure carrying its error, with the stage's wire schema as `--json-schema`, the route's model and its effort (`high` by default, never `max`) and a resumed `--conversation`; its structured result SHALL be the candidate and its tokens the usage, with a null cost.

#### Scenario: An agy turn (agy: TestAgyCLIPassesTheRunnerSuite, TestAgyTurnCommandPinsRouteAndPermission, TestAgyEffortIsHighByDefaultAndNeverMax, TestAgyResumeNamesTheConfirmedConversation, TestAgyStructuredOutputIsTheCandidate, TestAgyUsageIsRecordedAndCostIsUnknown)
- **WHEN** a route names agy for a stage of each permission, a later attempt resumes, and the result is structured, then plain
- **THEN** the turn is the same command apart from the model and effort, resumes the confirmed conversation, yields the result, then none; usage has a null cost

#### Scenario: Typed failures and pools (agy: TestAgyRecordedFailuresAreTyped, TestAgyLimitNamesItsPool, TestAgyBrokenRunsAreNoSuccess; agycli: TestStatusCodeIsAWholeNumber)
- **WHEN** recorded streams end in a rate limit, an exhausted quota, a sign-in failure, a locked keyring or a broken stream
- **THEN** the limit ones are `limit` and name the pool of the route's model (Gemini, or Claude and GPT), the sign-in ones `auth`, a broken stream is no success; a status code counts only as a whole number; a limit message that states a reset (Codex: a local clock time or date after "try again at"; agy: a span after "reset after" or "resets in") records it as `resets_at`, one that states none records none
- **AND** the stream states an error as text alone, so one list of fixed phrases is the only text read (ADR 0034)

#### Scenario: Routing (deploy: TestValidateAdmitsAnAgyAccountByItsHome, TestValidateRefusesAnAgyAccountWithoutItsHome, TestNoShippedWorkTypeRoutesToAgy)
- **WHEN** a config names an agy account with and without its home; the shipped work types are read
- **THEN** the home is admitted, a missing one refused; none routes to agy

### Requirement: The Runner port declares its capabilities
A Runner SHALL declare whether its CLI names its own sessions, and each of its turns the account directories to mount, and every Runner SHALL run its CLI through one shared process runner and runtime environment.

#### Scenario: Capabilities (agy: TestAgyCLIPassesTheRunnerSuite, TestRunnersShareOneRuntimeEnvironment, TestRunnerAdaptersRunTheirCLIThroughTheSharedRunner; step10: TestContainerRunsTheRunnersOwnCommand)
- **WHEN** each runner meets the suite; a container runs a runner whose turn names a mount
- **THEN** the declared capabilities hold, one environment is shared, and the container mounts what the turn names
- **AND** agy keeps no transcript record, so a resume of a lost conversation ends `protocol_error`

### Requirement: Window share and pool
A reported window SHALL carry the share used as `used_pct`, 100 × the CLI's `utilization` for it (the event's own, else its `unifiedWindows` entry's) rounded to one decimal, null when the CLI gave none, and SHALL name its pool only when the account meters pools apart: an agy limit SHALL be the rejected window `limit` of the route's model family's pool (`gemini` or `3p`).

#### Scenario: Share and pool (step9: TestRunReportsTheShareOfEachWindowUsed; agy: TestAgyLimitNamesItsPool)
- **WHEN** Claude windows report a utilization of their own, only a unified one, or none; agy limits hit each pool
- **THEN** 84, 102.5 and null with no pool; the `limit` window of the gemini or 3p pool, rejected, with no share

### Requirement: The agy usage probe
The agy adapter SHALL implement the usage probe by running `agy usage --json` in the account's home and reading only `status` and `command.data.groups[].buckets[]`: a bucket's pool is its id up to the first dash, its window its `window`, its share used 100 × (1 − `remaining_fraction`) rounded to one decimal, rejected at no remaining share, and its reset `reset_time` or none while the window has not started; a `disabled` bucket SHALL be allowed with no share and no reset.

#### Scenario: A recorded usage (agy: TestAgyUsageProbeParsesPinnedCaptureAndSetsAccountHome, TestAgyUsageProbePoolsMatchTurnLimitPools)
- **WHEN** the capture of agy 1.5.31 is read
- **THEN** `gemini` weekly is rejected at 100 with its reset, `gemini` 5h allowed with none, `3p` weekly 17.3 with its reset and `3p` 5h 0; the command is `agy usage --json` with the account's home, no auto-update and no host credential; the pools are the ones a turn's limit names

#### Scenario: Failures and odd buckets (agy: TestAgyUsageProbeHandlesEdgeCasesAndTypedFailures)
- **WHEN** the status is not `SUCCESS`, the answer has no command data or no usable bucket, the process fails, or a bucket has an unknown id, a name that is no quota name or a share outside 0..1
- **THEN** the probe fails `refused`, `unreadable` or `unreachable` and stores nothing; the unknown id is kept as data and the unusable bucket dropped

### Requirement: An agy limit states its reset
A limit message of agy that states a span after "reset after" or "resets in" SHALL record `resets_at` at the turn's end plus the span.

#### Scenario: A five-minute limit (agy: TestAgyLimitRecordsResetsInDuration; step12: TestAgyLimitResetsInBlocksUntilResetAndClearsOnSuccess)
- **WHEN** an agy turn ends on "Individual quota reached. ... Resets in 4m44s."
- **THEN** the pool's window `limit` is rejected with that reset, the pool is blocked until it, and a later success clears it

### Requirement: An agy failure is typed from its stderr line
A failed agy turn that its result's error text does not type SHALL be typed from the last stderr line that starts with `AGY_ERROR: ` and holds a JSON object with a `status`, whatever the stream's shape: `status` and `short_error` are classified together. The line SHALL never override a success. With no error text, `status` is the `error_code` and part of a `protocol_error`'s signature.

#### Scenario: A third-party limit and a missing entity (agy: TestAgyErrorOnStderrTypesAThirdPartyLimit, TestAgyErrorIsTheLastLineOfTheRunsOwnStderr, TestAgyNonRetryableErrorNamesItsStatus, TestAgyErrorResultWithoutAReadableLineStaysAProtocolError, TestAgyErrorLineNeverOverridesASuccess)
- **WHEN** a failed turn's stderr ends in a 429 `RESOURCE_EXHAUSTED` line stating "Resets in 4h34m55s", a 404 `NOT_FOUND` line, or an unreadable one
- **THEN** the first is a `limit` on the pool of the route's model with that reset, the second a `protocol_error` whose `error_code` is `NOT_FOUND` and whose signature differs from the unexplained one, the third the unexplained `protocol_error`

### Requirement: A turn of a fourth CLI
An OpenCode turn SHALL be one `opencode run --format json --standalone --model <model>#<effort>` invocation (plus `--session` on a resume) whose every flag the pinned CLI's `run --help` lists, with the prompt and wire schema on stdin and the account's HOME and a config asking no permission and sharing nothing; its last text message as a JSON object SHALL be the candidate, and the summed `step_finish` tokens and `cost` the usage.

#### Scenario: An opencode turn (opencode: TestOpencodeCLIPassesTheRunnerSuite, TestOpencodeTurnCommandPinsRouteAndPermission, TestOpencodeResumeNamesTheConfirmedSession, TestOpencodeTurnRefusesInvalidInvocations, TestOpencodeUsageAndCostRecorded)
- **WHEN** a route names opencode for stages of each permission, a later attempt resumes, a turn takes several steps, and the final message is an object, then plain text
- **THEN** the command differs only by model and effort, a resume names the confirmed session and a stream of another session is a `protocol_error`, the usage and cost are the exact sums, and the plain message is no candidate; an invocation with no agent, MCP servers, a non-native output mode, no model or effort or a bad session id starts no process

#### Scenario: The pinned CLI's flags (opencode: TestOpencodeTurnFlagsAreInThePinnedCLIRunHelp, TestPinnedOpencodeRunHelpMatchesItsCapture)
- **WHEN** a fresh and a resumed turn are planned at every known effort, and the release the image pins runs `run --help`
- **THEN** every flag of every turn is in the recorded help of the pinned version, `--model` ends in `#<effort>` and no `--variant` is passed; the recording lists the flags the real release lists, and a pin with no recording fails

### Requirement: An opencode limit is typed from its answer
A failed opencode turn whose `error` event states a free-quota or rate limit SHALL end `limit` (HTTP 429), one that states a refused key `auth` (HTTP 401) and any other `protocol_error`; a limit answer that states a reset instant or span SHALL record it as `resets_at`, one that states none records none, and no quota is probed.

#### Scenario: Recorded answers (opencode: TestOpencodeLimitAndAuthFailuresAreTyped)
- **WHEN** recorded streams end in "Free usage limit reached", "You've used today's free messages. They reset at <instant>.", "Free usage exceeded", a 401, an unknown model or no terminal event
- **THEN** the first three are `limit` (the second with its reset), the 401 `auth`, the unknown model no limit or auth and no session, the last a partial usage
- **AND** the stream states an error as text alone, so one list of fixed phrases is the only text read (ADR 0036)

### Requirement: A home account is one check
The account of a CLI that keeps its sign-in in a HOME directory SHALL be checked by one worker rule, an absolute clean directory that is no link and holds neither the faro user's HOME nor an ancestor of it, shared by agy and opencode.

#### Scenario: A home (opencode: TestOpencodeAccountIsItsHomeCheckedNeverHandedOver, TestOpencodeAccountHomeIsMountedNeverCopied; agy: TestAgyAccountIsItsHomeCheckedNeverHandedOver)
- **WHEN** a missing, file, link or relative path is named as an account
- **THEN** it is refused without naming what a home holds, and a valid home is mounted read-write and never copied

### Requirement: A turn runs in the job's turn directory
Every Runner SHALL run its turn in the job's turn directory, the task's workdir when it names one and Faro's workspace otherwise; Claude SHALL add the workspace with `--add-dir` when they differ, so its tools still reach `inputs/`.

#### Scenario: A turn in a workdir (step9: TestClaudeRunnerRunsAWorkdirTurnInTheWorkdir; step10: TestAgentRunWorkdirIsTheTurnsWritableDirectory)
- **WHEN** the Claude runner plans a turn of a job naming a workdir, then one that names none
- **THEN** the first runs with the workdir as its directory and `--add-dir <workspace>` and pre-approves `Bash`, `Edit`, `Write`, `WebSearch` and `WebFetch`; the second runs in the workspace and adds no directory

### Requirement: Each run records the faro build that started it
A stage run SHALL record the faro build (version and commit) its `stage_run.started` carried, null for a run started before builds were recorded or not yet started; the run manifest's `faro_revision` is that commit.

#### Scenario: A started run (step9: TestAStartedRunRecordsTheFaroBuildThatRanIt)
- **WHEN** a worker built as version `v1.4.1-0.20261218090000-aaaaaaaaaaaa+dirty` starts a run
- **THEN** the event, the run's `faro_build` and the manifest's `faro_revision` carry that version and commit

### Requirement: An agy limit is known from its usage
An agy failure that is a `protocol_error` with no `AGY_ERROR` status, or a `limit` with no stated reset, SHALL be settled by one `agy usage --json` of its account: a used-up window of the model's pool makes it a `limit` of that pool, reset at the latest of those windows' resets, none when one states none. A watchdog or stopped turn SHALL ask nothing.

#### Scenario: Used-up windows (agy: TestAgyExhaustedWindowsDecideUnexplainedFailuresByPool, TestAgyUsageLimitTextStaysALimitWithOrWithoutAReset; step12: TestAgyUsageLimitFallsThroughOrWaitsForItsReset)
- **WHEN** a five-hour, weekly or other window of the model's pool is used up and the turn ends with no explanation, or on "usage limit" text
- **THEN** the run ends `limit` with the pool's window `limit` rejected, no `http_status` unless the CLI stated one, and the ladder moves to the next candidate or waits for the reset

#### Scenario: No evidence (agy: TestAgyUnexplainedFailureNeedsEvidenceFromItsOwnPool, TestAgyDecidedTurnsDoNotConsultUsage, TestAgyWatchdogEndsSkipUsage)
- **WHEN** only the other pool is used up, the model has no pool, the lookup fails or none is configured, a watchdog ends the turn, or the CLI's own words already decide it
- **THEN** the class stands, with a detail saying why the run failed
