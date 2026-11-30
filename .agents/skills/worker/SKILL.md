---
name: worker
description: Use when changing or debugging the worker package, stage-run Prepare, run-directory files, the unit spawn and the spawn mutex, systemd job reconciliation, start recovery, stop handling, collection of a finished unit, worker exec, manifests, or the dispatch runner.
---
# The worker

The rules are in `docs/SPEC.md` ("Worker, systemd and run files", "Recovery summary", FR-99 to FR-101, FR-106 to FR-109), ADR 0016 and ADR 0010. This skill is the working map.

## Shape
| File | Holds |
|---|---|
| `worker/worker.go` | the ports (`State`, `Systemd`, `Process`, `Dependencies`), `Handle`, the run view, the per-run spawn mutex |
| `worker/start.go` | the `start_job` handler: recovery, spawn, following the unit |
| `worker/stop.go` | the `stop_job` handler |
| `worker/unit.go` | one probe of a unit (`ListJobs`, then `GetUnit`) and the `liveness_query_failed` alert |
| `worker/prepare.go`, `worker/stage.go` | temp directory, prompt, `job.json`; the `StageAdapter` per kind |
| `worker/dirs.go` | which directories the worker may write into, and who owns a workspace or temp directory |
| `worker/collect.go` | the evidence of a finished unit, its precedence, and the end report |
| `worker/report.go` | report envelopes, `stage_run.started`, the manifest |
| `worker/startup.go` | `Startup`: manifests of ended runs written again |
| `worker/exec.go` | `Exec`, the payload inside the unit, and the closing of a run directory to it |
| `dispatch/runner.go`, `dispatch/serve.go` | `Runner.Send` (a stop cancels the run's in-flight start context) and `Serve`, the loop over due job commands |
| `cmd/faro/daemon.go` | `runDaemon`: writer, broker, worker and dispatch composed over the host ports |

Ports without a real implementation yet: `Systemd`, `Process`, `Checkout`, `Instructions` (`docs/status.md`), so `cmd/faro` refuses to serve. The worker imports only `broker`, `contract` and `contract/decode`; `State` is satisfied by the engine.

## Rules that are easy to break
- The worker never requests, observes or releases capacity. It reads `State.BrokerRun`, starts only a run observed `held`, and gets the unit from `broker.Launcher`. The engine's pass releases.
- `job.json` is written last, under the spawn mutex: it is what "prepared" means, and a stop that has passed the mutex sees it for good. A prompt, once the run is prepared, never changes.
- Write only into a run, workspace or temp directory that is a real directory, as are `runs/`, the workspace root and the temp root (`ownDirs`, `hasRunDir`). The workspace is claimed before `Checkout`, which must keep `.faro-owner` (a repo checkout sees it as an untracked file). A marker is never replaced.
- `StartTransientUnit` runs only under the run's mutex with `ctx.Err() == nil && !stopped`. Its error means nothing: follow the unit. A `Systemd` implementation must answer probes after every submission sent before them, an earlier daemon's included, or an absent unit could still start.
- `closed.json` shuts a run directory to its payload. The stop writes it before anything else, and collection before it reads evidence. `Exec` writes `exec.json`, then looks for it, and removes `exec.json` again if refused; keep that order.
- Recovery (attempt above 1) starts a unit only with no recorded start, no `exec.json`, no `closed.json`, no unit and no job. It waits for a successful probe first.
- Only a probe that succeeded, with no job and a unit not active, allows collection. A run being stopped is still followed until its stop is dispatched.
- `stage_run.started` goes with the current reference, only once the request is resolved (`Capacity` set or `Pending` false). A unit found over before its start was recorded reports both through `SubmitRecovery`, in one transaction. A stop reports `started` on its own, because the release comes between it and the end.
- A stop cancels jobs of every kind but `stop`, and ends the run only when it neither holds nor awaits capacity. The engine releases only after `started` is committed; a stop of an unprepared run calls `State.NothingPrepared` instead, on every pass, since the engine keeps it in memory.
- Collection order is in `conclude`; keep it equal to the spec. A refusal by the launcher of a reservation still observed `held` waits `refusalWait` for the broker's observation.
- A `result.json` counts only if it fits the stage's contract (`fits`); a report the payload's records would make unreadable falls back to `protocol_error` or the stop's outcome. An unreadable or rejected report would otherwise be sent again for ever.
- The writer refuses, with an error and no record, a failed end that a capacity loss overtook, and a recovery pair with a rejected half. The follow loop looks again.
- A manifest is written at collection, at the terminal state, by a waiting start whose run ends under it, and by `Startup`.
- Failure signatures decide the same-failure breaker: a capacity loss and a vanished payload sign their run, so they follow the ladder; a repeated launcher exit signs its code and trips it.
- `Exec` creates `exec.json` exclusively before the first CLI process, saves raw streams before reading them, writes `result.json` before `exit.json`. It needs no daemon.
- `running_s` is the time of the recorded invocations.

## Tests
`acceptance/step8/` (see its README): a fake service manager and process under the real engine, with the hostres manager on a fake transport, the fake broker and `none`, on `testing/synctest`. Its daemon case runs `runDaemon` through a test overlay of `cmd/faro`.
