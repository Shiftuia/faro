# ADR-0001: faro architecture

- Status: proposed (step 01)
- Date: 2026-11-26
- Inputs: plan of record (`shuffler-v2-plan.md`, decision log accepted), research notes of 2026-11-26, v1 at `0efaa33` as reference
- Requirements: [PROJECT_SPEC](../PROJECT_SPEC.md). Task store and lifecycle: [ADR-0002](0002-task-store.md). Work types: [work-types.md](../work-types.md)

## Context
v1 (25k lines) makes decisions from prose (~40 regexes), keeps facts in several stores (catch-all `state` KV, two wait tables, flock JSON), and has a 38-module import cycle. Its admission does not own the heaviest repo's CPU. Dima's decisions (plan decision log): go straight to v2 in Go, own task store, `hostres` as a separate mandatory service, GPU exclusive, no preempt, v1 untouched, multi-CLI/multi-subscription routing kept but simplified, roles first-class. This ADR fixes the component structure and the runtime contracts that step 02 encodes as JSON Schema and DDL.

## Decision

### 1. Components and allowed dependencies
One Go module, one binary `faro` (subcommands: `serve`, `task`, `worker`, `checks`, `admin`). Ports and adapters; the core is pure.

| package | owns | may import (besides stdlib) |
|---|---|---|
| `contract` | Go types generated from `contracts/*.json` | nothing |
| `core/task`, `core/graph`, `core/queue`, `core/route` | task and stage-run transitions, stage-graph evaluation, queue policy, candidate choice | `contract`, lower `core/*` |
| `engine` | the single write loop: load aggregate → core → persist | `core/*`, `store`, `contract`, `clock` |
| `store` | DDL, sqlc queries, outbox, owner table of facts | `contract`, `core/*` (types only) |
| `dispatch` | executes outbox commands through adapters, reports result events | `contract`, `store` (outbox API), adapters below |
| `tracker` | intake validation, task/dep/comment queries, CLI verbs | `contract`, `engine` (submit), `store` (read) |
| `api` | HTTP `/v1`, SSE, intake endpoints | `contract`, `engine`, `store` (read), `tracker` |
| `runner` | claude/codex/agy adapters, CLI stream → typed `RunEvent` | `contract`, `clock`, `sysexec` |
| `routing` | accounts, pools, usage-snapshot fetch | `contract`, `clock` |
| `roles` | role manifests, prompt assembly, per-CLI run dir | `contract` |
| `workspace` | worktrees, dirs, guards, checkpoints | `contract`, `gitx`, `clock` |
| `verify` | repo-contract steps, JUnit parsing | `contract`, `gitx`, `sysexec` |
| `integrate` | merge, push, deploy, revision proof | `contract`, `gitx`, `sysexec` |
| `leases` | hostres client | `contract`, `clock` |
| `worker` | runs one `job.v1` (local now, remote later) | `runner`, `verify`, `integrate`, `workspace`, `leases`, `roles`, `contract` |
| `notify` | event subscribers: Discord, alerts | `contract`, `store` (read) |
| `gitx`, `sysexec`, `clock` | git, subprocess and time primitives, each call with a timeout | stdlib only |
| `cmd/faro` | wiring | everything |

Rules: nothing imports `cmd/faro`; adapters never import `core`, `engine` or each other (only `worker` composes them); only `engine` writes through `store`. `go-arch-lint` enforces the table; `depguard` + `forbidigo` forbid `os`, `os/exec`, `net`, `io/fs`, `database/*`, `time.Now` and `regexp` in `core/*` (NFR-1, NFR-6).

### 2. Pure core
```go
// package core/task
func Apply(s State, e contract.Event) (State, []contract.Command, error)
// package core/queue
func Schedule(snap Snapshot) (cmds []contract.Command, waits map[TaskID][]contract.WaitReason)
```
- `State` is one task aggregate: task row, pinned work-type declaration, stage runs, open gates, per-repo integration records, parent states.
- Time enters only as `e.TS` (stamped by `engine` from the injected clock). Deadlines are `due_at` rows; a scanner emits `timer.fired` events.
- `Apply` returns an error for an event that is invalid in the current state; the engine records it as `event.rejected` and changes nothing (fail closed).
- `Snapshot` holds live inputs: task states, slot and repo-lease holders, routing eligibility, hostres status, switches. Wait reasons are computed from it at read time and never stored as text.
- Tests are tables: (state, event) → (state, commands); queue invariants are property tests (FR-23, FR-27).

