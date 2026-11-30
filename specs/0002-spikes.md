# Spec 0002: Claude CLI fixtures (step 2, part 1)

- **Phase / Step:** Ф3 step 2 (`0002-spikes`), parallel, needs nothing. This run does the Claude CLI half; rate-limit fixtures and the user-unit sandbox spike stay open.
- **References:** [docs/ARCHITECTURE.md](../docs/ARCHITECTURE.md) §3 structured output, §8 test seams; [docs/SPEC.md](../docs/SPEC.md) FR-30; D-038; `testdata/claude/MANIFEST.md`.
- **Kill metric / date:** the `acceptance/step2` cases and `make check` pass after `go clean -testcache` by 2026-12-07; otherwise step 9 falls back to `--output-format json`.

## Scope
Verify on the real CLI that the primary path in ARCHITECTURE §3 works (`stream-json` + `--verbose` + `--json-schema` + `--session-id`, and `--resume`), and record sanitized fixtures for the step 8/9 fake CLI. No production Go code: fixtures, one sanitizer script, this spec. Result: **the success path of the primary mode passes** (one run per mode). The repair trigger (invalid `structured_output`) and stall behaviour were not observed, so the `--output-format json` fallback is not ruled out for those; step 9 decides after the remaining fixtures.

## Acceptance Criteria
- **AC-1:** `testdata/claude/structured-ok.stdout.jsonl` is newline-delimited JSON whose first event is `system/init` with `session_id` and whose last event is `type: result`, `subtype: success`, `is_error: false`, with `structured_output` an object, `usage`, numeric `total_cost_usd` and the same `session_id`.
- **AC-2:** `testdata/claude/resume-ok.stdout.jsonl` has the same shape and the **same** `session_id` as AC-1 (resume keeps the session).
- **AC-3:** `result.result` equals the JSON text of `result.structured_output` in both result events (the runner may validate either, they must agree).
- **AC-4:** `bad-schema.stderr` is non-empty and names `--json-schema`; the manifest records exit code `1` with empty stdout.
- **AC-5:** No fixture contains a home directory, user name, MCP/tool-list names, proxy or provider ids, socket path or real session id; `init` list fields are empty arrays.
- **AC-6a:** `MANIFEST.md` states that `total_cost_usd` is cumulative across a resume while `usage` is per-turn.
- **AC-6:** `MANIFEST.md` lists every fixture, the CLI version, the transcript path rule, and every shape **not** recorded (`limit`, `auth`, invalid `structured_output`, sandbox).
- **AC-7:** `docs/status.md` shows step 2 as in progress with the open parts; D-038 status is updated in the same commit.
