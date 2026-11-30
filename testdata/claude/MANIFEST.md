# Claude CLI fixtures (step 2 spike, D-038)

Recorded 2026-11-30 on macOS with `claude` 2.1.332 (model `claude-sonnet-5-5`), real runs, sanitized by `scripts/sanitize-claude-fixture.py` (machine-specific `init` lists emptied, `cwd` = `/work`, session id replaced by `00000000-0000-4000-8000-0000000000a1`). Event order, usage, cost and typed result fields are untouched.

| File | Invocation | Proves |
|---|---|---|
| `structured-ok.stdout.jsonl` | `claude -p <prompt> --output-format stream-json --verbose --json-schema <wire> --session-id <uuid>` | Terminal `result` event (`subtype: success`, `is_error: false`, `terminal_reason: completed`) carries `structured_output`, `usage`, `total_cost_usd`, `session_id`, `num_turns`. |
| `resume-ok.stdout.jsonl` | same flags with `--resume <uuid>` instead of `--session-id` | `--resume` keeps the session id, appends to the same native transcript, and returns a fresh terminal `result` (repair-turn path). |
| `bad-schema.stderr` | `--json-schema '{"type":"bogus"}'` | Invalid wire schema exits `1` before any event, message on stderr only (stdout empty). |

Native transcript (observed once on this machine, not copied or committed, so unverified from the repo; step 9 must re-verify before relying on append-only offsets): `<CLAUDE_CONFIG_DIR or ~/.claude>/projects/<cwd with "/" and "." replaced by "-">/<session-id>.jsonl`; for a cwd under `/tmp` on macOS the directory name starts with `-private-tmp-` (`/tmp` resolves to `/private/tmp`). A `--resume` run appends to the same file.

## Usage and cost across a resume
In `resume-ok`, `usage` is per-turn (output_tokens 74), while `modelUsage` and `total_cost_usd` are cumulative for the session (output 148; cost 0.08004 + 0.0031504 = 0.0831904). Step 9 must sum `usage` per invocation and must not sum `total_cost_usd` across invocations of one session (double count).

## Sanitizing
Also replaced: message/tool ids (`msg_*`, `toolu_*`), other UUIDs, `messaging_socket_path`, the proxy model-name field. Re-run with `python3 -I scripts/sanitize-claude-fixture.py`.

## Not recorded (open, tracked in `docs/status.md`)
- **Rate-limit (`limit`) and `auth` terminal shapes.** v1 logs are not on this machine (decided with Dima 2026-11-30: deferred). An empty `CLAUDE_CONFIG_DIR` did **not** fail auth here (credentials came from elsewhere), so no auth fixture could be produced without breaking the real login. Step 9 must not classify `limit`/`auth` until these fixtures exist (FR-30: unknown shape is `protocol_error`).
- **Missing/invalid `structured_output` (repair trigger).** The CLI enforced the schema on its own in every run; no invalid-output terminal event was observed, so the repair fixture is a hand-built variant, not recorded.
- **User-unit sandbox spike** (needs Linux systemd; not run on macOS).
