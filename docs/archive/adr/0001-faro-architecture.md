> Historical, not authoritative. Current: docs/ARCHITECTURE.md §1–§8.

# ADR-0001: faro architecture

- Status: proposed (step 06: Ф3 cut to its exit gate, then review 0003 fixed; step 07: verification 0004 closed; amended 2026-11-28 by [ADR-0006](0006-f3-hardening-and-ownership.md) H1/H1b/H1c)
- Date: 2026-11-26 (amended 2026-11-28)
- Inputs: plan of record and decision log; reviews 0001 (F-n), 0002 (X-n), 0003 (G-n), 0004 (V-n), 0016 (H1b); hostres ADR-0001 and `docs/client-integration.md` §0–§1 at hostres `a7876d2`; H1 audit (`plan/trap-hunt.md`, `plan/trap-hunt-verify.md`). Fix logs: `plan/04-fix-log.md` … `plan/07-fix-log.md`.
- Related: [ADR-0002](0002-task-store.md) task store, [ADR-0003](0003-contracts-and-codegen.md) contracts, [ADR-0004](0004-agent-runs.md) agent runs, [ADR-0006](0006-f3-hardening-and-ownership.md) hardening & ownership, [PROJECT_SPEC](../PROJECT_SPEC.md), [phase-3-slice](../phase-3-slice.md)

## Context
v1 (25k lines) decides from prose (~40 regexes), keeps facts in several stores and has a 38-module import cycle. Dima's decisions: v2 in Go, own task store, `hostres` as a separate mandatory service, no preempt, roles first-class, multi-CLI and multi-subscription routing kept but simple, no regex anywhere. Three reviews found that every extra table, event and phase patch hid a recovery bug. Step 06 therefore designs **only what the Ф3 exit gate needs** (10 real `research` tasks plus the read-only HQ panel); each later phase designs its own contracts and migration when it starts (§Later).

## Decision

### 1. Components and allowed dependencies
One Go module, one static binary `faro` (`serve`, `task`, `worker`, `admin`). Ports and adapters; the core is pure.

