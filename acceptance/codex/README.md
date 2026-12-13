# Codex runner acceptance (task 882)

Run `go test -count=1 ./acceptance/codex` on Linux. The code author leaves this suite intact.

| Criterion | Pinned behavior |
|---|---|
| AC-1 | The Codex Runner adapter (adapters/codexcli) passes `worker/runnertest` (declaring the Codex gaps: no windows, no machine reset, its own thread, a home credential). A turn is `codex exec --json` with the route's `--model`/`-m` and `-c model_reasoning_effort=<effort>`, `--output-schema` holding the job's wire copy, `--skip-git-repo-check` and `--dangerously-bypass-approvals-and-sandbox` for every permission (no `--sandbox`, `--full-auto` or approval flag), the prompt on stdin or as the last argument, in the workspace. A resume is `exec ... resume <thread>`. The final agent message is the candidate. A codex route runs through the worker's registry; the agent image installs `@openai/codex@${CODEX_VERSION}`. |
| AC-2 | `token_file` is the account's `<CODEX_HOME>/auth.json`: checked, never a secret. The turn sets `CODEX_HOME` to that home and inherits no host key or home. In the container the home is mounted read-write at its own path and a login refresh lands in the account's file; no copy exists under the run's paths. Recorded usage-limit, 429 and quota captures are `limit` (429 where the stream says it); 401 and an expired refresh are `auth`. Routing failover is pinned in `step12` (`codex_failover_test.go`). |
| AC-3 | Usage from `turn.completed`: input without cached input, cached input as cache reads, output; cost and reported total null. The transcript is the thread's rollout under `<CODEX_HOME>/sessions`, re-read only for that thread and never through a symlink. |

Task 15832 (`rollout_limits_test.go`): `codex exec --json` carries no rate limits; the `token_count` snapshots the turn appends to its thread's rollout do. The last snapshot this turn appended becomes `five_hour` (primary, 300 min) and `seven_day` (secondary, 10080 min) windows with `used_pct` and `resets_at`, `allowed` below 100 % and `rejected` at 100 %; a resumed turn that appended none reports none. `testdata/codex/*.rollout.jsonl` follow Codex 0.172.0's rollout shape, read from the installed binary's schema strings, not recorded from a real turn.

The fake `codex` (`testdata/fake-codex`) is the only CLI on the test PATH: it replays `testdata/codex/*.stdout.jsonl`, names its own thread per process, keeps a rollout per thread and resumes only a thread whose rollout exists. `testdata/fake-podman` runs an exec'd command on the host with only the exec's variables. The captures follow the `codex exec --json` event shapes (`thread.started`, `turn.completed`, `turn.failed`, `error`, `item.completed`); no Codex CLI was installed where they were written, so the first real run re-records them.

`realproc_test.go` (tag `realproc`) runs one real turn when `CODEX_HOME` names a logged-in home, `FARO_CODEX_REALPROC_MODEL` its model and `codex` is on PATH, and checks a valid `result.review.v1`.
