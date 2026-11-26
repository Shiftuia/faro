# ADR-0001: faro architecture

- Status: proposed (step 04: review 0001 and decisions applied; for Dima's review together with hostres)
- Date: 2026-11-26
- Inputs: plan of record and decision log; review `docs/reviews/0001-design-review.md` (F-n); hostres ADR-0001 and `docs/client-integration.md` §1 (hostres.v1). Fix log: `plan/04-fix-log.md`.
- Related: [ADR-0002](0002-task-store.md) task store, [ADR-0003](0003-contracts-and-codegen.md) contracts, [ADR-0004](0004-agent-runs.md) agent runs, [PROJECT_SPEC](../PROJECT_SPEC.md), [phase-3-slice](../phase-3-slice.md)

## Context
v1 (25k lines) decides from prose (~40 regexes), keeps facts in several stores and has a 38-module import cycle. Dima's decisions: v2 in Go, own task store, `hostres` as a separate mandatory service, no preempt, roles first-class, multi-CLI and multi-subscription routing kept but simple, no regex anywhere. The review found three blockers (core API, IO inside the write transaction, hostres client side); this version answers them and cuts Ф3 to its own vocabulary.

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
| `notify` | pure `For(event) []Command` (F-20) | `contract` |
| `worker` | runs one `job.v1`: Prepare (workspace, run dir, prompt, hostres lease), Run, Attach, Stop, Collect, GC | `runner`, `workspace`, `roles`, `leases`, `vault`, `contract` |
| `runner` | claude/codex/agy adapters: argv, stream decode, terminal-event classification | `contract`, `clock`, `sysexec` |
| `roles` | role manifests → prompt bytes (no files written) | `contract` |
| `workspace`, `vault` | worktrees, checkpoints (Ф4); vault lane | `contract`, `gitx`, `clock` |
| `leases` | hostres.v1 client (session, leases) | `contract`, `clock` |
| `health`, `notifyout` | health checks, hostres event subscriber; Discord adapter | `contract`, `store` (read), `leases` |
| `gitx`, `sysexec`, `clock` | primitives, each call with a timeout | stdlib only |

Rules: nothing imports `cmd/faro`; adapters never import `core`, `engine` or each other except through `worker`; only `engine` writes through `store`. `go-arch-lint` enforces the table. `forbidigo`/`depguard` forbid `regexp` in the whole module, tests included (NFR-19), and `os`, `os/exec`, `net`, `io/fs`, `database/*`, `time.Now`, `math/rand`, `crypto/rand` in `core/*` (NFR-6).

### 2. Pure core: inputs, derived events, decisions (F-17, F-29, F-30)
```go
func Apply(s State, in contract.Event, ids IDSource) (State, []contract.Event, []contract.Command, error) // per aggregate
func Schedule(snap Snapshot) []Decision // claim | admit | dep_failed; proposals only; snap.Now from the engine clock
```
- **Inputs** come from outside the core: human/API writes, worker and dispatch results, `timer.fired`, `config.applied`, health and hostres alerts, and scheduler decisions (`task.claimed`, `stage_run.admitted`, `dep.failed`). **Derived** events are written only by `Apply` and never fed back: `task.state_changed`, `stage_run.created`, `stage_run.stop_requested`, `gate.*`, `switch.expired`, `event.rejected`. `event.v1` marks each kind in `x-faro-origin`.
- One input = one `BEGIN IMMEDIATE` transaction: append the input, `Apply`, write state rows, append the derived events, add `notify.For(derived)` and `Apply`'s commands to the outbox, commit (FR-70). An invalid input appends only `event.rejected` (fail closed).
- After each commit the engine runs `Schedule` on a fresh snapshot and submits each decision as an input to the owning aggregate, until no decision is left.
- Every column group has one owner: `core/task`, `core/route` (Ф4), `core/ops` or the engine itself ([db.md](../db.md)). `core/queue` only proposes. A static table routes each input kind to the aggregates that apply it, in a fixed order; each writes only its own rows (e.g. `stage_run.failed(limit)`: core/task runs the ladder, core/route sets the cooldown).
- **Ids and order.** Identity ids are UUIDv7 from the engine's `IDSource` (a counter in tests), so `Apply` is deterministic. The writer assigns integer `seq` to events, outbox rows and tasks; order, FIFO ties (`enqueue_seq`), cursors (`since=`) and fencing tokens use seq only. Unit names carry 32 hex digits, never a dashed UUID.
- Time enters only as the input's `ts` and `Snapshot.Now` (aging, freshness, backoff). Table tests: (state, input) → (state, derived, commands); FR-23 and FR-27 are property tests.

### 3. Single writer and transactional outbox (F-13)
- SQLite WAL; `serve` takes an exclusive lock file (NFR-9). CLI and HQ write only through the API.
- `dispatch` runs `pending` commands of one stage run serially in seq order; others in parallel. Each executes with idempotency key = command id; its result is an input with `causation = command id` and the dispatch attempt. Dedupe key: `(causation_id, kind, attempt)`.
- When core emits `stop_job` for a run whose `start_job` is still `pending`, the engine sets that row `cancelled` in the same transaction.
- After a crash, `pending` and `dispatched` rows run again. Adapters are idempotent: the unit name is derived from the stage-run id, the hostres `request_id` is the start_job id, `post_callback` sends `Idempotency-Key: <command id>`. Discord may show a duplicate message (at-least-once, accepted).

### 4. Event envelope (`event.v1`)
`id` (UUIDv7), `seq`, `ts` (UTC), `kind`, `task_id`, `stage_run_id`, `actor {kind: dima|randy|agent|system|external, id}`, `causation_id` + `causation_kind` (event|command) + `causation_attempt`, `idempotency_key` (unique per actor), `payload` (schema per kind). Append-only; HQ, notify and reports read only events and the read API (FR-74).

### 5. Stage runs
A stage run is one attempt of one stage; its result is stored once; a retry is a new stage run.

| state | meaning | exits |
|---|---|---|
| `waiting` | created; needs an agent slot (agent kinds), an eligible account, a repo lease (integrate, vault deliver) | `stage_run.admitted` → `starting`; cancel → `stopped(cancel)` |
| `starting` | `start_job` in the outbox; the worker prepares (workspace, prompt, hostres lease, which may queue for hours) and spawns the unit | `stage_run.started` → `running`; `failed(spawn_error)`; cancel → `stopping` (a pending start_job is cancelled, F-13) |
| `running` | unit `faro-R<hex>.service` alive | valid result → `succeeded`; classified failure → `failed(class)`; stop request (cancel, stall, budget, lease loss; Ф4 hold, steer) → `stopping` |
| `stopping` | SIGTERM; checkpoint (Ф4); `stop_grace_s` | valid result → `succeeded` and the task applies the pending cancel/hold after routing it (F-8); classified failure → `failed(class)`; exit after cancel/hold/steer → `stopped(reason)`; after stall, budget or lease loss → `failed(stalled\|budget_exhausted\|lease_lost)` |
| `succeeded`, `failed`, `stopped` | terminal | — |

- `lost` is a failure class, not a state: the unit is inactive and its run dir has no terminal event in `inv-N.stdout` and no `exit.json` (F-14, [ADR-0004](0004-agent-runs.md) §1). Liveness comes from systemd unit state plus `(pid, start time, boot_id)`; a query error keeps the run alive and raises an alert.
- **Interruptible kinds** (F-9, `work-type.v1` `x-faro-interruptible`): plan, execute, review, checks stop at once. On deliver, integrate, deploy and verify a cancel (Ф4: hold) is stored as `tasks.pending_intent` and applied at the stage boundary. A cancel after `landed` ends `cancelled` with the landed SHAs in the outcome.
- A worker result for a run that is not active, or for an older attempt, is `event.rejected(stale_run)`: this fences faro's acceptance of results.

### 6. Running agent CLIs (details: ADR-0004)
- The unit runs `faro worker exec <run dir>`, which owns the CLI process. stdout and stderr go byte for byte to the run dir, so a faro restart never kills an agent (F-14). The CLI runs with the **account home** (`CLAUDE_CONFIG_DIR`, `CODEX_HOME`), never a per-run home.
- Structured output: claude `--json-schema` with `--output-format stream-json`, if the first Ф3 spike's fixtures pass. Otherwise `--output-format json` per invocation, with raw stdout still captured. codex `--output-schema <file>`. agy native `--json-schema` if its fixtures pass, else file mode (`$FARO_OUT/result.json`). The worker validates the result, gives one repair turn by resume, then `failed(invalid_output)` (FR-29).
- Classification reads only the typed fields of the terminal event; an unknown shape is `protocol_error` (FR-30). Watchdogs: `stall_s` without an event, `exit_grace_s` after the terminal event, and a wall budget over `running` time (FR-37, FR-38).

**Retry ladder** (the only retry policy):

| `failure_class` | Ф3 action | from Ф4 |
|---|---|---|
| `limit` | `retry_backoff` timer until the terminal event's reset time, same candidate | `account_block` cooldown on (account, pool); next eligible candidate |
| `auth` | `failure` gate (a human logs in again) | `account_block` auth_failed until the credential hash changes; next candidate |
| `transient` | same candidate after 60 s, then 300 s; then `failure` gate | same |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | agent stage: resume the session up to 2 times, then a fresh session briefed from the last typed result (Ф4: checkpoint); faro stage: a new attempt; then `failure` gate | same |
| `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation` | `failure` gate | same |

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

`GET /v1/routing` (`api-read.v1#/$defs/routing_status`, full example in `contracts/next/examples/api.routing-status.ac5.json`):
```json
{"schema": "faro.api.v1.routing_status", "accounts": [{"id": "claude-max", "cli": "claude", "active_runs": 1, "max_concurrent": 3,
  "pools": [
    {"pool_id": "claude-max:weekly-all", "window": "weekly", "applies_to": null, "applies_to_models": ["claude-opus-5-5", "claude-fable-5-2"],
     "reserve_pct": 10, "remaining_pct": 41.0, "resets_at": "2026-11-30T00:00:00Z", "age_s": 120, "fresh": true, "below_reserve": false, "spent": []},
    {"pool_id": "claude-max:weekly-fable", "window": "weekly", "applies_to": {"families": ["claude-fable"], "models": []},
     "applies_to_models": ["claude-fable-5-2"], "reserve_pct": 10, "remaining_pct": 4.0, "resets_at": "2026-11-30T00:00:00Z",
     "age_s": 120, "fresh": true, "below_reserve": true, "spent": []}],
  "models": [{"model": "claude-opus-5-5", "eligible": true, "reasons": []},
             {"model": "claude-fable-5-2", "eligible": false,
              "reasons": [{"reason": "below_reserve", "pool_id": "claude-max:weekly-fable", "until": "2026-11-30T00:00:00Z"}]}]}]}
```
(The session pool row and a few fields are omitted here.) The agy case is the same mechanism: pools `agy-main:pro` (`gemini-pro`) and `agy-main:other` (`gemini-flash`), in `contracts/next/examples/routing.agy-pro-vs-other.json`.

### 8. Roles and profiles
A role is the agent-skills manifest `roles/<id>/role.yaml` read at the pinned commit. faro needs a permission ceiling, a default model and compatible work types; until `role.yaml` has them they come from `[roles.<id>]` (`role-bridge.v1`); a role without an entry cannot be used. Effective permission = stage permission ∩ role ceiling (FR-20). Prompt order is fixed: stage preamble from the contract, role instructions, stage instructions, task brief and `AC-n` list, typed stage inputs. Its sha256 and the agent-skills commit are reported in `stage_run.started` (FR-21).

### 9. hostres dependency (hostres.v1; F-2, F-23, decision 7)
faro is a `work`/`prod` client of hostres (contract `hostres.v1`, client side exactly as hostres `client-integration.md` §1). There is no off mode: config without an endpoint fails load.

| aspect | faro behaviour |
|---|---|
| session | one per faro: tenant `faro`, holder `faro`, `bind_peer=false`, `ttl_s=300`; `session_id` and secret in a 0600 file (`hostres.session_file`); heartbeat every ttl/3. After a restart or self-deploy faro first heartbeats with the stored pair: same session, same leases, units untouched. On `session_ended` it opens a new session; old leases end on their own |
| acquire | in `Worker.Prepare`, per stage run with a resource profile: `request_id` = start_job command id, `class` work (Ф4 deploy: prod; never interactive), `cpu_tokens`/`mem_mib`/`gpu` from the profile or step, `profile_key = faro:<repo\|none>:<stage>[:<step>]`, `max_hold_s` from the wall budget, `wait_timeout_s = null`. `lease_id` (UUID) is known from the enqueue reply; lease `seq` is the fencing token |
| wait | the run stays `starting`; `/v1/queue` shows `hostres_queued` with hostres's typed wait status passed through (unknown reason → `unknown`) |
| hold | `StartTransientUnit` with `Slice=<grant.slice>` and the grant env; the slice is opaque, never parsed |
| release | when the unit ends: outcome `success` or `failure` from the result, `abandoned` on stop; the receipt is the run's `lease_receipt` |
| lost | `session_ended` or a lease tombstone while running → `stop_requested(lease_lost)` → ladder (resume) |
| down | unreachable (3 failed connects in 5 s; `503 daemon_recovering` is not down) → new runs wait `hostres_unavailable`, running units continue, heartbeats retry, the same session resumes; alert after `alert_after_s` |
| version | a major faro does not pin → `/health` red, no new leases |
| alerts | faro subscribes to hostres `/v1/events` from Ф3 and records `warning`/`alert` events as `alert.raised(hostres_event)`; it reads `/v1/metrics` and `/v1/health` for its own `/health` and HQ |

hostres queue order inside a class is FIFO by lease seq. Interactive borrowing and GPU yield are deferred in hostres v1, so faro has no yield path: no yield event, stop cause, preemptible step or GPU bound. faro's own leases are agent slots, the repo lease (fencing token = seq of the admitting event) and account concurrency, all in faro's DB.

### 10. Pause, drain, hold
| control | phase | scope | effect | stored as |
|---|---|---|---|---|
| `pause` | Ф3 global; Ф4 repo, work type | switch | no task is claimed; running ones continue; intake still records | switch row: actor, reason, `expires_at` |
| `agent_slots` | Ф3 | global | capacity override | switch row |
| `drain` | Ф4 | global | no new stage run is admitted; status lists active runs | switch row |
| `hold` | Ф4 | one task | interruptible run → `stopping(hold)` with checkpoint; non-interruptible → pending intent; `release` resumes | task state + events |
| hostres `pause(classes)` | — | host | no grants for those classes; shown next to faro's pause in HQ | hostres |

### 11. Self-deploy (Ф4)
faro is a `dev.repo` target. Its deploy stage asks the daemon: set `drain`, wait for zero active runs (Q6), online backup, install `faro-<sha>`, swap the symlink, restart; the new binary runs goose migrations, then `/health`; revision = sha → `self_deploy.verified`. On failure the unit's `OnFailure` script swaps the symlink back, restores the backup if a migration ran, and writes only `rollback.json` (temp + rename). The restored binary records `self_deploy.rolled_back` from that marker on start (F-22). The hostres session survives the restart (§9).

### 12. Remote-worker seams (design only; Ф6)
Every stage run is a `job.v1` executed through `Worker`. A remote worker's `Prepare` takes its lease from its own host's hostres (slots mode on macOS), which is why acquisition is a worker concern (F-2). Transport is SSH with a pinned host key into `faro worker serve`; a bare mirror per repo; results fetched fast-forward only, keyed by stage-run id. First scope: command stages only. A worker that misses its heartbeat makes its run `failed(lost)` (FR-89).

### 13. Stack
Go (static, `CGO_ENABLED=0`); SQLite WAL via `modernc.org/sqlite`; sqlc; goose (migrations split by phase, a backup before each; widening a CHECK uses the SQLite table-rebuild procedure); Go types generated from JSON Schema plus runtime validation ([ADR-0003](0003-contracts-and-codegen.md)); golangci-lint with `exhaustive`, `depguard`, `forbidigo`, `funlen`; `go-arch-lint`; go-systemd D-Bus; `log/slog`; `testing/synctest` with an injected clock.

### 14. Observability (decision 5)
Built on the event log and read queries; no metrics stack.

| signal | recorded as | read through |
|---|---|---|
| structured logs | `log/slog` JSON on stderr → journald: `ts`, `level`, `msg` (a fixed code, never parsed), and the ids that apply: `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id` | `journalctl -u faro`; retention is journald's, the DB is the durable record |
| per-task stage timeline | `task.state_changed`, `stage_run.*`, `gate.*` events | `GET /v1/tasks/{id}` `timeline` (FR-71) |
| run time vs wait time per reason | `running_s` per run (FR-38); `wait_s_by_reason` in `task.claimed`/`stage_run.admitted`, attributed by `Schedule` to the primary wait reason, plus `unattributed_wait_s` after a faro restart; hostres queue time from the lease receipt | timeline, insight `time` |
| tokens and cost | `invocations` rows (per CLI process) summed per stage run, stage and task; `partial` when there was no terminal event | stage run, task `totals`, insight `cost` |
| quota per pool over time | `quota_readings` (Ф4) | `/v1/routing`, insight `quota_by_pool` |
| hostres usage per lease | release receipt (waited, held, cpu, memory peak) on the stage run; hostres `/v1/metrics` for aggregates | stage run, `/v1/health` |
| `/health` | DB, engine lag, outbox backlog, overdue timers, hostres reachability, contract and session, runner versions, disk, last GC and backup, open alerts | `GET /v1/health` (FR-80) |
| alerts | `alert.raised`/`alert.cleared` with a typed kind; delivered by `send_notification` | Discord, `/v1/health` |

Retention: events, stage runs, invocations and run manifests forever (backed up); raw CLI logs ≥ 30 days (`cli_log_retention_days`); worktrees and run dirs by `gc` settings; journald by host policy.

## Alternatives
- Refactor v1 in Python; TypeScript; Rust: rejected in step 01 (static binary, exhaustiveness, agent iteration cost).
- Postgres, Temporal/Restate/DBOS: a second writer or a replay model the steps cannot satisfy.
- Lease acquisition as outbox commands in core (step 01): a hostres wait can last hours and breaks per-host hostres in Ф6 (F-2).
- Pid-bound hostres session: every faro restart would drop its leases (hostres H-7).
- Lookup tables for high-churn enums (F-32 item 3): rejected for CHECKs on the column, as the brief requires; a phase migration rebuilds the table, which takes seconds at faro's size.
- Prometheus/Grafana: more to run than read queries over data we already store.
- Weighted-random routing (v1): not reproducible.

## Consequences
- Every decision is a pure function of typed inputs, and the same inputs give byte-equal outputs, so table tests and replay work.
- Ф3 compiles only its own vocabulary; each phase adds values through `contracts/next/vocabulary.json` and one migration.
- An account slot is held while hostres queues a run; at about 30 tasks a day this is acceptable (F-2).
- faro cannot run work without hostres; that is the point.
- A CLI format change breaks one adapter and its fixtures, never core.