| package | owns | may import (besides stdlib) |
|---|---|---|
| `contract` | Go types generated from `contracts/*.json` | nothing |
| `core/task`, `core/ops`, `core/queue`, `core/graph` | `Apply` per aggregate (task and its runs; switches, alerts, maintenance); `Schedule`; stage-graph evaluation | `contract`, lower `core/*` |
| `worktype` | strict byte-only loader for work-type declarations, cross-file alias checks, canonical JSON sha256 | `contract`, `contract/decode`, `core/graph` |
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
func Evaluate(snap Snapshot) (*Decision, WaitMap) // next claim | admit | gate default | switch expiry, plus live waits; snap.Now from engine clock (D-114)
```
- **Inputs** (14 kinds) come from outside the core: API writes (`task.submitted`, `task.cancelled`, `gate.answered`, `switch.set`), scheduler decisions (`task.claimed`, `stage_run.admitted`, and `gate.answered`/`switch.set` with actor `system` at a deadline), worker and dispatch results (`stage_run.started`, `stage_run.ended`, `command.finished`), lease views (`stage_run.lease_observed`), and engine inputs (`config.applied`, `alert.raised`, `alert.cleared`, `hostres.event_imported`). **Derived** events (5) are written only by `Apply`: `task.state_changed`, `stage_run.created`, `gate.opened`, `gate.closed`, `event.rejected`. `event.v1` marks each kind in `x-faro-origin`.
- One input = one `BEGIN IMMEDIATE` transaction: check idempotency (`EventByIdempotencyKey` across all 4 write endpoints before admission rules or replay selection, D-121; cross-endpoint key reuse → `409 idempotency_conflict`), append the input (the writer assigns its `seq`), `Apply` with that envelope, write state rows, append derived events, add `notify.For(input, derived)` and `Apply`'s commands to the outbox, commit (FR-70). Known non-intake API write inputs rejected by `Apply` commit both the input row (keeping `idempotency_key`) and its derived `event.rejected` (`causation_id = input.id`) in that transaction so replays reproduce the mapped HTTP error rather than `200` (D-119, D-121); pre-persist intake failures store nothing (FR-1), and unpersistable unknown kinds append only `event.rejected {rejected_kind, schema_invalid}` (G-9, R-6). Fresh intake validation, including `reject_if_paused`, runs atomically inside `task.submitted`'s `BEGIN IMMEDIATE` transaction after the idempotency lookup (D-114, D-121).
- **One writer snapshot per scheduling decision (D-114).** After each commit, and at the next deadline, the engine reads the clock once as `now` and loops in-place: each iteration runs `readSnapshot(now) → core/queue.Evaluate(snap) → apply decision` inside **one** `BEGIN IMMEDIATE` transaction (never buffering decisions across transactions), until `Evaluate` yields no decision; only then does it ask `NextDeadline(now)` for the earliest deadline **after** `now` (V-6). The `/v1` read API calls the same `core/queue.Evaluate` over a `store.ReadTx` snapshot. **Deadlines live on their owners**: `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after`, `outbox.not_before`; there is no timer table. Every proposal is level-triggered from rows, so a missed wake-up only delays it; due work that still waits (a retry behind a busy account) waits for a commit, never spins, and keeps its `retry_after` for the wait split.
- **A decision names what it acts on** and `Apply` re-checks it at its own seq: a switch expiry carries `expires_set_seq` (the seq that made the row) and applies only while that row is active and due, never to an operator's newer row (V-7).
- **Owners.** Every column group has one owner: `core/task`, `core/ops` or the engine itself ([db.md](../db.md)). `core/queue` only proposes. A static table routes each input kind to the aggregates that apply it, in a fixed order.
- **Ids and order (X-17).** The engine gives each input a fresh UUIDv7; the k-th id needed while applying it is *derived* from it (UUIDv7 with the input's `ts` and the first 74 bits of `sha256(input id ‖ k)`). One cursor `k` per input is shared, in that fixed order, by every aggregate that applies it and then by `notify.For`, so no two derived ids collide (G-14). The writer assigns integer `seq` to events, outbox rows and tasks; order, FIFO ties (`enqueue_seq`), cursors and fencing tokens use seq only. A fencing token is the admitting event's own envelope `seq`, which `Apply` receives; no payload carries it (G-8). Unit names carry 32 hex digits, never a dashed UUID.
- **Time** enters only as the input's `ts` and `Snapshot.Now`. Every SQLite timestamp column and query parameter uses canonical fixed-width 30-char UTC (`2006-01-02T15:04:05.000000000Z`, D-116) so lexical comparison is exact. Wait attribution has no pass-to-pass state: a decision's wait split (`paused_s`, `retry_backoff_s`, `contention_s`) is computed at decision time from durable rows only (pause history in `switches`, `retry_after`, the waiter's creation time) (G-14). Table tests: (state, input) → (state, derived, commands); FR-23 and FR-27 are property tests; a replay test reapplies a production-shaped transition with shuffled map order.

### 3. Single writer and transactional outbox
- SQLite WAL; `serve` takes an exclusive lock file (NFR-9). CLI and HQ write only through the API.
- **Startup requeue and pending-only dispatch (D-118).** At startup, after acquiring `lock_file` and before `dispatch` starts, one transaction runs `RequeueDispatchedCommands` (`dispatched → pending`, preserving `attempts >= 1` so crashed starts still run Recover). `DispatchableCommands` and `ClaimCommandAttempt` operate on `state = 'pending'` only, so live `dispatched` runs never starve `LIMIT` and can never be re-claimed during the same daemon lifetime.
- `dispatch` runs commands of one stage run serially in seq order (checking earlier `pending` or `dispatched` rows of that run), others in parallel. **Each attempt is claimed through the writer before any IO** (`attempts + 1`, X-1); the result carries `causation = command id` and the attempt; dedupe `(causation_id, kind, attempt)`; an older attempt's result is `event.rejected(stale_attempt)`.
- **Stop never waits behind start (X-2, D-115).** `stop_job` dispatches while its run's `start_job` is in flight, immediately cancelling the local `start_job` context without waiting for a long-running start; the worker fences and reconciles only the bounded submit/spawn section (ADR-0004 §1). Once a run has a `stop_job`, its `start_job` is never dispatched again: `ClaimCommandAttempt` of a `start_job` re-checks in the same statement that the run is `starting` or `running` and has no `stop_job` (V-10).
- **Every open row of a run closes with it (G-1).** In the transaction of `stage_run.ended`, the reporting command becomes `done` and every other open row of that run (a start_job that lost the race, a stop_job that never ran) becomes `cancelled` by that event (`CloseRunCommands`). No stop_job outlives its run, and nothing loops on `stale_run`.
- After a crash, startup requeue moves `dispatched` rows back to `pending` so they run as new attempts; a later `start_job` attempt runs Recover first (§13). Adapters are idempotent: unit name from the stage-run id, the stored hostres request with `request_id` = command id, `Idempotency-Key: <command id>` on callbacks. Discord is at-least-once; `outbox.not_before` is permitted on `run_maintenance` and `send_notification` (notification retry mechanics in step 13).
- `run_maintenance` carries `not_before`: `core/ops` keeps one open `trigger = 'schedule'` row per kind (`gc`, `backup`), enforced by partial unique index `outbox_open_scheduled_maint`; every `command.finished` of a `trigger = 'schedule'` row unconditionally emits the next with `not_before = ts + gc_every_s|backup_every_s` (both `ok: true` and `ok: false`, D-118). `outbox_stuck` / `outbox_due` counts due `pending` rows.

### 4. Event envelope (`event.v1`)
`id` (UUIDv7), `seq`, `ts` (UTC), `kind`, `task_id`, `stage_run_id`, `actor {kind: dima|randy|agent|system|external, id}`, `causation_id` + `causation_kind` (event|command) + `causation_attempt`, `idempotency_key` (unique per actor), `payload` (schema per kind). Append-only; HQ, notify and reports read only events and the read API (FR-74).

### 5. Stage runs
A stage run is one attempt of one stage; its result is stored once; a retry is a new stage run.

| state | meaning | exits |
|---|---|---|
| `waiting` | created; needs an agent slot, an account, the repo lease (vault deliver), or `retry_after` to pass | `stage_run.admitted` → `starting`; cancel → `stopped(cancel)` at once, for every kind (G-5) |
| `starting` | `start_job` in the outbox; the worker recovers or prepares (workspace, prompt, hostres lease, which may queue for hours) and spawns the unit | `stage_run.started` → `running`; `ended(failed: spawn_error\|lease_lost)`; cancel → `stopping` + `stop_job` at once |
| `running` | unit `faro-R<hex>.service` alive | `ended(succeeded)`; `ended(failed: class)`; cancel (interruptible kinds) or lease loss → `stopping` + `stop_job` |
| `stopping` | cancel by request; `StopUnit` (SIGTERM, SIGKILL after `stop_grace_s` = `TimeoutStopSec`) | `ended(succeeded)` (a valid result in grace is stored), `ended(failed)`, `ended(stopped)` after a cancel; after lease loss → `failed(lease_lost)`. For the task, a recorded cancel wins whatever the run reports (V-11, ADR-0002 §3) |
| `succeeded`, `failed`, `stopped` | terminal; the repo lease frees, every open command of the run closes | — |

- **One terminal event**, `stage_run.ended {state, result | failure}`, sent only once the unit is inactive, so the ladder never starts an attempt while an old process lives (X-3).
- **`stage_run.started` is accepted once per run**, in `starting` or `stopping`, from the start_job attempt or from the stop_job that found a prepared run with `started_at` null; so `temp_dir`, workspace and lease ids are never lost by a stop during `starting` (G-1). Its lease ref is **resolved before it is sent** (§9 cancel by request), so no run records a null lease that hostres granted (V-3). Recover skips it when the run already has `started_at` (dispatch passes `run_started_at`) and goes straight to Attach or Collect.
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

### 9. hostres dependency (hostres.v1 at `a7876d2`)
faro is a `work` client exactly as hostres `client-integration.md` §0–§1; no off mode. The contract is vendored (`contracts/hostres/PIN.json`); faro keeps no mirror.

| aspect | faro behaviour |
|---|---|
| sessions file | `leases` serializes `{current, retiring[]}` (0600, temp + rename + fsync) with a plain mutex (D-115, D-123). On start faro heartbeats `current`; `session_ended` moves it to `retiring` and opens a new current. `Prepare` acquires a reference on `S` and persists `(hostres_session_id = S, hostres_request_id = request_id)` in SQLite before the first `POST /v1/leases` send. **`stage_run.ended` alone never drops `S`:** the session reference is held until `reconcileIntent` returns a terminal lease state or a confirmed `404` in the current `history_gen` (and once `hostres_lease_id` is recorded, while open in `OpenLeases`). Startup queries SQLite for persisted unreconciled intents and `OpenLeases` before allowing any retirement. A retiring session `S` is dropped only when no active submit holds `S` and no SQLite `stage_runs` row references `S` with an unreconciled intent or open lease (or stale `lease_gen` during `rescan_needed = 1`) (G-2, V-4, ADR-0006 §1.3) |
| request | built once and completely by `core/task` from contract-generated `x-faro-resource-profiles` (D-117): `request_id` = start_job id (UUIDv7), class `work`, the whole cpu/mem/gpu need, `max_hold_s` = wall budget, `wait_timeout_s = null`; stored in the start_job payload; `reconcileIntent` and cancel replay it |
| lease.json | Prepare persists `(hostres_session_id, hostres_request_id)` in SQLite before the first submit (D-123) and writes `lease.json {session_id, request_id, lease_id, seq}` to the run dir **before** `StartTransientUnit` under the local per-run spawn mutex (D-115, D-123). Invariant: a unit exists only if `lease.json` names its lease (G-2) |
| hold | `StartTransientUnit`, `Slice=<grant.slice>`, grant env (incl. `HOSTRES_MEM_MIB`), `ExecStart=hostres exec -- faro worker exec <run dir>`; exit codes per hostres CI §0 (ADR-0004 §1, G-6) |
| release | only after the unit is inactive (`success`/`failure`; `abandoned` on stop). The receipt is acted on, never stored; a `410` tombstone or `409` means the lease ended or drains for another reason |
| lease watcher | long-polls every recorded open lease (`OpenLeases`: `hostres_lease_id IS NOT NULL` and `lease_json IS NULL` or `state IN ('queued', 'granted', 'draining')`, excluding `'unknown'` and terminal states, D-123) until terminal, across restarts, and submits `stage_run.lease_observed {lease, history_gen}` (key `lease:<gen>:<id>:<rev>`, or `lease:<gen>:<id>:not_found` for confirmed 404). The engine fences observations against `hostres_cursor.history_gen` and persists `core/task`'s accepted aggregate (`UpdateStageRunLease`, highest `(gen, rev)`, preserving terminal views on terminal runs, R-9c; pre-`started` views populate `hostres_lease_id`, ADR-0006 §1.3/§3). A hostres lease event is only a **trigger**: the watcher then GETs the view; the event payload is never stored (V-2) |
| lost | in `starting` or `running`, a view that left `granted` other than by faro's release (or `unknown`) → `stopping(lease_lost)` + `stop_job` |
| resolve, then cancel | One function `reconcileIntent` resolves any persisted `(S, request_id)` intent before `stage_run.started` (V-3, D-123): if `hostres_lease_id` is already known → done; while `S` is current → resend `POST /v1/leases` with `request_id` (hostres FR-10); once `S` ended → **never replay in a newer session** but call `GET /v1/sessions/S/lease?request_id=` with `S`'s secret (hostres FR-27: 200 → L's view, `404 unknown_lease` → it never landed and never will, V-4). Retries with capped backoff **without a bound** (run stays in `starting`/`stopping`, showing `hostres_unavailable` wait and raising `hostres_unreachable` alert after a fixed time). Then end it: release `abandoned` if `S` is current, else the view is final. A resolved "never landed" is the only `hostres_lease: null`; no lease id means no unit (G-2) |
| history loss | `410 cursor_unknown`, a view with a lower rev than the stored one, or confirmed `404` for a recorded lease → serialized in `leases` with `observed_gen` (idempotent; stale `observed_gen` ignored, D-115, D-123). `leases` cancels all `observed_gen` watchers/subscriber, runs generation-fenced `ResetHostresHistory` (`seq = 0`, `history_gen + 1`, `rescan_needed = 1`), unconditionally re-reads every `OpenLeases` lease, runs `reconcileIntent` for persisted unreconciled intents, and re-reads every lease of faro's sessions in `GET /v1/status`, committing `MarkHostresRescanComplete` (`rescan_needed = 0`) only after all rescan updates/releases commit; on restart, `rescan_needed = 1` finishes before long-polls or SSE resume. The first view per lease in the new gen is the baseline whatever its rev; a confirmed `404` submits `lease.state = unknown` (excluded from `OpenLeases` → stopping `lease_lost`); a still-held lease of a terminal run is released `abandoned`, its stored terminal view kept (V-5, ADR-0006 §1.3) |
| down, version | unreachable (3 failed connects in 5 s, or `503` for > 30 s) → new runs and runs in `reconcileIntent` wait `hostres_unavailable` (and `hostres_unreachable` alert fires after a fixed time, D-123), units go on; unpinned major → `/health` red |
| received data | stored only as `common.v1` projections (`hostres_lease`; `hostres_wait` live pass-through attached only when `(lease_id, history_gen)` matches the SQLite snapshot row, else `null`, D-121): unknown fields dropped, unknown enum values → `unknown` |
| events | subscriber cursor `(instance_id, seq)` in `hostres_cursor`, advanced via generation- and `rescan_needed`-fenced `AdvanceHostresCursor` by every imported event (info included) in the import transaction; `410 cursor_unknown` (hostres DB restored) → history loss (above), re-read from `since=0`, the key `hostres:<host_id>:<event_id>` drops duplicates. A warning/alert becomes one `hostres.event_imported` and one notification, never an open alert, so `/health` never sticks yellow (G-13) |

hostres is FIFO by lease seq within a class and has no yield, so faro has none. faro's own capacities (agent slots, the vault repo lease, account concurrency) are computed from active stage runs.

### 10. Pause
| control | scope | effect | stored as |
|---|---|---|---|
| `pause` = 1 | global | no task is claimed; running ones continue; intake still records (Q7; `reject_if_paused` checked transactionally, D-114) | switch row: actor, reason, `expires_at` |
| `agent_slots` | global | capacity override `0..64` (null = config `1..64`); lowering below active usage is accepted and blocks new claims/admissions while active runs drain (no preempt, D-006, D-117) | switch row |
| hostres `pause_work` | host | no grants for `work`; shown in `/health` from hostres | hostres switch |

Clearing is setting the default; expiry is a `switch.set {cause: expired}` decision, notified (FR-84).

### 11. Stack
Go (static, `CGO_ENABLED=0`); SQLite WAL via `modernc.org/sqlite`; sqlc; goose (one migration per phase, a backup before each); Go types generated from JSON Schema plus runtime validation ([ADR-0003](0003-contracts-and-codegen.md)); golangci-lint with `exhaustive`, `depguard`, `forbidigo`, `funlen`; `go-arch-lint`; go-systemd D-Bus; `log/slog`; `testing/synctest` with an injected clock.

### 12. Observability (decision 5)
| signal | recorded as | read through |
|---|---|---|
| structured logs | `log/slog` JSON on stderr → journald: `ts`, `level`, a fixed `msg` code, and the applicable `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id` | `journalctl -u faro` |
| stage timeline, run vs wait time | `task.state_changed`, `stage_run.*`, `gate.*`; `running_s`; the wait split on `task.claimed`/`stage_run.admitted`; hostres wait per reason on the lease projection | `GET /v1/tasks/{id}`, insight `time` |
| tokens and cost | `invocations` rows only (`cost_usd` exact decimal `TEXT`, summed in Go, D-116); totals are sums (X-19) | stage run, task totals, insight `cost` |
| hostres usage per lease | the terminal lease projection (`usage`, `waited_ms`, `wait_ms_by_reason`) | stage run |
| `/health` | DB, engine lag, due outbox rows, next deadline, hostres reachability, contract and sessions, runner versions, disk, last GC and backup, open alerts, hostres warnings in 24 h | `GET /v1/health` (FR-80) |
| alerts | `alert.raised`/`alert.cleared` for stateful conditions; `send_notification` | Discord, `/v1/health` |

Retention: events, stage runs, invocations and manifests forever (backed up); raw CLI logs ≥ 30 days; run dirs and workspaces by `maintenance` settings.

### 13. Recovery contracts
Each side effect has a durable intent written **before** it, a probe run **after** any ambiguous outcome, and **one** resulting event. Worker intents are run-dir files (temp + rename + fsync) read before any relaunch; an undecidable probe is `failed(unreconciled)` → `failure` gate. Scenarios: [acceptance-scenarios](../acceptance-scenarios.md).

| side effect | intent (before) | probe (after) | one event |
|---|---|---|---|
| hostres submit | SQLite `stage_runs (hostres_session_id, hostres_request_id)` before first send; then `lease.json {lease_id, seq}` before spawn | one unbounded `reconcileIntent` (resend `POST /v1/leases` in current `S` per hostres FR-10, or `GET /v1/sessions/S/lease?request_id=` in ended `S` per FR-27; never replay in a newer session unless `404`, V-4, D-123) on live attempt, stop, and restart | `started` carries the resolved ref (or `null` only on confirmed `404`) |
| unit start | start_job row (job, stored request); `job.json`; `exec.json` before the CLI | on `StartTransientUnit` timeout or crash: reconcile pending systemd start job and unit state (`ListJobs`/`GetUnit`): active → attach; inactive with `exit.json`/`inv-*` → Collect; not confirmed, no unit/job → start (or `spawn_error` on live timeout); confirmed, nothing left → `lost` (D-120) | `started(recovered)` unless already started, then one `ended` only once unit & job are inactive |
| cancel in `starting` | `stop_job` row, dispatched at once; the start claim fails from then on (V-10) | resolve the lease (§9), then `stage_run.started` if prepared; the lease ends as §9; `StopUnit` | `ended(stopped)`, also with no unit |
| lease loss | `stopping(lease_lost)` + `stop_job` | `StopUnit`, wait inactive; a result in grace is stored and advances the task | `ended(failed: lease_lost)` or `ended(succeeded)` |
| vault push | validate candidate `ref` (bounded Cyrillic slug, `<= 471` chars, D-119) and front-matter first; then `intent.json {ref, expected_old, commit, path, blob}` in `delivery_dir`, shared by every deliver attempt; the first path in it is never re-derived (V-14); bytes pure in the job's research result and inputs (V-9) | commit reachable or path has this blob → original SHA; other blob → `path_exists`; else push on the new tip (≤ 3) | `ended(succeeded: delivery)` |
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
