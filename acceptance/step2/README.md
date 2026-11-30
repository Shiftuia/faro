# Acceptance tests: step 2 part 1 (Claude CLI fixtures)

`fixtures_test.go` pins `AC-1` to `AC-12` against `testdata/claude/` and `docs/status.md`. Standard library only, no network. The implementing run must not edit this directory.

```
CGO_ENABLED=0 go test ./acceptance/step2/
```

`AC-1` to `AC-5`: shape, session kept on resume, result equals `structured_output`, bad-schema stderr, sanitizing. `AC-6`: this README. `AC-7`: status Next names step 2 part 2 and the sandbox. `AC-8` to `AC-10`: tool use, killed, truncated. `AC-11`: an in-test classifier says success only for a complete successful structured result, checked with mutations. `AC-12`: no wrong id aliasing.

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

## Cost across a resume
`usage` is per turn, while `modelUsage` and `total_cost_usd` are cumulative for the session. Sum `usage` per invocation; never sum `total_cost_usd` across invocations of one session.

## Transcript path rule (unverified)
Observed once on this machine, not verified from the repo: `<config dir>/projects/<cwd with "/" and "." replaced by "-">/<session-id>.jsonl`, and `--resume` appends to the same file. Re-verify before relying on append-only offsets.

## Not recorded
- **Auth failure.** This machine's proxy accepted bogus API key and token overrides, so a real 401 was not reproducible.
- **Rate limit and usage limit.** Deferred: v1 logs are absent. Until recorded, an unknown shape is a protocol error.
- **Invalid `structured_output` (the repair trigger).** The CLI enforced the schema itself in every run.
- **SIGTERM or interrupt, and a malformed mid-stream line.** Not recorded.
- **The user-unit sandbox spike** (part 2) needs Linux with systemd; not run on macOS.
