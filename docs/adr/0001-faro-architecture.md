# ADR-0001: faro architecture

- Status: proposed (step 05: cross-model review 0002 applied; for Dima's review together with hostres)
- Date: 2026-11-26
- Inputs: plan of record and decision log; reviews `docs/reviews/0001-design-review.md` (F-n) and `0002-cross-model-review.md` (X-n); hostres ADR-0001 §2, §7 and `docs/client-integration.md` §0–§1 after hostres step 05. Fix logs: `plan/04-fix-log.md`, `plan/05-fix-log.md`.
- Related: [ADR-0002](0002-task-store.md) task store, [ADR-0003](0003-contracts-and-codegen.md) contracts, [ADR-0004](0004-agent-runs.md) agent runs, [PROJECT_SPEC](../PROJECT_SPEC.md), [phase-3-slice](../phase-3-slice.md)

## Context
v1 (25k lines) decides from prose (~40 regexes), keeps facts in several stores and has a 38-module import cycle. Dima's decisions: v2 in Go, own task store, `hostres` as a separate mandatory service, no preempt, roles first-class, multi-CLI and multi-subscription routing kept but simple, no regex anywhere. Review 0001's blockers (core API, IO in the write transaction, hostres client) are answered; review 0002 asked what each operation's other side does when an acknowledgement is lost, answered by one recovery contract per side effect (§15).

## Decision

### 1. Components and allowed dependencies
One Go module, one static binary `faro` (`serve`, `task`, `worker`, `checks`, `admin`). Ports and adapters; the core is pure.

| package | owns | may import (besides stdlib) |
|---|---|---|
| `contract` | Go types generated from `contracts/*.json` | nothing |
| `core/task`, `core/route`, `core/ops`, `core/queue`, `core/graph` | `Apply` per aggregate (task, routing facts, switches/alerts); `Schedule`; stage-graph evaluation | `contract`, lower `core/*` |
| `engine` | the single write loop; `IDSource`, clock | `core/*`, `store`, `notify`, `contract`, `clock` |
| `store` | DDL, sqlc queries, outbox | `contract` |
| `dispatch` | executes outbox commands, submits result inputs | `contract`, `store` (outbox API), `worker`, `notifyout` |
| `tracker`, `api` | intake, CLI verbs, HTTP `/v1`, SSE | `contract`, `engine` (submit), `store` (read) |
| `notify` | pure `For(input, derived) []Command` (F-20, X-14) | `contract` |
| `worker` | runs one `job.v1`: Recover, Prepare (workspace, run dir, prompt, hostres lease), Run, Attach, Stop, Collect, GC | `runner`, `workspace`, `roles`, `leases`, `vault`, `contract` |
| `runner` | claude/codex/agy adapters: argv, stream decode, terminal-event classification | `contract`, `clock`, `sysexec` |
| `roles` | role manifests → prompt bytes (no files written) | `contract` |
| `workspace`, `vault` | worktrees, checkpoints (Ф4); vault lane | `contract`, `gitx`, `clock` |
| `leases` | hostres.v1 client over the pinned contract: session, submit and replay of the stored request, cancel by request, lease watch | `contract`, `clock` |
| `health`, `notifyout` | health checks, hostres event subscriber; Discord adapter | `contract`, `store` (read), `leases` |
| `gitx`, `sysexec`, `clock` | primitives, each call with a timeout | stdlib only |

Rules: nothing imports `cmd/faro`; adapters never import `core`, `engine` or each other except through `worker`; only `engine` writes through `store`. `go-arch-lint` enforces the table. `forbidigo`/`depguard` forbid `regexp` in the whole module, tests included (NFR-19), and `os`, `os/exec`, `net`, `io/fs`, `database/*`, `time.Now`, `math/rand`, `crypto/rand` in `core/*` (NFR-6).

### 2. Pure core: inputs, derived events, decisions (F-17, F-29, F-30)
```go
func Apply(s State, in contract.Event, ids IDSource) (State, []contract.Event, []contract.Command, error) // per aggregate
func Schedule(snap Snapshot) []Decision // claim | admit | dep_failed; proposals only; snap.Now from the engine clock
```
- **Inputs** come from outside the core: human/API writes, worker and dispatch results, lease observations (`stage_run.lease_observed`), `timer.fired`, `config.applied`, health and hostres alerts, and scheduler decisions (`task.claimed`, `stage_run.admitted`, `dep.failed`). **Derived** events are written only by `Apply` and never fed back: `task.state_changed`, `stage_run.created`, `stage_run.stop_requested`, `gate.*`, `switch.expired`, `event.rejected`. `event.v1` marks each kind in `x-faro-origin`.
- One input = one `BEGIN IMMEDIATE` transaction: append the input, `Apply`, write state rows, append the derived events, add `notify.For(input, derived)` (over both, so an input `alert.raised` notifies; never for `notification_failed`, which shows on `/health` only, X-14) and `Apply`'s commands to the outbox, commit (FR-70). An invalid input appends only `event.rejected` (fail closed).
- After each commit the engine runs `Schedule` on a fresh snapshot and submits each decision as an input to the owning aggregate, until no decision is left.
- Every column group has one owner: `core/task`, `core/route` (Ф4), `core/ops` or the engine itself ([db.md](../db.md)). `core/queue` only proposes. A static table routes each input kind to the aggregates that apply it, in a fixed order; each writes only its own rows (e.g. `stage_run.failed(limit)`: core/task runs the ladder, core/route sets the cooldown).
- **Ids and order (X-17).** The engine gives each input a fresh UUIDv7; the k-th id `Apply` needs is *derived* from it (UUIDv7 with the input's `ts` and the first 74 bits of `sha256(input id ‖ k)`), so a replay reproduces every id byte for byte with nothing recorded. `config.applied` carries the whole config, so a replay uses the exact snapshot. The writer assigns integer `seq` to events, outbox rows and tasks; order, FIFO ties (`enqueue_seq`), cursors and fencing tokens use seq only; timers due together fire by `(created_seq, ordinal)`. Unit names carry 32 hex digits, never a dashed UUID.
- Time enters only as the input's `ts` and `Snapshot.Now` (aging, freshness, backoff). Table tests: (state, input) → (state, derived, commands); FR-23 and FR-27 are property tests; a replay test reapplies a production-shaped transition with shuffled map order.

### 3. Single writer and transactional outbox (F-13)
- SQLite WAL; `serve` takes an exclusive lock file (NFR-9). CLI and HQ write only through the API.
- `dispatch` runs commands of one stage run serially in seq order, others in parallel. **Each attempt is claimed through the writer before any IO** (`attempts + 1`, X-1); idempotency key = command id; the result carries `causation = command id` and the attempt. Dedupe key `(causation_id, kind, attempt)`; a result of an older attempt is `event.rejected(stale_attempt)`.
- **Stop never waits behind start (X-2).** `stop_job` dispatches while its run's start_job is in flight; core's `stop_job` cancels a `pending` start_job in the same transaction, aborts a `dispatched` one (closed by the run's terminal event), and no start_job of that run is dispatched again.
- After a crash, `pending` and `dispatched` rows run again as new attempts; a later start_job attempt runs Recover first (§15). Adapters are idempotent: unit name from the stage-run id, the stored hostres request with `request_id` = command id, `Idempotency-Key: <command id>` on callbacks. Discord is at-least-once.

### 4. Event envelope (`event.v1`)
`id` (UUIDv7), `seq`, `ts` (UTC), `kind`, `task_id`, `stage_run_id`, `actor {kind: dima|randy|agent|system|external, id}`, `causation_id` + `causation_kind` (event|command) + `causation_attempt`, `idempotency_key` (unique per actor), `payload` (schema per kind). Append-only; HQ, notify and reports read only events and the read API (FR-74).

### 5. Stage runs
A stage run is one attempt of one stage; its result is stored once; a retry is a new stage run.

| state | meaning | exits |
|---|---|---|
| `waiting` | created; needs an agent slot (agent kinds), an eligible account, a repo lease (integrate, vault deliver) | `stage_run.admitted` → `starting`; cancel → `stopped(cancel)` |
| `starting` | `start_job` in the outbox; the worker recovers or prepares (workspace, prompt, hostres lease, which may queue for hours) and spawns the unit | `stage_run.started` (also `recovered`) → `running`; `failed(spawn_error\|lease_lost\|unreconciled)`; cancel → `stopping` + `stop_job` at once |
| `running` | unit `faro-R<hex>.service` alive | valid result → `succeeded`; classified failure (watchdogs included) → `failed(class)`; stop request (cancel; lease loss by `stage_run.lease_observed`; Ф4 hold, steer) → `stopping` |
| `stopping` | cancel by request; `StopUnit` (SIGTERM, SIGKILL after `stop_grace_s` = `TimeoutStopSec`); checkpoint (Ф4) | valid result → `succeeded`, then the task applies the pending cancel/hold (F-8); classified failure → `failed(class)`; exit after cancel/hold/steer, or no unit ever ran → `stopped(reason)`; after lease loss → `failed(lease_lost)` |
| `succeeded`, `failed`, `stopped` | terminal | — |

- **A terminal result is reported only once the unit is inactive**, so the ladder never starts an attempt while an old process lives (X-3). `stage_run.started` is accepted in `starting` and `stopping`.
- `lost` is a failure class, not a state: unit inactive, no terminal event in `inv-N.stdout`, no `exit.json` (F-14, [ADR-0004](0004-agent-runs.md) §1). Liveness = systemd unit state plus `(pid, start time, boot_id)`; a query error keeps the run alive and alerts.
- **Interruptible kinds** (F-9, `work-type.v1` `x-faro-interruptible`): plan, execute, review, checks stop at once. On deliver, integrate, deploy and verify a cancel (Ф4: hold) is stored as `tasks.pending_intent` and applied at the stage boundary. A cancel after `landed` ends `cancelled` with the landed SHAs in the outcome.
- A worker result for a run that is not active, or for an older attempt, is `event.rejected(stale_run)`: this fences faro's acceptance of results.

### 6. Running agent CLIs (details: ADR-0004)
- The unit runs `faro worker exec <run dir>`, which owns the CLI process. stdout and stderr go byte for byte to the run dir, so a faro restart never kills an agent (F-14). The CLI runs with the **account home** (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`), never a per-run home.
- Structured output: claude `--json-schema` with `--output-format stream-json` if the Ф3 spike's fixtures pass, else `--output-format json` per invocation (raw stdout still captured); codex `--output-schema <file>`; agy native `--json-schema` if its fixtures pass, else file mode. The worker validates, gives one repair turn by resume, then `failed(invalid_output)` (FR-29).
- Classification reads only the typed fields of the terminal event; an unknown shape is `protocol_error` (FR-30). Watchdogs run **inside the unit** (`faro worker exec`), so they survive a faro restart and need no engine timer (X-3): `stall_s` without an event, `exit_grace_s` after the terminal event, the wall budget over `running` time (FR-37, FR-38); the cause goes to `exit.json`. Backstop: unit `RuntimeMaxSec`, whose `Result=timeout` is `budget_exhausted`.

**Retry ladder** (the only retry policy):

| `failure_class` | Ф3 action | from Ф4 |
|---|---|---|
| `limit` | `retry_backoff` timer until the terminal event's reset time, same candidate | `account_block` cooldown on (account, pool); next eligible candidate |
| `auth` | `failure` gate (a human logs in again) | `account_block` auth_failed until the credential hash changes; next candidate |
| `transient` | same candidate after 60 s, then 300 s; then `failure` gate | same |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | agent stage: resume the session up to 2 times, then a fresh session briefed from the last typed result (Ф4: checkpoint); faro stage: a new attempt (probe first, §15); then `failure` gate | same |
| `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` | `failure` gate | same |

The same `(stage, failure_class, signature)` twice in a row opens the gate at once; `limit` and `auth` are exempt, because they are account states (F-15). The signature hashes typed details only.

### 7. Routing (decision 4)
- **Entities** (`routing.v1`). A *model* has a CLI and a family (`claude-fable`, `gemini-pro`). An *account* has a CLI, a credential home, `max_concurrent` and an enabled flag. A *pool* is one quota window (`session`, `weekly`) of one account, matched by stable pool id, with `reserve_pct`, `max_age_s` and `applies_to {families, models}`. A pool without `applies_to` limits every model of its account; matching is by equality, never a glob.
- **Eligibility** (pure, `core/route`) of a candidate `(cli, model, effort)` on an account: enabled, below `max_concurrent`, no auth block, and **every pool that applies to the model** has a reading fresh by `collected_at`, remaining ≥ reserve, and no cooldown. A cooldown on (account, pool) blocks only the models the pool applies to. Unknown quota is ineligible (fail closed).
- **Choice.** Table `(work_type × stage × tier) → ordered candidates`, most specific row wins (FR-31). Take the first candidate with an eligible account. Accounts are ordered by the lowest (remaining − reserve) over the applicable weekly pools, highest first, ties by config order (Q2). If none is eligible, the run waits with one typed reason per candidate × account.
- **Pins and persistence.** A task pin (Ф4) is never overridden (FR-35); the resolved route is stored on the stage run and reused by its resumes (FR-34).
- **Ф3** runs one claude account with `usage_source: null` and no pools: no quota tracking, `limit` handled by the ladder. Quota readings, cooldowns and auth blocks arrive in Ф4 (`quota_readings`, `account_blocks`).

**Worked example (AC-5).** Account `claude-max` has pools `claude-max:session` and `claude-max:weekly-all` (no `applies_to`: all models) and `claude-max:weekly-fable` (`applies_to: {families: [claude-fable]}`), each with reserve 10 % (session 5 %). The table row for `research/execute` lists `claude-fable-5-2`, then `claude-opus-5-5`. Fresh readings: session 62 %, weekly-all 41 %, weekly-fable 4 %.

| candidate | pools that apply | check | result |
|---|---|---|---|
| claude/claude-fable-5-2 | session, weekly-all, weekly-fable | weekly-fable 4 < 10 | not eligible: `below_reserve` (`claude-max:weekly-fable`) |
| claude/claude-opus-5-5 | session, weekly-all | 62 ≥ 5, 41 ≥ 10 | eligible → chosen (second candidate) |

`GET /v1/routing` shows Fable `eligible: false` with reason `below_reserve` (`claude-max:weekly-fable`, until its reset) and Opus eligible: `contracts/next/examples/api.routing-status.ac5.json`. agy (`agy-main:pro` vs `agy-main:other`): `routing.agy-pro-vs-other.json`.

### 8. Roles and profiles
A role is the agent-skills manifest `roles/<id>/role.yaml` read at the pinned commit. faro needs a permission ceiling, a default model and compatible work types; until `role.yaml` has them they come from `[roles.<id>]` (`role-bridge.v1`); a role without an entry cannot be used. Effective permission = stage permission ∩ role ceiling (FR-20). Prompt order is fixed: stage preamble from the contract, role instructions, stage instructions, task brief and `AC-n` list, typed stage inputs. Its sha256 and the agent-skills commit are reported in `stage_run.started` (FR-21).

### 9. hostres dependency (hostres.v1; F-2, F-23, X-2, X-5, X-10, X-14)
faro is a `work`/`prod` client exactly as hostres `client-integration.md` §0–§1 (step 05); no off mode. The contract is vendored at one commit (`contracts/hostres/PIN.json`); faro keeps no mirror.

| aspect | faro behaviour |
|---|---|
| session | one per faro: tenant and holder `faro`, `bind_peer=false`, `ttl_s=300`, id and secret in a 0600 file, heartbeat every ttl/3; after a restart faro heartbeats the stored pair first (same leases, units untouched) |
| request | built once by core: `request_id` = start_job id, class `work` (Ф4 deploy `prod`), the whole cpu/mem/gpu need (no child leases; a GPU step declares `exclusive`), `profile_key = faro:<repo\|none>:<stage>[:<step>]`, `max_hold_s` = wall budget, `wait_timeout_s = null`; stored in the start_job payload before the first submit; retries and the cancel replay it |
| hold | `StartTransientUnit`, `Slice=<grant.slice>` (opaque), grant env, `ExecStart=hostres exec -- faro worker exec <run dir>`; exit 77 = confirm denied, payload never started (`confirmed_at` absent) → `failed(lease_lost)` |
| release | only after the unit is inactive (`success`/`failure`; `abandoned` on stop); a `draining` receipt has `usage: null` and is settled by a later `stage_run.lease_observed` |
| cancel while starting | abort Prepare, replay the stored request, release `abandoned`: `cancelled`/`released` → `stopped(cancel)` (a racing spawn is denied at confirm); `draining` → stop the unit first |
| lost | the lease leaves `granted` not by faro's release (`session_expired`, `operator_revoke`, tombstone, `unknown`) → `lease_observed` → `stop_requested(lease_lost)` + `stop_job` |
| new session | keep the old secret; read old leases, attach to or stop a `draining` one's unit, then submit in the new session |
| down, version | unreachable (3 failed connects in 5 s; not `503 daemon_recovering`) → new runs wait `hostres_unavailable`, units go on; unpinned major → `/health` red |
| received data | stored only as `common.v1` projections: unknown fields dropped, unknown enum values → `unknown` |
| events | `warning`/`alert` → `alert.raised(hostres_event)`, key `hostres:<host_id>:<event_id>`; cursor = max imported seq, committed with the import, reset to 0 if hostres's latest seq is lower (restore) |

hostres is FIFO by lease seq within a class and has no yield, so faro has none. faro's own leases (agent slots, the repo lease fenced by the admitting event's seq, account concurrency) live in its DB.

### 10. Pause, drain, hold
| control | phase | scope | effect | stored as |
|---|---|---|---|---|
| `pause` | Ф3 global; Ф4 repo, work type | switch | no task is claimed; running ones continue; intake still records | switch row: actor, reason, `expires_at` |
| `agent_slots` | Ф3 | global | capacity override | switch row |
| `drain` | Ф4 | global | no new stage run is admitted; status lists active runs | switch row |
| `hold` | Ф4 | one task | interruptible run → `stopping(hold)` with checkpoint; non-interruptible → pending intent; `release` resumes | task state + events |
| hostres `pause(classes)` | — | host | no grants for those classes; shown next to faro's pause in HQ | hostres |

### 11. Self-deploy (Ф4)
faro is a `dev.repo` target (X-9). Its deploy stage runs no unit: at that boundary core sets `drain` and emits `self_deploy {op_id = stage run id, sha}`, run as `faro-maint-<op hex>.service` outside `faro.service`. It waits for zero active units (Q6), **stops faro** (nothing can be acknowledged from here on), takes an offline backup, installs `faro-<sha>`, swaps the symlink and starts it (goose, `/health`, revision = sha); on failure it restores the backup (safe: nothing was acknowledged after it) and swaps back. It writes only `self-deploy-<op hex>.json`; the binary that starts records `self_deploy.verified` or `.rolled_back` (key `self_deploy:<op_id>`) from it **before** it reopens dispatch (F-22). No event exists between backup and marker, so HQ's cursor never rewinds; the hostres session survives (§9).

### 12. Remote-worker seams (design only; Ф6)
Every stage run is a `job.v1` run through `Worker`; a remote worker's `Prepare` leases from its own host's hostres (slots mode on macOS), hence acquisition is a worker concern (F-2). SSH with a pinned host key into `faro worker serve`; a bare mirror per repo; results fetched fast-forward only by stage-run id; command stages first. A missed heartbeat is `failed(lost)` (FR-89). Slots mode fences only the start (hostres OQ 6), so a Ф6 worker needs its own unit-ownership check before §15 holds there (X-5).

### 13. Stack
Go (static, `CGO_ENABLED=0`); SQLite WAL via `modernc.org/sqlite`; sqlc; goose (migrations split by phase, a backup before each; widening a CHECK uses the SQLite table-rebuild procedure); Go types generated from JSON Schema plus runtime validation ([ADR-0003](0003-contracts-and-codegen.md)); golangci-lint with `exhaustive`, `depguard`, `forbidigo`, `funlen`; `go-arch-lint`; go-systemd D-Bus; `log/slog`; `testing/synctest` with an injected clock.

### 14. Observability (decision 5)
Built on the event log and read queries; no metrics stack.

| signal | recorded as | read through |
|---|---|---|
| structured logs | `log/slog` JSON on stderr → journald: `ts`, `level`, `msg` (a fixed code, never parsed), and the applicable `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id` | `journalctl -u faro`; the DB is the durable record |
| per-task stage timeline | `task.state_changed`, `stage_run.*`, `gate.*` events | `GET /v1/tasks/{id}` `timeline` (FR-71) |
| run time vs wait time per reason | `running_s` per run (FR-38); `wait_s_by_reason` in `task.claimed`/`stage_run.admitted` (primary reason per `Schedule` pass; `unattributed_wait_s` after a restart); hostres queue time from the receipt | timeline, insight `time` |
| tokens and cost | `invocations` rows (per CLI process), the only usage source: run, stage and task totals are sums over them (X-19); `partial` when there was no terminal event | stage run, task `totals`, insight `cost` |
| quota per pool over time | `quota_readings` (Ф4) | `/v1/routing`, insight `quota_by_pool` |
| hostres usage per lease | projected release receipt (waited, held, usage) on the stage run, settled by `stage_run.lease_observed` after a drain; hostres `/v1/metrics` for aggregates | stage run, `/v1/health` |
| `/health` | DB, engine lag, outbox backlog, overdue timers, hostres reachability, contract and session, runner versions, disk, last GC and backup, open alerts | `GET /v1/health` (FR-80) |
| alerts | `alert.raised`/`alert.cleared` with a typed kind; delivered by `send_notification` | Discord, `/v1/health` |

Retention: events, stage runs, invocations and run manifests forever (backed up); raw CLI logs ≥ 30 days (`cli_log_retention_days`); worktrees and run dirs by `gc` settings; journald by host policy.

### 15. Recovery contracts (X-1, X-2, X-3, X-7, X-8, X-9)
Each side effect has a durable intent written **before** it, a probe run **after** any ambiguous outcome, and **one** resulting event. Worker intents are run-dir files (temp + rename + fsync) that Recover reads before any relaunch; an undecidable probe is `failed(unreconciled)` → `failure` gate. Scenarios: [acceptance-scenarios](../acceptance-scenarios.md).

| side effect | intent (before) | probe (after) | one event |
|---|---|---|---|
| unit start | start_job row (job, stored request); `job.json`; `exec.json` before the CLI | unit active → attach; inactive with `exit.json`/`inv-*` → Collect; not confirmed, no unit → start; confirmed, nothing left → `lost` or the stage's probe | `started(recovered)`, ≤ 1 terminal |
| cancel in `starting` | `stop_job` row, dispatched at once | replay request, release `abandoned`, `StopUnit` | `stopped(cancel)`, also with no unit |
| lease loss | `stop_requested(lease_lost)` + `stop_job` with the observation | `StopUnit`, wait inactive; a result in grace wins | `failed(lease_lost)` or `succeeded` |
| vault push (Ф3) | `intent.json {ref, expected_old, commit, path, blob}`; path, blob pure in task + source | commit reachable or path has this blob → original SHA; other blob → `path_exists`; else push on the new tip (≤ 3) | `succeeded(delivery)` |
| integrate push (Ф4) | `intent.json` per repo `{ref, expected_old, merge_commit, head}`; merge rebuilt from it in a fresh worktree | `merge_commit` reachable → `landed(merge_commit)`; else retry on the new tip | `succeeded(integration)` |
| deploy, rollback (Ф4) | target repo lease (serial); `intent.json {op_id, predecessor = probed live, to}` | live = `to` → done; = predecessor / `expected_live` → run (entrypoints are idempotent per revision); else `superseded`; no answer → `probe_failed` | `succeeded(deploy)`; the last two gate |
| self-deploy (Ф4) | `self_deploy {op_id}` row; marker file | marker read before dispatch reopens | `self_deploy.verified`/`.rolled_back` |
| notification | `send_notification` row | none (at-least-once) | `command.completed`/`.failed` |

## Alternatives
- Refactor v1 in Python; TypeScript; Rust: rejected in step 01 (static binary, exhaustiveness, agent iteration cost).
- Postgres, Temporal/Restate/DBOS: a second writer or a replay model the steps cannot satisfy.
- Lease acquisition as outbox commands in core (step 01): a hostres wait can last hours and breaks per-host hostres in Ф6 (F-2).
- Pid-bound hostres session: every faro restart would drop its leases (hostres H-7).
- Lookup tables for high-churn enums (F-32 item 3): rejected for CHECKs on the column, as the brief requires; a phase migration rebuilds the table, which takes seconds at faro's size.
- Prometheus/Grafana: more to run than read queries over data we already store.
- Weighted-random routing (v1): not reproducible.
- Recorded id allocations (X-17), engine watchdog timers (X-3), an online API quiesce for self-deploy (X-9), worker intents as engine events: each adds state or a round trip that id derivation, the unit, stopping the daemon or the run dir avoids.

## Consequences
- Every decision is a pure function of typed inputs, and the same inputs give byte-equal outputs, so table tests and replay work.
- Ф3 compiles only its own vocabulary; each phase adds values through `contracts/next/vocabulary.json` and one migration.
- An account slot is held while hostres queues a run; at about 30 tasks a day this is acceptable (F-2).
- faro cannot run work without hostres; that is the point.
- A CLI format change breaks one adapter and its fixtures, never core.
- A lost acknowledgement never duplicates an effect (§15); a hostres minor version never stops faro (projections, §9).
