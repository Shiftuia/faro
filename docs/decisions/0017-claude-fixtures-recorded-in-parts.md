# 0017 Step 2 runs in parts; Claude CLI fixtures are recorded locally

## Context
The step 9 runner needs recorded `claude` output, and step 2 also owns a user-unit sandbox spike. The v1 logs that hold rate-limit shapes are not on the Mac, and the sandbox spike needs systemd on Linux. The rule against running agent CLIs from a task exists for agent runs; step 2 is Dima's local recording.

## Decision
- Step 2 part 1 records real `claude -p --output-format stream-json --verbose --json-schema` runs (`--session-id`, then `--resume`), a real tool call, a SIGKILLed run and an invalid-schema failure under `testdata/claude/`; a truncated stream is cut from a real one and labelled derived. Dima allowed these recording runs for this step only.
- `scripts/sanitize-claude-fixture.py` strips machine and proxy details; provenance lives in `acceptance/step2/README.md`.
- Observed: the success path works and `--resume` keeps the session id. After a resume `usage` is per turn while `modelUsage` and `total_cost_usd` are cumulative, so the runner never sums `total_cost_usd` across invocations of one session.
- Auth failure, rate limit, usage limit and the repair trigger were not observed (the proxy on the recording machine accepted bogus credentials; v1 logs are absent). Until their fixtures exist the runner classifies none of them (an unknown shape is `protocol_error`, FR-30), and the `--output-format json` fallback is not ruled out.

## Consequences
- Step 9 starts from the success, resume, tool-use, killed and truncated fixtures and must re-verify the transcript path rule before relying on append-only offsets.
- Step 2 stays open for the missing fixtures; part 2 needs the Linux host.
- Code and tests of this step came from one model family and were reviewed by the same family, by Dima's one-time allowance. The step 9 author should not treat the in-test classifier as evidence about the runner.

## Status
Active
