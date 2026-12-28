# Acceptance tests: step 2 part 1 (Claude CLI fixtures)

`fixtures_test.go` pins `AC-1` to `AC-12` against `testdata/claude/` and this README. Standard library only, no network. The implementing run must not edit this directory.

```
CGO_ENABLED=0 go test ./acceptance/step2/
```

`AC-1` to `AC-5`: shape, session kept on resume, result equals `structured_output`, bad-schema stderr, sanitizing. `AC-6`: this README. `AC-8` to `AC-10`: tool use, killed, truncated. `AC-11`: an in-test classifier says success only for a complete successful structured result, checked with mutations. `AC-12`: no wrong id aliasing.

# Fixture provenance

Recorded 2026-11-30 on macOS with `claude` CLI 2.1.332 (model `claude-sonnet-5-5`). Sanitized by `scripts/sanitize-claude-fixture.py` (init lists emptied, cwd `/work`, sentinel session id, ids and UUIDs replaced; usage and cost untouched). Re-run with `python3 -I scripts/sanitize-claude-fixture.py`.

| File | Produced by |
|---|---|
| `structured-ok.stdout.jsonl` | real: `claude -p <prompt> --output-format stream-json --verbose --json-schema <wire> --session-id <uuid>`; ends in a success `result` with `structured_output` |
| `resume-ok.stdout.jsonl` | real: the same flags with `--resume <uuid>` instead of `--session-id` (repair-turn path) |
| `tool-use-ok.stdout.jsonl` | real: the `structured-ok` flags plus `--allowedTools Read --max-turns 6`, in a directory holding `hello.txt` (one line, "hello from fixture"); the model calls `Read`, then `StructuredOutput` |
| `killed.stdout.jsonl` | real: the `structured-ok` flags without `--allowedTools` but a different prompt (count slowly 1 to 200, no tools); SIGKILL about 4 s after start, 4 events, no `result` event. Exit 137 (128 + 9) is the killing harness's recorded status, not stored in the fixture |
| `truncated.stdout.jsonl` | derived, not a real CLI output: `structured-ok` cut mid-line, no final newline |
| `bad-schema.stderr` | real: `--json-schema '{"type":"bogus"}'` exits `1` before any event; stdout is empty |

## Part 2 (Linux host, 2026-11-30, `claude` 2.1.332, Randy)
Same flags and sanitizer; `SessionStart` hook events and the `commands` list of `commands_changed` removed (host-specific).

| File | Produced by |
|---|---|
| `sigterm.stdout.jsonl` | real: a long text reply, SIGTERM 5 s after `init`; exit 143, no `result`, the stream ends on a complete line |
| `sigint.stdout.jsonl` | real: the same with SIGINT; **exit 0** and a `result` `error_during_execution`, `is_error: true`, `terminal_reason: aborted_streaming` |
| `auth-401.stdout.jsonl` | real: empty throwaway config dir, bogus API key, no proxy; exit 1; `assistant.error: authentication_failed`, `result` subtype `success` with `is_error: true`, `api_error_status: 401` |
| `impossible-schema-ok.stdout.jsonl` | real: a schema the task cannot honestly meet (61 "first 60 primes", a const checksum); the CLI still returns a schema-valid success, so the repair trigger is not reachable from the CLI's own schema check |
| `malformed-midstream.stdout.jsonl` | derived: `structured-ok` with a half line inserted before line 3 |
| `v1-five-hour-429.stdout.jsonl` | from-v1-log (shuffler v1, 2026-11): `init`, then `rate_limit_event` `rejected`/`five_hour` with `resetsAt`, `assistant.error: rate_limit`, `result` `is_error`, 429 |
| `v1-auth-403-cloudflare.stdout.jsonl` | from-v1-log: `authentication_failed`, 403 with a Cloudflare page title |
| `v1-org-disabled-403.stdout.jsonl` | from-v1-log: `assistant.error: oauth_org_not_allowed`, 403 |
| `v1-seven-day-warning-ok.stdout.jsonl` | from-v1-log: `rate_limit_event` `allowed_warning`/`seven_day`, then a success (result text removed) |
| `result-after-background-exit-1.stdout.jsonl` | derived (task 3237): `structured-ok`, then a task notification and a second turn of the session calling `StructuredOutput` again, ending in a second success `result` (`result_index: 1`); replayed with exit 1 and empty stderr, as live #3157 ended. The live stream was not readable where this was written: the continuation's shape is unverified |
| `result-then-empty-results-exit-1.stdout.jsonl` | derived (task 4331): `result-after-background-exit-1` with `num_turns` 27 and 3, then two results of the session with `subtype: success`, `num_turns: 0`, an empty `result` and no `structured_output`, as live #4174 ended (exit 1). The empty results' other members are not from the live stream |
| `documented-tool-heartbeat.stdout.jsonl` | Synthetic `tool_progress` event with `heartbeat: true` written from the Claude Agent SDK's documented `SDKToolProgressMessage` shape. No CLI capture was used. |

v1 excerpts keep `init` and the final events only. Rules for step 9: success is `is_error: false` with `structured_output`, never the `subtype` or exit status alone; a limit's reset comes from `resetsAt`, never the text.

## Cost across a resume
`usage` is per turn, while `modelUsage` and `total_cost_usd` are cumulative for the session. Sum `usage` per invocation; never sum `total_cost_usd` across invocations of one session.

## Transcript path rule (unverified)
Observed once on this machine, not verified from the repo: `<config dir>/projects/<cwd with "/" and "." replaced by "-">/<session-id>.jsonl`, and `--resume` appends to the same file. Re-verify before relying on append-only offsets.

## Not recorded
- **Invalid `structured_output` from the CLI.** The CLI enforces the schema itself (part 1 and `impossible-schema-ok`); a repair can only follow Faro's own checks.
- **A real malformed mid-stream line.** Not provoked; `malformed-midstream` is derived.