### 3. Single writer and transactional outbox
- SQLite in WAL mode. The `serve` process takes an exclusive lock file at start; a second writer fails (NFR-9). CLI and HQ write only through the API.
- `engine` owns the only write connection and handles inputs one at a time (API submissions, adapter results, timer fires). Each input is one `BEGIN IMMEDIATE` transaction: load aggregate → `Apply` → write state rows → append event(s) → insert commands into `outbox` → `COMMIT`.
- `dispatch` reads `outbox` rows in `pending`, executes each with idempotency key = command id, and submits the result event with `causation_id` = command id. A duplicate result (same `causation_id` and kind) is ignored.
- After a crash, `pending` and `dispatched` commands are dispatched again. Adapters are idempotent by command id: unit names contain the stage-run id, hostres `acquire` carries a client request id, `git push` compares remote SHA first (NFR-11).

### 4. Event envelope (`event.v1`)
| field | type | rule |
|---|---|---|
| `id` | ULID | unique; global order within the log |
| `ts` | RFC 3339 UTC | from the injected clock |
| `kind` | enum, dot-named (`task.claimed`, `stage_run.succeeded`, `gate.opened`, …) | unknown kind is rejected |
| `task_id`, `stage_run_id` | ids, nullable | |
| `actor` | `{kind: dima\|randy\|agent\|system\|external, id}` | required |
| `causation_id` | id of the command or event that caused it | required except for human/external inputs |
| `correlation_id` | task id or intake request id | |
| `idempotency_key` | string, nullable | unique per `(actor, key)` |
| `payload` | object validated by the schema for `kind` | |
| `schema` | `faro.event.v1` | |

Events are append-only. HQ, notify and reports read only events and the read API (FR-70, FR-74).

### 5. Stage runs
A stage run is one attempt of one stage. Its result is stored once and never replayed; a retry is a new stage run (`attempt` + 1).

| state | meaning | exits (trigger → next state) |
|---|---|---|
| `waiting` | created; needs slot, account, repo lease, hostres lease | all granted → `starting`; task held or cancelled → `stopped` |
| `starting` | spawn command in the outbox (unit `faro-<stage_run>`) | `runner.started` (pid, start time, unit) → `running`; spawn error → `failed(spawn_error)`; hold or cancel → `stopped` |
| `running` | process alive, events streaming | valid terminal result → `succeeded`; classified terminal failure → `failed(class)`; hold, cancel, yield, stall, budget or lease loss → `stopping`; unit gone without terminal event, or worker heartbeat missed → `lost` |
| `stopping` | SIGTERM sent, checkpoint being taken | exit within grace, or SIGKILL after grace → `stopped` (hold, cancel, yield) or `failed` (stall, budget, lease loss) |
| `succeeded` | typed result stored | terminal |
| `failed` | no valid result; `failure_class` set | terminal |
| `stopped` | ended on purpose; `stop_reason` set | terminal |
| `lost` | process vanished without terminal event | terminal |

`succeeded` means a valid typed result, including results such as red checks or a `fix` verdict; the stage graph routes on that result. `failed` routes through the retry ladder (§6). Liveness is unit state from systemd plus pidfd or `(pid, start time, boot_id)`; a query error keeps the run alive and raises an alert, it never prunes it.

### 6. Running agent CLIs
- **Launch.** The prompt goes on stdin. The process runs in a transient systemd unit inside the stage run's hostres lease slice, with a faro-owned `TMPDIR` under the run dir. Exact flags per CLI version live in the adapter and its fixtures: claude `-p --output-format stream-json --json-schema …`, codex `exec --json --output-schema …`.
- **Structured output.** Mode `native` uses claude `structured_output` or codex's schema-checked final message. Mode `file` is for CLIs without a schema flag (agy): the agent writes `$FARO_OUT/result.json`. faro validates the result against the stage contract either way. If it is invalid, faro resumes the session once with the validator's typed errors, then records `failed(invalid_output)` (FR-29).
- **Terminal-event classification.** The adapter decodes only the CLI's terminal event (claude `result`, codex `turn.completed`/`turn.failed`, agy `result`) into typed fields: success flag, error type or code, reset time, usage, cost, session id. It maps them through a table to a `failure_class`. Prose fields (`result` text, messages) and stderr are evidence only. A missing terminal event, or a shape the decoder does not know, is `protocol_error` (FR-30). Each CLI version in use has a recorded fixture; an untested version is allowed but flagged on the run and in `/health`.
- **Watchdogs.** No event for `stall_s` → `stopping(stall)`. A process still alive `exit_grace_s` after its terminal event is killed. The wall budget counts only `running` time (FR-37, FR-38).
- **Retry ladder** (one table, the only retry policy):

