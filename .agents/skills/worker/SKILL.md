---
name: worker
description: Use when changing or debugging the worker package, stage-run Prepare, run-directory files, the unit spawn and the spawn mutex, systemd job reconciliation, the crash-only daemon start, stop handling, collection of a finished unit, worker exec, the repair turn, the Claude runner (its classification, watchdogs, cost and transcript), manifests, or the dispatch runner.
---
# The worker

The rules are in `docs/SPEC.md` ("Worker, systemd and run files", "Recovery summary", FR-28 to FR-38, FR-95 to FR-101, FR-106 to FR-109), ADR 0018, ADR 0020, ADR 0025, ADR 0026 and ADR 0010.

Step 10 replaces linked agent worktrees with independent pinned checkouts and executes each agent run and its repair in one rootless Podman container. The linked-checkout routines below describe the current implementation.

## Shape
| File | Holds |
|---|---|
| `worker/worker.go` | the ports (`State`, `Systemd`, `Process`, `Dependencies`), `Handle`, the run view, the per-run spawn mutex |
| `worker/start.go` | the `start_job` handler: spawn and following the unit; a later attempt goes to the drain |
| `worker/stop.go` | the `stop_job` handler and the drain it shares with a restarted start, which first collects a result it finds |
| `worker/unit.go` | probes of a unit (`ListJobs` then `GetUnit`, or `GetUnit` alone) and the `liveness_query_failed` alert |
| `worker/prepare.go`, `worker/stage.go` | temp directory, prompt, `job.json`; the `StageAdapter` per kind |
| `worker/dirs.go` | which directories the worker may write into, and who owns a workspace or temp directory |
| `worker/repo.go` | the fetch and pins of a Prepare, `RepoCheckout` of the read-only workspaces, the repo contract at its pin, the temp root it chooses, the git runner |
| `worker/collect.go` | the evidence of a finished unit, its precedence, and the end report |
| `worker/report.go` | report envelopes, `stage_run.started`, the manifest |
| `worker/startup.go` | `Startup`: manifests of ended runs written again |
| `worker/exec.go` | `Exec`, the payload inside the unit, its turns, and the closing of a run directory to it |
| `worker/repair.go` | what Faro refuses in a successful turn, and the repair invocation and prompt |
| `worker/capture.go` | the run files a CLI's streams are written to as they arrive, with their digests and sizes |
| `dispatch/runner.go`, `dispatch/serve.go` | `Runner.Send` (a stop cancels the run's in-flight start context) and `Serve`, the loop over due job commands |
| `cmd/faro/daemon.go` | `runDaemon`: writer, broker, worker and dispatch composed over the host ports |
| `cmd/faro/payload.go` | `faro worker exec <run dir>`: the payload composed over the Claude runner and core's result rules |
| `adapters/claude` | the `Process` port for the Claude CLI: `claude.go` (the host process, over `internal/claudecli`), `identity.go`, `transcript.go` |
| `internal/claudecli` | the Claude CLI's argv, stream (every line, blank ones too, goes through the strict decoder; a line longer than 1 MiB is no event), watchdogs and cost accounting, shared with `adapters/podman` (ADR 0025) |

`cmd/faro serve` wires the production `Systemd` port (`adapters/systemd`, step 10b, ADR 0027) and an `Instructions` that resolves each job's own role, stage guidance and skills at its `job.Spec.Agent.AgentSkillsCommit`, never this daemon's own startup ref (`cmd/faro/serve.go`, K-93), and enables broker `hostres` alongside `none` (step 10b AC-4). Without a real `Systemd` port, `runDaemon` falls back to `runAPI` instead: startup recovery and the API only, no scheduler, capacity pass or dispatch, so no run is ever created; that is only how a daemon configured with broker `none` and no host ports still runs today. `runDaemon` otherwise fills a missing `Checkout` with `worker.IndependentCheckout`. From the module the worker imports only `broker`, `contract` and `contract/decode`; `State` is satisfied by the engine.

## Rules that are easy to break
- The worker never requests, observes or releases capacity. It reads `State.BrokerRun`, starts only a run observed `held`, and gets the unit from `broker.Launcher`. The engine's pass releases.
- `job.json` is written last, under the spawn mutex: it is what "prepared" means, and a stop that has passed the mutex sees it for good. A prompt, once the run is prepared, never changes.
- Write only into a run, workspace or temp directory reached from `/` without a link, but for one directly under `/` (`realDir`, behind `ownDirs`, `isDir`, `hasRunDir`); missing levels are made one at a time, never with `MkdirAll`. The workspace is claimed before `Checkout`, which must keep `.faro-owner` (a repo checkout sees it as an untracked file). A marker is never replaced.
- `job.json` always carries the server's temp root. Prepare records the repo's choice in `temp.json`; read it through `tempRoot`, which `tempDir` does, in the daemon and inside the unit. A bad repo contract ends the run `protocol_error` (`errRepoContract`), a fetch over its limit `git_fetch_timeout` (`errFetchTimeout`), any other Prepare failure `spawn_error`.
- `pinRepos` alone fetches the main branch into `refs/faro/pin/<run id>` and resolves it, once per repo per Prepare; `Checkout` and the contract read take those pins. Never resolve the ref by another route. The destination must be absent (`requireAbsent` refuses an existing or symbolic one and leaves it). Fetches of one clone take turns, and only the fetch itself runs under `GitFetchTimeout`. It passes an empty `--refmap=`, `--no-prune`, `--no-prune-tags` and `--no-write-fetch-head`, so neither the clone's mappings nor its pruning settings move another ref or `FETCH_HEAD`. `dropPins` attempts pin deletion on every Prepare exit using `update-ref --no-deref -d` and a context that survives cancellation. `Startup` sweeps leftover pins through `reconcilePins` over `Dependencies.Clones` before dispatch. Failures are logged, and an earlier fetch can outlive the sweep.
- `RepoCheckout` fetches nothing and adds one worktree at a time: git can fail on a registration another add has half written. It never runs `git worktree repair` or `prune`, which reach worktrees that are not the run's, and `runGit` turns automatic maintenance off, as it prunes too.
- Nothing of a checkout is reused. Once the workspace is shown to be the run's, `add` removes the one registration recorded in `checkout.json` only if it is not `.` and holds the `faro-owner` marker naming this run (git reuses names, so the record alone proves nothing; an unowned one stays), empties the target but for `.faro-owner`, adds the worktree in a staging directory with a fresh random name, writes the marker before recording the name, moves its `.git` up and rewrites that one registration's `gitdir`. A registration left by an interrupted add has no record and stays until GC. `runGit` forces absolute worktree paths: a relative link would break in the move.
- `runGit` ends git with `SIGTERM`, so that it removes its lock files (X-41).
- A repo contract is sized from `ls-tree -l` before its blob is read.
- `StartTransientUnit` runs only under the run's mutex with `ctx.Err() == nil && !stopped`. Its error means nothing: follow the unit. A `Systemd` implementation must answer probes after every submission its process sent before them, and its `StopUnit` must replace a queued start and accept an unknown unit.
- `closed.json` shuts a run directory to its payload. The stop writes it before anything else, and collection before it reads evidence. `Exec` writes `exec.json`, then looks for it, and removes `exec.json` again if refused; keep that order.
- A later attempt (above 1) means the claiming daemon died. A `start_job` one never prepares, submits or attaches. It closes the run dir and checks once for a complete result before any `StopUnit`, including a result written while Faro was down. It tries normal collection if it finds one and the unit is outside the active state. Otherwise it drains, as it does if the writer refuses the result.
- Only the stop of a unit this process submitted lists jobs (the kept fence says so, whatever the attempt). Every other drain needs an accepted `StopUnit` and a unit not active. The fence is kept until a handler has seen the run over, then goes with its last handler.
- A read error never delays a stop: an unreadable or unclosable run dir is reported after the unit is stopped. A restarted start that cannot look for a result probes nothing before `StopUnit` (a queued start shows as absent) and then counts none.
- Only a quiet unit allows collection: when following, a successful probe with no job and a unit not active. A followed run that turns `stopping` is left to its stop.
- `stage_run.started` goes with the current reference, only once the request is resolved (`Capacity` set or `Pending` false). A start owed at collection goes with the end through `SubmitCompletion`. Submitting without an error proves nothing: re-read the run (`recordStart`, `reportEnd`) before building on a report.
- A drain runs in order: close the run dir, stop the unit, record a due start, report `unit_quiesced` once the unit is quiet; a stop then waits until the run neither holds nor awaits capacity; end. A stop with listed jobs cancels every kind but `stop`.
- Collection order is in `conclude`; keep it equal to the spec. A restarted start ends `lost` (`daemon_restart`) unless it saw a complete result before stopping anything, and then never reads `result.json` again. A refusal by the launcher of a reservation still observed `held` waits `refusalWait` for the broker's observation.
- A `result.json` counts only if it fits the stage's contract (`fits`); a report the payload's records would make unreadable falls back to `protocol_error` or the stop's outcome. An unreadable or rejected report would otherwise be sent again for ever.
- The writer refuses, with an error and no record, reports its facts no longer allow (`engine-write-loop`). Both loops look again.
- A manifest is written at collection, at the terminal state, by a waiting start whose run ends under it, and by `Startup`, which compares the whole run record (capacity can settle after the end).
- Failure signatures decide the same-failure breaker: a capacity loss and a vanished payload sign their run, so they follow the ladder; a repeated launcher exit signs its code and trips it.
- `Exec` creates `exec.json` exclusively before the first CLI process and writes `result.json` before `exit.json`. It needs no daemon.
- `Exec` creates `inv-<n>.std{out,err}` (`0600`, exclusively) before each process and passes them as `Invocation.Stdout` and `Stderr`: the runner writes there as bytes arrive and reads stdout only after writing it, so a killed payload leaves both prefixes. A runner returns in its result only bytes it did not write. A write that failed ends `Exec` with no outcome (`lost`).
- A session handle is only what the runner confirmed (`InvocationResult.SessionID`): the job's id never reaches a record. `stage_run.started` reads it from `exit.json`, so a live start carries none; core sets the run's `session_id` with the end, from the last invocation that has one.
- A repair is one more invocation (`kind: repair`) that resumes the confirmed session from the greater of the rejected turn's reported total and that turn's own starting baseline, only after a terminal event with no typed failure whose candidate is missing, breaks the schema or breaks `Rules`. None once `closed.json` is there; none with the wall budget spent (`budget_exhausted`). A second refusal is `invalid_output` with the validator errors and no `result.json`. `fits` at collection checks the schema alone; the writer is final on the rest.
- An `interrupted` `exit.json` is written before a repair turn and by a stopped payload without an outcome: it reads as no `exit.json` (`lost` unless a stop decides) and keeps invocations and the transcript.
- `running_s` is the time of the recorded invocations.

## The Claude runner
- Typed fields alone classify. A success or a typed `auth` or `limit` of the terminal event stands whatever ended the process; else `stall` is `stalled`, `wall` is `budget_exhausted`, anything else `protocol_error`.
- Every line is checked before dispatch: valid UTF-8, one object with a `type`, no member twice at any depth, any `session_id` this session's (the `result` must name it), at most 1 MiB. A refused line adds no result, model, usage, warning, activity or confirmation. A line that is no event forbids success; another session's forbids every terminal outcome. This session's one `result` still gives usage and total.
- The child's environment is `runtimeEnv` (`claude.go`) from the payload and `Invocation.Env`, plus `PWD` and `CLAUDE_CONFIG_DIR` from the job. Everything else, proxy and broker variables included, is dropped; add a name only if it can carry no credential. The worker sets no CLI variable.
- Watchdogs live in the process that spawned the CLI: silence between typed stdout events (`stall_s`), life after the terminal one (`exit_grace_s`), the wall budget left. They signal the whole process group (`SIGTERM`, then `SIGKILL` after `stop_grace_s`); a ctx end allows half that. The unit's `RuntimeMax` is above their sum.
- `cost_usd` is the change of the CLI's cumulative `total_cost_usd`, and `reported_total_cost_usd` that total; the runner returns both, unknown is null. The start is zero for a new session, else the job's `previous_total_cost_usd`, which core takes from the greatest total committed for the session (a lower report is evidence, never the baseline; zero while a recorded first process has none). Faro keeps no file in the account home.
- The transcript pointer is taken around each process and the joined one keeps the first offset. At collection the daemon reads it again through `TranscriptKeeper`: digest and size as of then, offsets kept; null if gone, shrunk, reached through any link, or not the path of the session the writer's job assigned. The pointer and the session sit in the same writable `exit.json`, so both are believed only when every invocation's number is at least 1 (not yet checked for duplicates, K-69) and one confirms the assigned session.
- The wire schema comes from `contracts.Wire`; only `faro/result.research.v1` in output mode `native` is served.

## Tests
`acceptance/step9/` (see its README): the runner and the payload against a fake `claude` on the PATH. `acceptance/step8/` (see its README): a fake service manager and process under the real engine, with the hostres manager on a fake transport, the fake broker and `none`, on `testing/synctest`. Its daemon case runs `runDaemon` through a test overlay of `cmd/faro`.
