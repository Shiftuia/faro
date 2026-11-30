# 0017 Step 2 runs in parts; Claude CLI fixtures are recorded locally

## Context
The step 9 runner needs recorded `claude` output, and step 2 also owns a user-unit sandbox spike. The v1 logs that hold rate-limit shapes are not on the Mac, and the sandbox spike needs systemd on Linux. The rule against running agent CLIs from a task exists for agent runs; step 2 is Dima's local recording.

## Decision
- Step 2 part 1 records real `claude -p --output-format stream-json --verbose --json-schema` runs (`--session-id`, then `--resume`) and an invalid-schema failure under `testdata/claude/`. Dima allowed that recording run for this step only.
- `scripts/sanitize-claude-fixture.py` strips machine and proxy details; provenance lives in `acceptance/step2/README.md`.
- Observed: the success path works and `--resume` keeps the session id. After a resume `usage` is per turn while `modelUsage` and `total_cost_usd` are cumulative, so the runner never sums `total_cost_usd` across invocations of one session.
- The repair trigger, limit, auth, tool-use, truncated-stream and killed-process shapes were not observed. Until their fixtures exist the runner classifies none of them (an unknown shape is `protocol_error`, FR-30), and the `--output-format json` fallback is not ruled out.

## Consequences
Step 9 starts from the success and resume fixtures and must re-verify the transcript path rule before relying on append-only offsets. Step 2 part 1 stays open for the missing fixtures; part 2 needs the Linux host.

## Status
Active
