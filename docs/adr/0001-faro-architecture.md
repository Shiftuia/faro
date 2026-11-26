# ADR-0001: faro architecture

- Status: proposed (step 06: Ф3 cut to its exit gate, then review 0003 fixed on the smaller surface)
- Date: 2026-11-26
- Inputs: plan of record and decision log; reviews 0001 (F-n), 0002 (X-n), 0003 (G-n); hostres ADR-0001 and `docs/client-integration.md` §0–§1 at hostres `9a66d09`. Fix logs: `plan/04-fix-log.md`, `plan/05-fix-log.md`, `plan/06-fix-log.md`.
- Related: [ADR-0002](0002-task-store.md) task store, [ADR-0003](0003-contracts-and-codegen.md) contracts, [ADR-0004](0004-agent-runs.md) agent runs, [PROJECT_SPEC](../PROJECT_SPEC.md), [phase-3-slice](../phase-3-slice.md)

## Context
v1 (25k lines) decides from prose (~40 regexes), keeps facts in several stores and has a 38-module import cycle. Dima's decisions: v2 in Go, own task store, `hostres` as a separate mandatory service, no preempt, roles first-class, multi-CLI and multi-subscription routing kept but simple, no regex anywhere. Three reviews found that every extra table, event and phase patch hid a recovery bug. Step 06 therefore designs **only what the Ф3 exit gate needs** (10 real `research` tasks plus the read-only HQ panel); each later phase designs its own contracts and migration when it starts (§Later).

## Decision

### 1. Components and allowed dependencies
One Go module, one static binary `faro` (`serve`, `task`, `worker`, `admin`). Ports and adapters; the core is pure.

| package | owns | may import (besides stdlib) |
|---|---|---|
| `contract` | Go types generated from `contracts/*.json` | nothing |
| `core/task`, `core/ops`, `core/queue`, `core/graph` | `Apply` per aggregate (task and its runs; switches, alerts, maintenance); `Schedule`; stage-graph evaluation | `contract`, lower `core/*` |
| `engine` | the single write loop; `IDSource`, clock, deadline wake-up | `core/*`, `store`, `notify`, `contract`, `clock` |
| `store` | DDL, sqlc queries, outbox | `contract` |
| `dispatch` | executes outbox commands, submits result inputs | `contract`, `store` (outbox API), `worker`, `notifyout` |
| `api` | intake, CLI verbs, HTTP `/v1` | `contract`, `engine` (submit), `store` (read) |
| `notify` | pure `For(input, derived) []Command` | `contract` |
| `worker` | runs one `job.v1`: Recover, Prepare, Run, Attach, Stop, Collect | `runner`, `workspace`, `roles`, `leases`, `vault`, `contract` |
| `runner` | the claude adapter: argv, stream decode, terminal-event classification | `contract`, `clock`, `sysexec` |
| `roles` | role manifests → prompt bytes | `contract` |
| `workspace`, `vault` | read-only worktrees; the vault lane | `contract`, `gitx`, `clock` |
| `leases` | hostres.v1 client over the pinned contract: sessions file, submit/replay, cancel by request, lease watcher, event subscriber | `contract`, `clock` |
| `health`, `notifyout` | health checks; Discord adapter | `contract`, `store` (read), `leases` |
| `gitx`, `sysexec`, `clock` | primitives, each call with a timeout | stdlib only |

Rules: nothing imports `cmd/faro`; adapters never import `core`, `engine` or each other except through `worker`; only `engine` writes through `store`. `go-arch-lint` enforces the table. `forbidigo`/`depguard` forbid `regexp` in the whole module, tests included (NFR-19), and `os`, `os/exec`, `net`, `io/fs`, `database/*`, `time.Now`, `math/rand`, `crypto/rand` in `core/*` (NFR-6).

