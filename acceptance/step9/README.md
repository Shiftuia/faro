# Step 9 Claude runner acceptance

Run `go test -count=1 -v ./acceptance/step9` on Linux. The code author leaves this suite intact.

| Criterion | Pinned behavior |
|---|---|
| AC-1 | Replay the success, tool-use, resume, impossible-schema, interrupted, malformed, and bad-schema fixtures. Success requires an explicit false `is_error` and structured output. Unknown terminal shapes fail with `protocol_error`. |
| AC-2 | Classify recorded 401 and 403 as `auth` and the five-hour 429 as `limit`. Take the reset from `resetsAt`. Surface the seven-day warning on a successful result. |
| AC-3 | Repair only a successful CLI turn with absent or invalid Faro output, by resuming once with typed validator errors. A second rejection ends `invalid_output`. Preserve raw invocation evidence. |
| AC-4 | Issue a native session handle for a fresh invocation, persist the handle, and use it to resume from a new worker. |
| AC-5 | Record per-turn usage and exact, non-overlapping cost across a resume. The recorded cumulative totals are 0.08004 and 0.0831904 USD. |
| AC-6 | Report the native transcript's path, hash, byte length, and append offsets, or null if absent. |
| AC-7 | Select the Claude runner by identity and validate subscription credential mode independently. |
| AC-8 | Pass the prepared prompt on stdin in the pinned order, report its hash, and request native schema output. |
| AC-9 | Stop and reap the process on stall, wall-budget, and exit-grace watchdogs. Pin the on-disk cause, worker collection, systemd backstop, and L-4 restart outcome. |

The fake `claude` is the only executable on the test PATH. It replays verbatim fixture bytes with scripted exit codes, captures its invocation, and simulates occasional events, silence, a hanging exit, and native transcript appends. The tests use the worker's Process, Systemd, and State ports and the run files. They need no network, real agent CLI, or real systemd.

The recorded seven-day warning has no structured body. The exact replay pins the warning and the missing candidate. A second replay adds the valid research body to the terminal event and pins the warning alongside success. The fake's append behavior pins Faro's pointer accounting. Real transcript append behavior remains a host verification item.

E3 adds `writable_turn_test.go`: an `rw` job's turn replays the real `tool-use-ok` capture. The runner adds `--allowedTools` with `Bash`, `Edit` and `Write` and `--strict-mcp-config`, and an `ro` turn keeps today's argv. No rw capture exists yet; the first real run records one (`scripts/sanitize-claude-fixture.py`).

`simplify-containers`: no turn passes `--disallowedTools`; a job whose `agent_spec.permissions` holds `web` (`contract.PermissionWeb`) adds `WebSearch` and `WebFetch` to `--allowedTools`. The skipped-line rule is pinned in `adapters/claudecli` (`strict_stream_test.go`), whose streams are the `structured-ok` capture with one line put in front. A skipped line is a `slog` record at WARN on the default logger with message `claude_stream_line_skipped`; the test replaces the default logger's handler while it runs.

Task 3237 adds `exit_after_result_test.go`: the last `result` of the session decides. A success with structured output stands whatever the exit status. A nonzero status is a WARN record with an attribute whose key names the exit. Every `protocol_error` names in its `validator_errors` which check failed and the exit status. The stream is the derived `result-after-background-exit-1` capture.

Task 4331 adds `empty_results_test.go` with the derived `result-then-empty-results-exit-1` capture: a result with `num_turns: 0`, an empty `result` and no or a null `structured_output` decides nothing, so the last result carrying output stands whatever the exit status, and ignoring empty results logs one WARN record or more beyond those of the stream without them. With only empty results there is no candidate; the run ends `invalid_output` after its repair or `protocol_error` with its reason. Empty results after a typed failure or an error result leave that outcome as it was. Task 5844 adds `repair_bound_test.go`: the repair prompt after an output over a schema's `maxLength` or `maxItems` names the bound's value beside that violation's path and keyword (a member of its JSON record, or on its line), for `result.triage.v1` and the shipped `faro/result.implement.v4`.

The pre-implementation binding returns a missing-runner error. Once the adapter package exists, the suite uses a Go overlay for its constructor binding and runs the same assertions against the production port.

Task 8796 adds `previous_failure_detail_test.go`: a job's `previous_failure_detail` appears in the prompt as written (quotes and line break unescaped), after the stage inputs that name `previous_failure`.

Task 60599 adds `transcript_store_test.go`: a worker given a transcript store (`Dependencies.Transcripts`) moves the native transcript and each `inv-<n>.stdout` into it at collection, and the end report points at the object. The suite `acceptance/transcripts` pins the store.
