# Step 8 worker acceptance

## Assumed ports and entry points

- `engine.NewWithBroker(db, cfg, skillsCommit, now, afterRead, broker)`, `Startup` and `Run` retain their signatures. Compose `hostres.New(hostres.StateFor(engine), cfg, transport)` and run its `Run` too. The worker sees hostres only through the broker port. The suite leaves legacy `Manager.Handle` to the adapter tests.
- `broker.Launcher.Launch(ctx, broker.Run, argv []string) (broker.Launch, error)` supplies the checked launch envelope `Launch{Argv []string, Env map[string]string, Slice *string}`. The hostres manager prepares the grant and wraps the payload. `broker.NewNone()` also implements `Launcher`. The independent test broker supplies a plain launcher.
- `worker.New(worker.Dependencies)` returns a worker with `Handle(ctx, contract.CommandRecord, attempt int64) error` and `Exec(ctx, runDir string) error`. `State` provides durable run reads, event reports and alerts through the engine. Recovery submits paired reports atomically through `SubmitRecovery(ctx, started, ended contract.EventRecord) error`. The state read exposes whether a missing reference still has a pending request. `Now`, `Revision` and `Executable` are injected.
- `Dependencies.Systemd` provides `StartTransientUnit(ctx, UnitSpec) error`, `ListJobs(ctx) ([]UnitJob, error)`, `GetUnit(ctx, name) (Unit, error)`, `CancelJob(ctx, id int) error` and `StopUnit(ctx, name) error`. `UnitSpec` carries `Name`, `Launch`, `StopGrace` and `RuntimeMax` as durations. `UnitJob` carries `ID`, `Unit` and `Kind`. `Unit` carries `State` (active, inactive, failed, absent), nullable `Process` and `ExitCode`.
- `Dependencies.Process` provides `Identity() (contract.EventPayloadStageRunStartedProcess, error)` and `Run(ctx, Invocation) (InvocationResult, error)`. `Invocation` carries the typed `Job`, `Env` and `Stdin`. `InvocationResult` supplies raw `Stdout` and `Stderr`, `ExitCode`, `TerminalEvent`, `Usage`, nullable `ModelReported` and either a typed `Result` or `Failure`. The typed result replaces the later runner's CLI decoding at this boundary.
- `Dependencies.Instructions(ctx, job) (role, stage string, err error)` resolves pinned text. `Dependencies.Checkout(ctx, job) error` provides the repo checkout at the workspace path. Prepare owns run, workspace and temp paths, prompt assembly and file publication. Typed input in the child prompt includes the complete escalation object as JSON.
- `dispatch.NewRunner(handle)` returns a dispatcher with `Send(ctx, cmd, attempt) error` for commands claimed by `dispatch.Once`. A stop dispatch cancels the current start context for its run. The daemon lifetime is separate from that of a unit payload.

## Coverage

| Criterion | Evidence |
|---|---|
| AC-1 | G-1a, G-1b, G-1c, G-1d, G-1g recover from run files, live and absent units, before or after the started commit (FR-99, FR-106). G-1d checks the actual SQLite commit. |
| AC-2 | G-1h and G-1i replay an ambiguous submit or resolve it using the ended session, including the outage, cancel and never-received paths (FR-26, FR-41, FR-108). |
| AC-3 | G-2, G-2b, G-2c, G-2d, G-2e cover prepared metadata, stop attempts, release, late entry, and retention of credentials through multiple restarts (FR-100, FR-107, FR-108). |
| AC-4 | G-2g probes pending jobs and live, exited or absent units after an ambiguous systemd reply, with an unavailable-liveness branch (FR-100, FR-101). |
| AC-5 | L-1, L-2, L-3, L-3b, L-5, L-6, L-7 and R-3 check inactivity, retry, grace, stop-command closure, launcher exits and settled usage (FR-45, FR-93, FR-101, FR-106, FR-107, FR-109). |
| AC-6 | One worker lifecycle across the hostres manager, the independent fake and none checks port-driven acquisition, started references, prompt and run-file evidence, delivery, interruptible stop and release (FR-21, FR-40, FR-87, FR-95, FR-97, FR-98, FR-104). |
| AC-7 | An escalated child receives the reason and full typed prior result in its prompt (FR-21, FR-110). |

Lifecycle cases use a freshly migrated WAL database, a separate read connection, and virtual time. The fake systemd service models start jobs and units. The process fake supplies CLI output at the executor boundary. The hostres transport validates pinned request and response shapes and models launcher confirmation.

G-1a and G-1d use dispatch attempt 2 of the original run. G-1d also creates stage attempt 2 in the transaction containing both recovery events. For G-2, a hostres release of a queued reservation settles it as cancelled. Faro still reports the run as stopped and the task as cancelled.

## Round 2

- AC-1 and AC-5 hold the worker just before its terminal report, commit capacity loss on the real writer, and check the accepted outcome. G-1d also tests rejection of either half of a recovery pair.
- AC-3 and AC-4 force a capacity pass after the stop is claimed and before recovered `started`. The late-entry case completes an already submitted job during that interval. A restart case holds the old daemon's unanswered start until the replacement probes the ordered systemd port.
- AC-6 checks terminal manifest repair on startup, refusal of directory symlinks, foreign temp ownership under Linux inode pressure, and workspace ownership before job publication. The component boot runs `Engine.Startup` and supports a worker `Startup(context.Context) error` hook if startup repair lives there.
- AC-6 also checks the call path from the production `main` and runs its composition. The overlay fixture assumes package-main `runDaemon(ctx, db, cfg, skillsCommit, transport, workerDeps) error` with an `http.RoundTripper` and `worker.Dependencies`. The fixture passes fake external ports and observes committed startup, scheduling, dispatch, recovery and release without claiming commands itself. The delayed-start fixture supplies an ordered systemd port. Real D-Bus and launcher behavior remains covered by the planned real-process gates.
