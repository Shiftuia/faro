# agy runner and the shared CLI process runner (task 2331)

Run `go test -count=1 ./acceptance/agy` and `go test -count=1 -run 'Agy' ./acceptance/deploy` on Linux. The code author
leaves this suite intact. Every criterion below is AC-1 of the task.

| Brief item | Test | Pinned behaviour |
|---|---|---|
| Shared runner | TestRunnerAdaptersRunTheirCLIThroughTheSharedRunner, TestRunnersShareOneRuntimeEnvironment | `adapters/claudecli`, `codexcli` and `agycli` call `worker.RunCLI` and read `worker.RuntimeEnv`; none calls `worker.Supervise`, sets `Setpgid` or declares its own `runtimeEnv`. `worker.RuntimeEnv` is the former list; Claude and Codex turns inherit exactly it. |
| Port capabilities | `worker/runnertest` (capabilities subtest), all three suites | `Runner.NamesOwnSessions()` and `Turn.Mounts()` are on the port: Claude false and no mounts, Codex true and its CODEX_HOME, agy true and its home. New gap `Record`: no transcript, no pre-resume check. |
| agy turn | TestAgyCLIPassesTheRunnerSuite, TestAgyTurnCommandPinsRouteAndPermission, TestAgyResumeNamesTheConfirmedConversation, TestAgyShippedGeminiRouteOmitsEffortFlag, TestAgyEmptyEffortIsRefusedBeforeStarting, TestAgyServesOnlyTheGeminiFamily | `agy --print=` with `--input-format stream-json` and `--output-format stream-json`, `--json-schema` holding the job's wire copy (string or file), the route's `--model` and `--effort` (omitted when `none`, which the shipped catalog resolves every Gemini route to), `--dangerously-skip-permissions`; never `--sandbox`, `--continue`/`-c`, remote flags. Resume is `--conversation <id>`. Env: `HOME=<account home>`, `AGY_CLI_DISABLE_AUTO_UPDATE=true`; it inherits `worker.RuntimeEnv` less HOME. Empty effort is `ErrRefused` before any process. |
| Prompt on stdin (task 3433) | TestAgyPromptIsOneStreamJSONMessageOnStdin, TestAgyResumedTurnFeedsItsPromptOnStdin, TestAgyRecordedPrintStreamSucceeds | agy's `-p`/`--print` takes a value, so no flag ever follows a bare `-p`/`--print` (the fake refuses that as agy 1.5.25 does, exit 2) and no argument carries the prompt. Stdin is exactly one JSON line, `{"event":"user","message":{"content":<prompt>}}` (content a string or one text part), carrying the prompt verbatim; fresh and resumed turns alike. A stream of the result event alone succeeds. |
| ERROR results (task 3433) | TestAgyErrorResultIsAFailureWithItsReason | A `status: ERROR` result is a failure at exit 0 or not, never a candidate; its `error` is the failure's `error_code` whole when printable within 64 bytes, and `error_code` never breaks that bound (a longer text stays in the run's stdout capture). |
| Result and usage | TestAgyStructuredOutputIsTheCandidate, TestAgyUsageIsRecordedAndCostIsUnknown | The `result` event's `structured_output` is the candidate; SUCCESS without it is neither candidate nor failure. Usage: `input_tokens`, `cache_read_tokens` apart, `output_tokens`, `thinking_tokens` as reasoning; cost null. The session is the `conversation_id` of `init` and `result`; a mismatch is a protocol error. |
| Typed failures and pools | TestAgyRecordedFailuresAreTyped, TestAgyLimitNamesItsPool, TestAgyBrokenRunsAreNoSuccess | A `status: ERROR` result's `error` text is read by one classifier: quota and 429 are `limit` (429), a missing sign-in and a locked keyring `auth` (401). A limit adds one rejected limit window of the pool `gemini`, however the route spells the model, with one signature. The usage reply's other groups are dropped. |
| Account | TestAgyAccountIsItsHomeCheckedNeverHandedOver, TestAgyAccountHomeIsMountedNeverCopied, TestAgyEachTurnUsesItsOwnAccountsHome, TestValidateAdmitsAnAgyAccountByItsHome, TestValidateRefusesAnAgyAccountWithoutItsHome | `token_file` is the account's HOME: an existing directory, never a link or file, yielding no secret. A container mounts it read-write at its own path (ADR 0033) and nothing of it is copied. `faro config validate` accepts it and refuses a missing home naming the account's `token_file`. |
| Routing and image | TestNoShippedWorkTypeRoutesToAgy, TestAgentImagePinsAgyByDigest (`acceptance/deploy`) | `agy` is a cli key; no shipped work type or default route names it. The agent image downloads agy at `ARG AGY_VERSION` exactly as `acceptance/deploy/testdata/upstream.toml`'s agent row states (sha512), checks it, installs `/usr/local/bin/agy`. |