| `failure_class` | source | action |
|---|---|---|
| `limit` | terminal event rate-limit fields | cooldown `(account, pool)` until provider reset; next attempt on the next eligible candidate, briefed from the checkpoint |
| `auth` | terminal event auth error | account `auth_failed` until its credential content hash changes; next candidate |
| `transient` | terminal event transient/overload code | same candidate after 1 min, then 5 min; then gate |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | faro | resume the session (up to 2 attempts); then gate |
| `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation` | faro | gate (options typed per kind, ADR-0002 §4) |

The same `(stage, failure_class, signature)` twice in a row opens a gate at once. The signature hashes the typed details, such as failing test ids or the error code (FR-39).

### 7. Routing
- **Entities.** An *account* has a CLI, a credential home, pool ids, `max_concurrent` and an on/off switch. A *pool* is a quota window set from the automation usage API, matched by stable **pool id**, never by label, with per-window reserves (`session_min_pct`, `weekly_min_pct`). A *candidate* is `(cli, model, effort)`.
- **Table.** `(work_type × stage × tier) → ordered candidates`, written in config with `*` wildcards. The most specific row wins (exact > type wildcard > stage wildcard). Two rows of equal specificity, or an unknown model, fail config load.
- **Eligibility** (pure, `core/route`). An account is eligible when it is enabled, not in cooldown, not `auth_failed`, below `max_concurrent`, and each of its pools has a snapshot no older than `max_age` by `collected_at` with remaining ≥ reserve. Unknown quota means ineligible (fail closed).
- **Choice.** Take the first candidate in order that has an eligible account. Within a candidate, accounts are ordered by policy (open question Q2). If none is eligible, the stage run waits with one typed reason per candidate. No weighted random, stealth or free lanes.
- **Pins and persistence.** A task pin (`cli`, `model`, `effort`) is never overridden (FR-35). The resolved `(cli, model, effort, account)` is stored on the stage run and reused by its resumes (FR-34). An HQ stage switch is a config overlay through the switches API, with actor and reason.

### 8. Roles and profiles
- A role is the agent-skills manifest `roles/<id>/role.yaml` v1 (id, version, status, instructions, skills), read at the pinned agent-skills commit. faro needs three more per-role facts: permission ceiling, default model, compatible work types. Until `role.yaml` carries them, they come from faro config `[roles.<id>]`. A role with no entry there cannot be used (fail closed).
- Composition with a work type. The work type owns the stage graph, the stage permissions, the output contract and a default role per agent stage. A task may set `role` for its `execute` stage when the role lists that work type. `plan` and `review` use the work type's role unless the declaration allows an override. Effective permission = stage permission ∩ role ceiling, so a role never widens access (FR-20).
- The role's default model is a soft pin: its `(cli, model)` is tried first if eligible, then the routing table. A task pin overrides it.
- Prompt order is fixed, and its sha256 and the agent-skills commit are stored on the stage run: (1) faro stage preamble generated from the contract, output mode and permissions; (2) role instructions materialised as the CLI's instruction file, with skills in the CLI's skill dir (`.claude/skills`, `.codex/skills`, `.agents/skills`); (3) work-type stage instructions; (4) task brief and `AC-n` list; (5) typed stage inputs (plan, review findings, red digest, conflict info). The repo's own `AGENTS.md` is read by the CLI from the workspace.

### 9. hostres dependency
- hostres is a separate repo and service (contract `hostres-v1`, version pinned). faro is one of its three equal clients. There is no "off" mode: config without a hostres endpoint fails load.
- Each stage run that uses host resources requests a lease from its resource profile ([work-types.md](../work-types.md) §1.4): class, cpu, mem, gpu, preemptible, ttl, wait timeout. faro starts the unit with `Slice=` set to the lease slice (D-Bus, go-systemd) and heartbeats every ttl/3. Repo scripts that create their own scopes must use `$HOSTRES_SLICE`.
- faro's own leases are agent slots (global, per repo), the repo integration lease (with fencing token) and account concurrency. They live in faro's DB, not in hostres.

| hostres condition | faro behaviour |
|---|---|
| unreachable at acquire | the stage run stays `waiting` (`hostres_unavailable`); retry with backoff; alert after `hostres_alert_s` |
| unreachable while a run holds a lease | the run continues; heartbeats retry; on recovery faro re-claims with lease id and secret |
| lease reported `expired` or `zombie` | `stopping(lease_lost)` → retry ladder |
| `yield_requested` (preemptible GPU step) | stop at the safe point → `stopped(yield)` → new attempt keeps the original `enqueued_at` (FR-47) |
| contract version mismatch | `/health` red; no new leases |