### 2. Pure core: inputs, derived events, decisions
```go
func Apply(s State, in contract.Event, ids IDSource) (State, []contract.Event, []contract.Command, error) // per aggregate
func Schedule(snap Snapshot) []Decision // claim | admit | gate default | switch expiry; snap.Now from the engine clock
```
- **Inputs** (14 kinds) come from outside the core: API writes (`task.submitted`, `task.cancelled`, `gate.answered`, `switch.set`), scheduler decisions (`task.claimed`, `stage_run.admitted`, and `gate.answered`/`switch.set` with actor `system` at a deadline), worker and dispatch results (`stage_run.started`, `stage_run.ended`, `command.finished`), lease views (`stage_run.lease_observed`), and engine inputs (`config.applied`, `alert.raised`, `alert.cleared`, `hostres.event_imported`). **Derived** events (5) are written only by `Apply`: `task.state_changed`, `stage_run.created`, `gate.opened`, `gate.closed`, `event.rejected`. `event.v1` marks each kind in `x-faro-origin`.
- One input = one `BEGIN IMMEDIATE` transaction: append the input (the writer assigns its `seq`), `Apply` with that envelope, write state rows, append derived events, add `notify.For(input, derived)` and `Apply`'s commands to the outbox, commit (FR-70). An invalid input appends only `event.rejected`, whose `rejected_kind` is the received string, so an unknown kind is recorded too (G-9).
- After each commit, and at the earliest deadline in the snapshot, the engine runs `Schedule` and submits each decision as an input, until none is left. **Deadlines live on their owners**: `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after`, `outbox.not_before` (`NextDeadline`); there is no timer table. Every proposal is level-triggered from rows, so a missed wake-up only delays it.
- **Owners.** Every column group has one owner: `core/task`, `core/ops` or the engine itself ([db.md](../db.md)). `core/queue` only proposes. A static table routes each input kind to the aggregates that apply it, in a fixed order.
- **Ids and order (X-17).** The engine gives each input a fresh UUIDv7; the k-th id needed while applying it is *derived* from it (UUIDv7 with the input's `ts` and the first 74 bits of `sha256(input id ‖ k)`). One cursor `k` per input is shared, in that fixed order, by every aggregate that applies it and then by `notify.For`, so no two derived ids collide (G-14). The writer assigns integer `seq` to events, outbox rows and tasks; order, FIFO ties (`enqueue_seq`), cursors and fencing tokens use seq only. A fencing token is the admitting event's own envelope `seq`, which `Apply` receives; no payload carries it (G-8). Unit names carry 32 hex digits, never a dashed UUID.
- **Time** enters only as the input's `ts` and `Snapshot.Now`. Wait attribution has no pass-to-pass state: a decision's wait split (`paused_s`, `retry_backoff_s`, `contention_s`) is computed at decision time from durable rows only (pause history in `switches`, `retry_after`, the waiter's creation time) (G-14). Table tests: (state, input) → (state, derived, commands); FR-23 and FR-27 are property tests; a replay test reapplies a production-shaped transition with shuffled map order.

### 3. Single writer and transactional outbox
- SQLite WAL; `serve` takes an exclusive lock file (NFR-9). CLI and HQ write only through the API.
- `dispatch` runs commands of one stage run serially in seq order, others in parallel. **Each attempt is claimed through the writer before any IO** (`attempts + 1`, X-1); the result carries `causation = command id` and the attempt; dedupe `(causation_id, kind, attempt)`; an older attempt's result is `event.rejected(stale_attempt)`.
- **Stop never waits behind start (X-2).** `stop_job` dispatches while its run's start_job is in flight; once a run has a stop_job, its start_job is never dispatched again.
- **Every open row of a run closes with it (G-1).** In the transaction of `stage_run.ended`, the reporting command becomes `done` and every other open row of that run (a start_job that lost the race, a stop_job that never ran) becomes `cancelled` by that event (`CloseRunCommands`). No stop_job outlives its run, and nothing loops on `stale_run`.
- After a crash, `pending` and `dispatched` rows run again as new attempts; a later start_job attempt runs Recover first (§13). Adapters are idempotent: unit name from the stage-run id, the stored hostres request with `request_id` = command id, `Idempotency-Key: <command id>` on callbacks. Discord is at-least-once.
- `run_maintenance` carries `not_before`: core/ops keeps one open row per kind (`gc`, `backup`); `command.finished` emits the next with `not_before = ts + gc_every_s|backup_every_s` (config). `outbox_stuck` counts only due rows.

### 4. Event envelope (`event.v1`)
`id` (UUIDv7), `seq`, `ts` (UTC), `kind`, `task_id`, `stage_run_id`, `actor {kind: dima|randy|agent|system|external, id}`, `causation_id` + `causation_kind` (event|command) + `causation_attempt`, `idempotency_key` (unique per actor), `payload` (schema per kind). Append-only; HQ, notify and reports read only events and the read API (FR-74).

### 5. Stage runs
A stage run is one attempt of one stage; its result is stored once; a retry is a new stage run.

| state | meaning | exits |
|---|---|---|
| `waiting` | created; needs an agent slot, an account, the repo lease (vault deliver), or `retry_after` to pass | `stage_run.admitted` → `starting`; cancel → `stopped(cancel)` at once, for every kind (G-5) |
| `starting` | `start_job` in the outbox; the worker recovers or prepares (workspace, prompt, hostres lease, which may queue for hours) and spawns the unit | `stage_run.started` → `running`; `ended(failed: spawn_error\|lease_lost\|unreconciled)`; cancel → `stopping` + `stop_job` at once |
| `running` | unit `faro-R<hex>.service` alive | `ended(succeeded)`; `ended(failed: class)`; cancel (interruptible kinds) or lease loss → `stopping` + `stop_job` |
| `stopping` | cancel by request; `StopUnit` (SIGTERM, SIGKILL after `stop_grace_s` = `TimeoutStopSec`) | `ended(succeeded)` (a valid result in grace wins), `ended(failed)`, `ended(stopped)` after a cancel; after lease loss → `failed(lease_lost)` |
| `succeeded`, `failed`, `stopped` | terminal; the repo lease frees, every open command of the run closes | — |

- **One terminal event**, `stage_run.ended {state, result | failure}`, sent only once the unit is inactive, so the ladder never starts an attempt while an old process lives (X-3).
- **`stage_run.started` is accepted once per run**, in `starting` or `stopping`, from the start_job attempt or from the stop_job that found a prepared run with `started_at` null; so `temp_dir`, workspace and lease ids are never lost by a stop during `starting` (G-1). Recover skips it when the run already has `started_at` (dispatch passes `run_started_at`) and goes straight to Attach or Collect.
- `lost` is a failure class, not a state: unit inactive, no terminal event in `inv-N.stdout`, no `exit.json` (ADR-0004 §1). Liveness = systemd unit state plus `(pid, start time, boot_id)`; a query error keeps the run alive and alerts.
- **Interruptible kinds** (`work-type.v1` `x-faro-interruptible`): execute stops at once. A cancel on a *running* deliver is stored as `tasks.pending_intent` and applied when it ends; a waiting deliver is cancelled at once (G-5).
- A worker result for a run in a state that does not accept it, or for an older attempt, is `event.rejected(stale_run|stale_attempt)`.

### 6. Running agent CLIs (details: ADR-0004)
- The unit runs `hostres exec -- faro worker exec <run dir>`; `worker exec` owns the CLI, writes stdout and stderr byte for byte to the run dir, and runs the watchdogs (`stall_s`, `exit_grace_s`, wall budget over `running` time; backstop `RuntimeMaxSec` = `budget_exhausted`), so a faro restart never kills an agent (FR-37, FR-38). The CLI runs with the account home (`CLAUDE_CONFIG_DIR`).
- Structured output: claude `--json-schema` with `--output-format stream-json` if the spike's fixtures pass, else `--output-format json` per invocation. One repair turn by resume, then `failed(invalid_output)` (FR-29). Classification reads only the typed fields of the terminal event; an unknown shape is `protocol_error` (FR-30).

**Retry ladder** (the only retry policy). A retry derives the next `stage_run.created` (attempt + 1) **in the same transaction** as the failure, with `retry_after` when it must wait, so the task always has a current run that the API shows and a cancel can stop (G-5).

| `failure_class` | Ф3 action |
|---|---|
| `limit` | same route, `retry_after` = the terminal event's reset time |
| `auth` | `failure` gate (a human logs in again) |
| `transient` | same route, `retry_after` = 60 s, then 300 s; then `failure` gate |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | resume the session up to 2 times, then a fresh session briefed from the last typed result; deliver: a new attempt (probe first, §13); then `failure` gate |
| `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` | `failure` gate |

The same `(stage, failure_class, signature)` twice in a row opens the gate at once; `limit` and `auth` are exempt (F-15). The signature hashes typed details only.

### 7. Routing (Ф3)
Ф3 runs one claude account and an ordered candidate table `(work_type × stage × tier) → candidates`, most specific row wins (FR-31); the first candidate whose account is enabled and below `max_concurrent` is chosen; else the run waits `account_busy`. The resolved route is stored on the stage run and reused by its resumes (FR-34). A `limit` waits on `retry_after` (Q13).

### 8. Roles
A role is the agent-skills manifest `roles/<id>/role.yaml` at the commit `config.applied` records. faro needs a permission ceiling, a default model and compatible work types; until `role.yaml` has them they come from `[roles.<id>]` (config `role_bridge`); a role without an entry cannot be used. Effective permission = stage ∩ ceiling (FR-20). Prompt order is fixed: stage preamble from the contract, role instructions, stage instructions, task brief and `AC-n` list, typed stage inputs; its sha256 and the commit are reported in `stage_run.started` (FR-21).

### 9. hostres dependency (hostres.v1 at `9a66d09`)
faro is a `work` client exactly as hostres `client-integration.md` §0–§1; no off mode. The contract is vendored (`contracts/hostres/PIN.json`); faro keeps no mirror.

| aspect | faro behaviour |
|---|---|
| sessions file | `{current, retiring[]}` with secrets, 0600, temp + rename + fsync. On start faro heartbeats `current`; `session_ended` moves it to `retiring` and opens a new current. A retiring session is dropped only when every lease recorded under it has a terminal view (G-2) |
| request | built once by core: `request_id` = start_job id, class `work`, the whole cpu/mem/gpu need, `max_hold_s` = wall budget, `wait_timeout_s = null`; stored in the start_job payload; retries and the cancel replay it |
| lease.json | Prepare writes `lease.json {session_id, request_id}` to the run dir before the first submit and adds `{lease_id, seq}` from the reply **before** `StartTransientUnit`. Invariant: a unit exists only if `lease.json` names its lease (G-2) |
| hold | `StartTransientUnit`, `Slice=<grant.slice>`, grant env (incl. `HOSTRES_MEM_MIB`), `ExecStart=hostres exec -- faro worker exec <run dir>`; exit codes per hostres CI §0 (ADR-0004 §1, G-6) |
| release | only after the unit is inactive (`success`/`failure`; `abandoned` on stop). The receipt is acted on, never stored; a `410` tombstone or `409` means the lease ended or drains for another reason |
| lease watcher | long-polls every recorded lease (`OpenLeases`) until its view is terminal, across restarts, and submits `stage_run.lease_observed` with key `lease:<id>:<rev>`. The run keeps the highest-rev projection in any state, so final usage and waits arrive from the terminal view on every ending (release, drain, session expiry, revoke, reset) with no race (G-10) |
| lost | in `starting` or `running`, a view that left `granted` other than by faro's release (or `unknown`) → `stopping(lease_lost)` + `stop_job` |
| cancel by request | lease id known → read the view with the submitting session's secret (an ended session's secret still reads); release if that session is current. Only `{session_id, request_id}` known and the session current → replay + release `abandoned`. **The session ended → never replay** (in a new session it would be a fresh lease); no lease id means no unit, so the stop ends `stopped(cancel)` (G-2) |
| down, version | unreachable (3 failed connects in 5 s, or `503` for > 30 s) → new runs wait `hostres_unavailable`, units go on; unpinned major → `/health` red |
| received data | stored only as `common.v1` projections (`hostres_lease`; `hostres_wait` live only): unknown fields dropped, unknown enum values → `unknown` |
| events | subscriber cursor `(instance_id, seq)` in `hostres_cursor`, advanced by every imported event, info included, in the import transaction; `410 cursor_unknown` (hostres DB restored) → reset and re-read from `since=0`, the key `hostres:<host_id>:<event_id>` drops duplicates. A warning/alert becomes one `hostres.event_imported` and one notification, never an open alert, so `/health` never sticks yellow (G-13) |

hostres is FIFO by lease seq within a class and has no yield, so faro has none. faro's own capacities (agent slots, the vault repo lease, account concurrency) are computed from active stage runs.

### 10. Pause
| control | scope | effect | stored as |
|---|---|---|---|
| `pause` = 1 | global | no task is claimed; running ones continue; intake still records (Q7) | switch row: actor, reason, `expires_at` |
| `agent_slots` | global | capacity override (null = config) | switch row |
| hostres `pause_work` | host | no grants for `work`; shown in `/health` from hostres | hostres switch |

Clearing is setting the default; expiry is a `switch.set {cause: expired}` decision, notified (FR-84).

### 11. Stack
Go (static, `CGO_ENABLED=0`); SQLite WAL via `modernc.org/sqlite`; sqlc; goose (one migration per phase, a backup before each); Go types generated from JSON Schema plus runtime validation ([ADR-0003](0003-contracts-and-codegen.md)); golangci-lint with `exhaustive`, `depguard`, `forbidigo`, `funlen`; `go-arch-lint`; go-systemd D-Bus; `log/slog`; `testing/synctest` with an injected clock.

### 12. Observability (decision 5)
| signal | recorded as | read through |
|---|---|---|
| structured logs | `log/slog` JSON on stderr → journald: `ts`, `level`, a fixed `msg` code, and the applicable `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id` | `journalctl -u faro` |
| stage timeline, run vs wait time | `task.state_changed`, `stage_run.*`, `gate.*`; `running_s`; the wait split on `task.claimed`/`stage_run.admitted`; hostres wait per reason on the lease projection | `GET /v1/tasks/{id}`, insight `time` |
| tokens and cost | `invocations` rows only; totals are sums (X-19) | stage run, task totals, insight `cost` |
| hostres usage per lease | the terminal lease projection (`usage`, `waited_ms`, `wait_ms_by_reason`) | stage run |
| `/health` | DB, engine lag, due outbox rows, next deadline, hostres reachability, contract and sessions, runner versions, disk, last GC and backup, open alerts, hostres warnings in 24 h | `GET /v1/health` (FR-80) |
| alerts | `alert.raised`/`alert.cleared` for stateful conditions; `send_notification` | Discord, `/v1/health` |

Retention: events, stage runs, invocations and manifests forever (backed up); raw CLI logs ≥ 30 days; run dirs and workspaces by `maintenance` settings.

### 13. Recovery contracts
Each side effect has a durable intent written **before** it, a probe run **after** any ambiguous outcome, and **one** resulting event. Worker intents are run-dir files (temp + rename + fsync) read before any relaunch; an undecidable probe is `failed(unreconciled)` → `failure` gate. Scenarios: [acceptance-scenarios](../acceptance-scenarios.md).

| side effect | intent (before) | probe (after) | one event |
|---|---|---|---|
| hostres submit | `lease.json {session_id, request_id}`; then `{lease_id, seq}` | view by lease id, or replay in the same live session; never in a newer one | `started` carries the ref |
| unit start | start_job row (job, stored request); `job.json`; `exec.json` before the CLI | unit active → attach; inactive with `exit.json`/`inv-*` → Collect; not confirmed, no unit → start; confirmed, nothing left → `lost` | `started(recovered)` unless already started, then one `ended` |
| cancel in `starting` | `stop_job` row, dispatched at once | `stage_run.started` first if prepared; then the lease ends as §9; `StopUnit` | `ended(stopped)`, also with no unit |
| lease loss | `stopping(lease_lost)` + `stop_job` | `StopUnit`, wait inactive; a result in grace wins | `ended(failed: lease_lost)` or `ended(succeeded)` |
| vault push | `intent.json {ref, expected_old, commit, path, blob}`; path and bytes pure in job inputs and `notes_dir` | commit reachable or path has this blob → original SHA; other blob → `path_exists`; else push on the new tip (≤ 3) | `ended(succeeded: delivery)` |
| notification | `send_notification` row | none (at-least-once) | `command.finished` |

## Later (not designed for Ф3; each phase designs its own contracts and migration)
- **Ф4.** `dev.repo` and `adr` on faro itself: plan, checks, review, integrate, deploy, verify stage kinds; codex; quota pools with `applies_to`, readings, cooldowns and auth blocks (decision 4; the AC-5 example of step 04: a Fable-only weekly pool below reserve makes Opus the choice); hold, drain, steer; task pins, grants, `exclusive`; drafts and edits, dependencies and `dependency_failed`, typed comments; `workspaces` rows for reusable writable worktrees; `report`; SSE stream; `/v1/routing`.
- **Ф4 deploy must solve (review 0003 G-7):** (1) *a stale deploy must not downgrade production*: a fresh deploy of A after B (a descendant) went live must end `superseded` without running the entrypoint, and the target's repo lease must cover deploy **and** verify so another task cannot deploy in between; (2) *self-deploy has no marker Catch-22*: the new binary, seeing its own open `self_deploy` row with `sha` = its revision, verifies itself, records the result and closes the row before it reopens dispatch; only rollback needs a file, written before the old binary starts. faro stops for the window (Q14 default).
- **Ф5.** `host.inspect`, `host.change`, `ops.deploy`; Hermes import and FTS; Discord intake.
- **Ф6.** `micro`, `dev.multi` (several repo leases in one transaction), remote workers (SSH, per-host hostres, slots mode needs its own ownership check before §13 holds).

## Alternatives
- Refactor v1 in Python; TypeScript; Rust: rejected in step 01 (static binary, exhaustiveness, agent iteration cost).
- Postgres, Temporal/Restate/DBOS: a second writer or a replay model the steps cannot satisfy.
- Lease acquisition as outbox commands in core: a hostres wait can last hours and breaks per-host hostres in Ф6 (F-2).
- A timer table (steps 04–05): every deadline already lives on its owner, and a second copy was a cancellation hazard (G-5).
- Speculative future-phase schemas validated by a patch file (steps 04–05): every Ф3 fix had to be made four times and Ф3 got no safer (G-16).
- Storing release receipts and settling them later (step 05): one projection by rev, from the terminal view, has no race (G-10).
- Recorded id allocations, engine watchdog timers, worker intents as engine events: each adds state or a round trip that id derivation, the unit or the run dir avoids.

## Consequences
- Every decision is a pure function of typed inputs; the same inputs give byte-equal outputs.
- Ф3 has 10 tables, 19 event kinds, 4 commands and 11 API operations; a later phase adds its own in one commit with its migration.
- An account slot is held while hostres queues a run; at about 30 tasks a day this is acceptable (F-2).
- faro cannot run work without hostres; that is the point.
- A lost acknowledgement never duplicates an effect (§13); a hostres minor version never stops faro (§9).
