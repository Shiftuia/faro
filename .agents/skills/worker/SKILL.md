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
| `worker/prepare.go`, `worker/stage.go` | run, temp and workspace directories, `job.json`; the `StageAdapter` per kind and the prompt |
| `worker/collect.go` | the evidence of a finished unit, its precedence, and the end report |
| `worker/report.go` | report envelopes, `stage_run.started`, the manifest |
| `worker/exec.go` | `Exec`, the payload inside the unit |
| `dispatch/runner.go` | `Runner.Send`: a stop cancels the run's in-flight start context |

Ports without a real implementation yet: `Systemd`, `Process`, `Checkout`, `Instructions` (`docs/status.md`). The worker imports only `broker`, `contract` and `contract/decode`; `State` is satisfied by the engine.

## Rules that are easy to break
- The worker never requests, observes or releases capacity. It reads `State.BrokerRun`, starts only a run observed `held`, and gets the unit from `broker.Launcher`. The engine's pass releases.
- `job.json` is written last: it is what "prepared" means. A prompt, once the run is prepared, never changes.
- `StartTransientUnit` runs only under the run's mutex with `ctx.Err() == nil && !stopped`. Its error means nothing: follow the unit. A `Systemd` implementation must answer probes after every submission it sent (same connection), or an absent unit could still start.
- Recovery (attempt above 1) starts a unit only with no recorded start, no `exec.json`, no unit and no job. It waits for a successful probe first.
- Only a probe that succeeded, with no job and a unit not active, allows collection. A run being stopped is still followed until its stop is dispatched.
- `stage_run.started` goes with the current reference, only once the request is resolved (`Capacity` set or `Pending` false). A unit found over before its start was recorded reports both through `SubmitRecovery`, in one transaction. A stop reports `started` on its own, because the release comes between it and the end.
- A stop cancels jobs of every kind but `stop`, and ends the run only when it neither holds nor awaits capacity.
- Collection order is in `conclude`; keep it equal to the spec. A refusal by the launcher of a reservation still observed `held` waits `refusalWait` for the broker's observation.
- Failure signatures decide the same-failure breaker: a capacity loss and a vanished payload sign their run, so they follow the ladder; a repeated launcher exit signs its code and trips it.
- `Exec` creates `exec.json` exclusively before the first CLI process, saves raw streams before reading them, writes `result.json` before `exit.json`. It needs no daemon.
- `running_s` is the time of the recorded invocations.

## Tests
`acceptance/step8/` (see its README): a fake service manager and process under the real engine, with the hostres manager on a fake transport, the fake broker and `none`, on `testing/synctest`. K-19 in `docs/status.md` explains its commit probe.