No preempt: priority class, hostres borrowing and hold replace it (decision log 5).

### 10. Pause, drain, hold
| control | scope | effect | stored as |
|---|---|---|---|
| `pause` | global, repo or work type | no task leaves `queued`; running tasks continue; intake still records tasks | switch row: actor, reason, `expires_at` |
| `drain` | global | no new stage run starts, even in running tasks; status lists active runs until zero | switch row |
| `hold` | one task | current run → `stopping(hold)` with checkpoint; task `held`; `release` → `queued`, next attempt resumes the session | task state + events |
| hostres `pause(classes)` | host | no new grants for those classes; shown next to faro's pause in HQ | hostres |

### 11. Self-deploy
faro is a `dev.repo` target from Ф4. Its deploy stage emits `self_deploy.requested(sha)`, and the daemon runs the procedure itself:
1. set `drain`; wait until no other stage run is active (open question Q6);
2. online DB backup; install `faro-<sha>` next to the running binary;
3. swap the symlink; restart the unit; the new binary runs goose migrations, then `/health`;
4. `/health` revision = sha → `self_deploy.verified`, clear `drain`;
5. failure → the unit's `OnFailure` script swaps the symlink back and restores the backup if a migration ran; event `self_deploy.rolled_back`.

### 12. Remote-worker seams (design only; build in Ф6)
- Every stage run is a `job.v1` (stage-run id, fencing token, base refs, command or agent spec, env, lease request, timeouts), executed through `Worker`: `Prepare`, `Run` (streams `RunEvent`), `Attach`, `Stop`, `Collect`, `GC(keep)`. The local worker implements it in-process from Ф3 (FR-87).
- Remote transport: the host starts everything over SSH with a pinned host key, into a forced command `faro worker serve`. The worker holds no credential for the host and none for GitHub.
- Git: a bare mirror per repo on the worker. The host pushes `refs/faro/base/<task>`; the worker builds the worktree from that SHA only. The host fetches results fast-forward only, keyed by stage-run id, so a fenced run's commits are never fetched.
- Each worker runs its own hostres (slots mode on macOS). Placement is faro's decision.
- Scope at first (Dima's review of the remote-worker note): command stages only (`checks` card steps). `integrate`, `deploy` and land evidence always run on the host. Remote agent stages need per-host CLI credentials (`claude setup-token`) and are a later decision.
- A missed heartbeat TTL makes the run `lost` (FR-89); `GC` on reconnect removes units and worktrees the host does not list.

### 13. Stack
Go (static binary, `CGO_ENABLED=0`); SQLite WAL through `modernc.org/sqlite`; sqlc; goose (forward-only migrations, backup before each); Go types generated from JSON Schema (generator chosen in step 02) plus runtime validation with a JSON Schema validator; HQ TypeScript types generated from the same schemas; golangci-lint with `exhaustive`, `depguard`, `forbidigo`, `funlen`; `go-arch-lint`; go-systemd D-Bus for transient units; `testing/synctest` and an injected clock.

## Alternatives
- Refactor v1 in Python: kept only as the plan's fallback; no static binary for workers, weaker exhaustiveness.
- TypeScript: best unions, but a runtime to ship to workers.
- Rust: strongest types, highest agent iteration cost; nothing here needs its speed.
- Postgres: only pays with two or more writers; the single writer is a decision.
- Temporal, Restate, Inngest, Windmill, Hatchet: an extra server, a licence problem or a replay model for steps that cannot be replayed.
- DBOS, go-workflows: in-process, but replay semantics and a schema we do not own.
- Fork Fabro, Symphony or another orchestrator: none covers subscriptions through official CLIs, host resources, merge queue and deploy (plan §4).
- `mattn/go-sqlite3`: needs cgo and breaks the static build.
- gorm or ent: hide the SQL that sqlc keeps explicit.
- An event-sourced core with no state tables: replay cost and complexity; state rows plus an append-only event log are enough.
- Weighted-random routing (v1): not reproducible; an ordered list is explainable.

## Consequences
- Every decision is a pure function of typed inputs, so it can be tested from tables and replayed from fixtures.
- New states or kinds fail lint until every switch handles them. Adding a work type built from existing stage kinds needs no code.
- One write loop caps throughput at what one SQLite writer sustains. That is far above about 30 tasks/day; Postgres only if a second writer appears.
- faro cannot run work without hostres. That is accepted: unaccounted host load is the failure being fixed.
- `role.yaml` needs three more fields in agent-skills; faro config bridges until then.
- CLI flag or format changes break only one adapter and its fixtures, never core.
