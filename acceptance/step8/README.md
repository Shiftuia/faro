# Step 8 worker acceptance

## Assumed ports and entry points

- `engine.NewWithBroker(db, cfg, skillsCommit, now, afterRead, broker)`, `Startup` and `Run` retain their signatures. Compose `hostres.New(hostres.StateFor(engine), cfg, transport)` and run its `Run` too. The worker sees hostres only through the broker port. The suite leaves legacy `Manager.Handle` to the adapter tests.
- `broker.Launcher.Launch(ctx, broker.Run, argv []string) (broker.Launch, error)` supplies the checked launch envelope `Launch{Argv []string, Env map[string]string, Slice *string}`. The hostres manager prepares the grant and wraps the payload. `broker.NewNone()` also implements `Launcher`. The independent test broker supplies a plain launcher.
- `worker.New(worker.Dependencies)` returns a worker with `Handle(ctx, contract.CommandRecord, attempt int64) error` and `Exec(ctx, runDir string) error`. `State` provides durable run reads, event reports and alerts through the engine. The state read exposes whether a missing reference still has a pending request. `Now`, `Revision` and `Executable` are injected.
- `Dependencies.Systemd` provides `StartTransientUnit(ctx, UnitSpec) error`, `ListJobs(ctx) ([]UnitJob, error)`, `GetUnit(ctx, name) (Unit, error)`, `CancelJob(ctx, id int) error` and `StopUnit(ctx, name) error`. `UnitSpec` carries `Name`, `Launch`, `StopGrace` and `RuntimeMax` as durations. `UnitJob` carries `ID`, `Unit` and `Kind`. `Unit` carries `State` (active, inactive, failed, absent), nullable `Process` and `ExitCode`.
- `Dependencies.Process` provides `Identity() (contract.EventPayloadStageRunStartedProcess, error)` and `Run(ctx, Invocation) (InvocationResult, error)`. `Invocation` carries the typed `Job`, `Env` and `Stdin`. `InvocationResult` supplies raw `Stdout` and `Stderr`, `ExitCode`, `TerminalEvent`, `Usage`, nullable `ModelReported` and either a typed `Result` or `Failure`. The typed result replaces the later runner's CLI decoding at this boundary.
- `Dependencies.Instructions(ctx, job) (role, stage string, err error)` resolves pinned text. `Dependencies.Checkout(ctx, job, pins) error` checks out the supplied repo commits at the workspace path. Prepare owns run, workspace and temp paths, prompt assembly and file publication.
- `config.ResolveRoots(cfg) (contract.Config, error)` makes `run_root`, `workspace_root` and `temp_root` and returns the config with each resolved through its links, as `faro serve` applies it at load. The temp dir's name is `t` and more, directly under the temp root.
- `dispatch.NewRunner(handle)` returns a dispatcher with `Send(ctx, cmd, attempt) error` for commands claimed by `dispatch.Once`. A stop dispatch cancels the current start context for its run. The daemon lifetime is separate from that of a unit payload.

## Coverage

| Criterion | Evidence |
|---|---|
| AC-1 | On daemon startup, a complete valid result completes its run. An absent, partial or semantically invalid result makes the run fail as `lost` with reason `daemon_restart` after unit quiescence. The retry gets a fresh workspace and the original files remain. |
| AC-2 | While the daemon stays up, an ambiguous broker submit can resolve under the original session, yield to cancel or settle after expiry (FR-26, FR-41, FR-108). |
| AC-3 | G-2 cases cover prepared metadata, cancellation before broker intent, late activation and release after quiescence (FR-100, FR-107, FR-108). |
| AC-4 | G-2g covers same-daemon ambiguous starts and unavailable liveness reads. Startup can stop a unit and prove inactivity while job listing is unavailable. |
| AC-5 | L-1, L-3, L-3b, L-5, L-6, L-7 and R-3 check inactivity, retry, grace, stop-command closure, launcher exits and settled usage (FR-45, FR-93, FR-101, FR-106, FR-107, FR-109). |
| AC-6 | One worker lifecycle across the hostres manager, the independent fake and none checks port-driven acquisition, started references, prompt and run-file evidence, delivery, interruptible stop and release (FR-21, FR-40, FR-87, FR-95, FR-97, FR-98, FR-104). |
| Task 105467 | A grant held back for three wall budgets leaves the run its whole budget; `budget_exhausted` and its gate count the agent's time alone; a wait past `limits.grant_wait_s` ends `capacity_lost` (`grant_wait_test.go`). |

Lifecycle cases use a freshly migrated WAL database, a separate read connection, and virtual time. The fake systemd service models start jobs and units. The process fake supplies CLI output at the executor boundary. The hostres transport validates pinned request and response shapes and models launcher confirmation. Its heartbeat lists the session's non-terminal leases, which a restart reads to release a lease no live run owns.

For G-2, a hostres release of a queued reservation settles it as cancelled. Faro reports the run as stopped and the task as cancelled.

## Writer and daemon boundaries

- A capacity loss can commit while a terminal report is held outside the writer. A cancel can also commit while the stop's report is held. The writer applies the current stop facts and validates the grace result against the stage.
- Capacity release is observed at the broker boundary. The test reads the committed quiescence event on a separate database connection. The late-entry cases exercise activation on either side of cancel before stop dispatch.
- The suite checks terminal manifest repair, a run under roots configured through links, a temp dir Prepare cannot make (`spawn_error`, nothing in the run directory), a failed Prepare releasing its hostres lease (granted, or its request unanswered), and workspace ownership before job publication.
- The restart and repo checkout cases run `daemon.Run`, the composition `faro serve` shares, with fake host ports. They observe startup, scheduling, dispatch and release without claiming commands themselves. `cmd/faro`'s tests pin its own wiring of it.
