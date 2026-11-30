# Acceptance tests: step 2 part 1 (Claude CLI fixtures)

Tests in `fixtures_test.go` pin `AC-1` to `AC-7` against `testdata/claude/` and `docs/status.md`. Standard library only, no network. The implementing run must not edit this directory.

```
CGO_ENABLED=0 go test ./acceptance/step2/
```

`TestAC1` to `TestAC5` check the fixtures (shape, session id kept on resume, result text equals `structured_output`, bad-schema stderr, sanitizing). `TestAC6` checks this README. `TestAC7` checks that the status Next list still names step 2 part 2 and the sandbox spike.

# Fixture provenance

Recorded 2026-11-30 on macOS with `claude` CLI 2.1.332 (model `claude-sonnet-5-5`), real runs. Sanitized by `scripts/sanitize-claude-fixture.py`: machine-specific `init` lists emptied, `cwd` set to `/work`, session id replaced by `00000000-0000-4000-8000-0000000000a1`, message and tool ids, other UUIDs, the socket path and the proxy model-name field replaced. Event order, usage, cost and typed result fields are untouched. Re-run with `python3 -I scripts/sanitize-claude-fixture.py`.

| File | Produced by | Proves |
|---|---|---|
| `structured-ok.stdout.jsonl` | `claude -p <prompt> --output-format stream-json --verbose --json-schema <wire> --session-id <uuid>` | The terminal `result` event (`success`, `is_error: false`) carries `structured_output`, `usage`, `total_cost_usd`, `session_id`, `num_turns`. |
| `resume-ok.stdout.jsonl` | the same flags with `--resume <uuid>` instead of `--session-id` | `--resume` keeps the session id and returns a fresh terminal `result` (the repair-turn path). |
| `bad-schema.stderr` | `--json-schema '{"type":"bogus"}'` | An invalid wire schema exits `1` before any event; the message is on stderr and stdout is empty. |

## Cost and usage across a resume
In `resume-ok`, `usage` is per turn (output_tokens 74), while `modelUsage` and `total_cost_usd` are cumulative for the session (output 148; cost 0.08004 plus 0.0031504 is 0.0831904). A runner must sum `usage` per invocation and must not sum `total_cost_usd` across invocations of one session, or it double counts.

## Transcript path rule
Observed once on this machine, unverified from the repo, and not copied: `<CLAUDE_CONFIG_DIR or ~/.claude>/projects/<cwd with "/" and "." replaced by "-">/<session-id>.jsonl`. For a cwd under `/tmp` on macOS the directory starts with `-private-tmp-`. A `--resume` run appends to the same file. Re-verify before relying on append-only offsets.

## Not recorded
- **Rate-limit and usage-limit (`limit`) and `auth` terminal shapes.** No earlier logs were available, and an empty `CLAUDE_CONFIG_DIR` did not fail auth here (credentials came from elsewhere), so no auth fixture could be made without breaking the real login. The runner must not classify `limit` or `auth` until these exist; an unknown shape is a protocol error.
- **Missing or invalid `structured_output` (the repair trigger).** The CLI enforced the schema itself in every run; no invalid-output terminal event was seen.
- **Tool use, a truncated or malformed stream, a killed process.** Not recorded.
- **The user-unit sandbox spike** (part 2) needs Linux with systemd; it was not run on macOS.