## Captures

`testdata/agy` follows the event shapes of the publisher's headless-mode page
(antigravity.google/docs/cli/headless, read 2026-12-07): `init`, `step_update` and `result` with `conversation_id`,
`status`, `structured_output`, `error` and `usage`. `unknown-model` is that page's own example. The limit and sign-in
`error` texts are not documented and no CLI ran where they were written, so the first real run re-records them on the
host: `agy --print= --input-format stream-json --output-format stream-json --json-schema '{"type":"object"}' --model
<model> --dangerously-skip-permissions < prompt.jsonl > testdata/agy/<name>.stdout.jsonl`, where
`prompt.jsonl` is the one user message line, the conversation id then replaced by the fixture's. `print-stream-ok` and
`stream-input-error` follow the result events agy 1.5.25 gave on the host (task 3433); the latter's input was a line
without `event`. The fake (`testdata/fake-agy`) replays them, names its own conversation per process and resumes only
one it has a mark of under its HOME; `testdata/fake-podman` runs an exec'd command with only the exec's variables.

Task 23752 (`limit_reset_test.go`): `quota-exhausted` now carries agy's own exhaustion text, "You have exhausted your quota on this model." (read from the agy 1.5.25 binary's strings), which states no reset and records none. `capacity-exhausted` carries the model service's text, "You have exhausted your capacity on this model. Your quota will reset after 3h12m5s." (the phrase agy's own quota pattern matches; not recorded from a real turn, so the first real limit re-records it with the command above): that span from the turn's end is the failure's and the pool window's `resets_at`.

Task 61024 (`agy_error_test.go`): the changelog inside the host's agy binary (read with `strings`; agy was never run) says a turn ended by an
agent or model API failure exits 3, gives its result `finished_reason: "error"` and prints one `AGY_ERROR: {json}`
line on stderr (`short_error`, `status`, `error_code`, `code_kind`, `retryable`, `error_id`). `agy-error-3p-limit`
and `agy-error-not-found` pair a `.stdout.jsonl` whose result has `status: ERROR`, `finished_reason: error` and no
`error` with the `.stderr` line the task quotes from the host (2026-12-15: the third-party 5-hour 429 on
claude-sonnet-5-5, and 404 NOT_FOUND on a review rerun); the elided members are this suite's `error_id`. The stdout
was not kept, so the first real AGY_ERROR run re-records it with the command above, `2>` the `.stderr` file. Pinned:
the last AGY_ERROR line of the run's own stderr types an error result that carries no text through the one
classifier (429 a limit on the pool `gemini`, reset by its "Resets in"); a non-retryable one names its status in
`error_code` and leaves the shared protocol-error signature; a missing, truncated or non-object line, or limit words
outside it, keep today's protocol error; a success stays one whatever stderr warned.

For task 82227 the original stdout and stderr of #82111 were unavailable.
`usage-gemini-5h-derived.json` uses the bucket values reported for that task in the
shape of the recorded `agy usage --json` reply `usage-v1.5.31.json`.
`quota_outcome_test.go` derives missing or changed result events from
`agy-error-3p-limit` and varies the usage buckets to exercise overlapping windows.
Only the original stderr and the unchanged weekly usage reply are captures.
