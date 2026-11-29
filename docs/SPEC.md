# Faro specification

Authoritative functional and non-functional requirements for **Ф3** (walking skeleton). Numbers (`FR-*`, `NFR-*`, acceptance case IDs) are stable; removed or later-phase requirements stay indexed in §8 without promoting later-phase designs into Ф3 contracts or DDL (NFR-23). `owner: hostres` lines are delivered by the `hostres` repo and consumed through vendored `hostres.v1` (pin `v0.6.0`, D-130).

---

## 1. Current scope, terms, and Ф3 exit criteria

### 1.1 Scope and exit gate
Faro is the deterministic executor for Dima's AI-agent work (v2 of `shuffler`, frozen). It owns its task store in SQLite, runs typed work items through declared stage graphs on subscription CLIs, and leases host resources from `hostres`.

- **Ф3 exit gate:** **10 real `research` tasks** executed end to end (execute → vault delivery to `second-brain`), visible in the **read-only HQ tasks panel** (built in the HQ repo after step 12), after the integrated kill-matrix rerun (step 14) passes every release-gate and recovery scenario.
- **Per-capability hostres gates and step split (`P-1` / `V-15`, `P-2` / `V-16`):** hostres Ф2 steps gate Faro per capability so Faro never builds against an unverified broker contract: **H1** (Go module, `contractv1` codegen) gates step 1; **H3** (slots API, lookup by request, Go client) gates step 7; **H4** (cgroup confirm, `hostres exec`) gates step 8; **H5** (CLI, `realproc`, host install) gates steps 10 and 14 (the only real-host steps). Execution was split into separate `worker` (step 8), `claude-runner` (step 9, runner + capture), and `permissions-realproc` (step 10, permissions + all `realproc` checks, with role loading moved to step 5) so each step stays sized to one run and every scenario has one owner (`P-2` / `V-16`).
- **Non-goals:** multi-tenancy; cloud sandboxes; speculative merge pipelines; a workflow-engine UI or hand-moved board; free/OpenRouter models for real work; preempt and GPU yield; EASY backfill; weighted-random routing; a unified session format before the raw corpus exists; designing a phase's schemas before it starts.

### 1.2 Core terms
- **Task:** a durable work item in Faro's own SQLite store (`tasks`), created from `task-spec.v1`. States: `queued`, `running`, `blocked`, `done`, `cancelled`.
- **Work type:** a JSON declaration (`config/work-types/*.json`, schema `work-type.v1`) defining stages, edges, workspaces, permissions, resource profiles, intake rules, and aliases. Ф3 ships one work type: `research`.
- **Role:** an agent-skills manifest (`roles/<id>/role.yaml` at the commit recorded in `config.applied`) plus `[roles.<id>]` config bridge supplying permission ceiling, default model, and compatible work types.
- **Stage run:** one execution attempt of one stage (`stage_runs`). States: `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed`, `stopped`. Task state and stage-run state are separate; waits are typed reasons computed live, never states.
- **Invocation:** one CLI process run inside a stage run (`invocations`), the sole record of token usage and exact cost.
- **Lease:** a whole-need `hostres` resource lease acquired per stage run.
- **Event:** an append-only `event.v1` record, strictly partitioned into **input** (14 kinds) and **derived** (5 kinds) events.
- **Gate:** a typed human-in-the-loop stop (`gates`, schema `gate.v1`: `decision` or `failure`), never inferred from prose.

---

## 2. Intake, API identity, task state, and gates

Faro owns its task store; Hermes Kanban stays a read-only archive, and prose, status text, and cost figures never drive decisions (origin: ADR-0002 §§1–4, v1 findings map).

### 2.1 Intake and write-API identity
- **FR-1** [Ф3] `faro task create` accepts a `task-spec.v1` JSON; a spec that fails schema validation or the declaration's intake rules is rejected with typed errors (`422`), storing nothing and consuming no idempotency key.
- **FR-2** [Ф3] HTTP intake `POST /v1/tasks` runs the same validation as the CLI; the CLI writes only through this HTTP API on the Unix socket.
- **FR-3** [Ф3] All four write endpoints (`POST /v1/tasks`, `POST /v1/tasks/{id}/cancel`, `POST /v1/gates/{id}/answer`, `POST /v1/switches`) validate syntax/schema first (`422`, consumes no key) and then execute the **same** `EventByIdempotencyKey(actor_kind, actor_id, idempotency_key)` lookup inside `BEGIN IMMEDIATE` **before** applying current admission rules (`reject_if_paused`) or choosing a replay response (D-121):
  - **Cross-endpoint key reuse** (`existing.kind != endpoint_kind`, e.g., `switch.set` K then `task.submitted` K) returns `409 idempotency_conflict`.
  - **Intake (`task.submitted`) replay:** compares `submit_sha256`; same hash returns the existing task (`200`, unaffected by a later pause), different hash returns `409 idempotency_conflict` storing nothing. Pre-persist fresh intake rejections (intake rules, `reject_if_paused`) store nothing and consume no key.
  - **Non-intake write replay (`cancel`, `gate answer`, `switch set`):** compares canonical caller-supplied request identity `(kind, target_id, caller_fields)` ignoring server-generated fields (`switch_id`). Mismatch returns `409 idempotency_conflict`; matched accepted returns `200 accepted {replayed: true}`; matched domain-rejected (`event.rejected`, committed atomically with the input keeping its key) replays the mapped HTTP error (`unknown_entity` → `404 unknown_task` on cancel or `404 not_found` on gate answer; `invalid_transition` → `409`; `not_allowed_actor` → `403`; `gate_closed` → `409`; `unknown_option` → `422`; `schema_invalid` → `422`; `paused` → `409`; never `200`, D-119, D-121).

### 2.2 Task lifecycle
A `running` task always has a current stage run (`waiting`, `starting`, `running`, or `stopping`), retries included. There is no `triage` and no auto-reclaim.

| From | Input | Guard | To | Derived / commands |
|---|---|---|---|---|
| — | `task.submitted` | spec & intake rules valid | `queued` | `enqueue_seq` = input seq |
| `queued` | `task.claimed` | not paused, agent slot free | `running` | `stage_run.created` at `current_stage` |
| `queued` | `task.cancelled` | — | `cancelled` | — |
| `running` | `stage_run.ended` (any state) | **recorded cancel** (`stop_cause = cancel` or `pending_intent = cancel`) | `cancelled` | run's actual state and result/failure stored first; **no** successor, retry, or gate (checked before all rows below; V-11, D-073) |
| `running` | `stage_run.ended(succeeded)` | edge → stage / end / gate | `running` / `done` / `blocked` | `stage_run.created` / outcome / `gate.opened` |
| `running` | `stage_run.ended(failed)` | ladder retries / exhausted or breaker | `running` / `blocked` | `stage_run.created` (attempt + 1, `retry_after` if waiting) in same tx / `gate.opened(failure)` |
| `running` | `task.cancelled` | run `waiting` (any kind) | `cancelled` | run → `stopped(cancel)` in same tx; no command (G-5) |
| `running` | `task.cancelled` | run `starting`, or `running`/`stopping` and interruptible | `running` | run → `stopping(cancel)` + `stop_job`; on `ended` → `cancelled` |
| `running` | `task.cancelled` | run `running`/`stopping` and non-interruptible (`deliver`) | `running` | `pending_intent = cancel`; applied when run ends |
| `blocked` | `gate.answered` | option effect `resume` / `cancel` | `queued` / `cancelled` | `gate.closed(resolved)`; resume targets opening stage |
| `blocked` | `task.cancelled` | — | `cancelled` | `gate.closed(cancelled)` |
| `done`, `cancelled` | anything | — | unchanged | `event.rejected(invalid_transition)` |

### 2.3 Human in the loop (gates and notifications)
- **FR-66** [Ф3] A gate (`decision` or `failure`) has kind, question (1–4,000 runes), options (IDs 1–64 runes, labels 1–200 runes), default option, allowed actors (`dima`, `randy`), context, and optional deadline. It opens only from a typed input; at most one open gate exists per task. Option semantics come solely from `gate.v1` `x-faro-gate-kinds` (generated into Go). Only a stopping (`cancel`) default requiring no human-supplied fields applies automatically at a deadline (by actor `system`); under the shipped `agent_default: true` policy, a `decision` gate may set `default_option = "cancel"` outside the agent's options only when the work type enables `decision_auto_default: true` (shipped `research` sets `decision_auto_default: false`, D-109).
- **FR-68** [Ф3] Notifications go out for gates, alerts, imported hostres warnings, and switch expiry as `send_notification` commands built by pure `notify.For`; each delivery attempt's result is an input event (`command.finished`). Gate answers arrive via CLI and Discord (HTTP `POST /v1/gates/{id}/answer`).

---

## 3. Work declarations, roles, permissions, and `research`

- **FR-11** [Ф3] Work types are declarations validated against `work-type.v1` and loader rules (unreachable stages, unknown outcomes, missing edges, terminal outcome mismatch, duplicate aliases) at startup; any invalid declaration stops startup.
- **FR-12** [Ф3] A task pins its work type's name, version (`1..2^53-1`), and RFC 8785 canonical JSON SHA-256 at intake; later declaration changes do not affect it.
- **FR-13** [Ф3] A new work type built only from existing stage kinds requires a declaration file and no Go or intake-schema change.
- **FR-14** [Ф3] A new stage kind requires an adapter implementing `StageAdapter` inside `worker`; an unhandled kind fails the `exhaustive` lint.
- **FR-15** [Ф3] Work type `research` (intake aliases `research.repo` [1 repo], `research.multi` [≥ 2 repos], `research.web` [0 repos, implies `web`]) runs end to end: `execute` (`ro`, +`web`; `result.research.v1`: `done` → `deliver`, `blocked` → `decision` gate) → `deliver` (vault lane; `delivery.v1`: `delivered` → `done(delivered)`, `rejected` → `failure` gate).
- **FR-19** [Ф3] Role manifests (`roles/<id>/role.yaml` at `config.applied`'s commit plus `[roles.<id>]` config bridge) are validated at load; a task naming an unknown or incompatible role is rejected at intake.
- **FR-20** [Ф3] Effective permission of a stage is the intersection of the work-type stage permission (`ro`, `web`) and the role ceiling. No agent stage ever gets push, deploy, docker mutations, sudo, or writes to a live checkout.
- **FR-21** [Ф3] The worker assembles the agent prompt in fixed order (stage preamble from contract, role instructions, stage instructions, task brief and `AC-n` list, typed stage inputs); its SHA-256 and the `agent-skills` commit are stored on `stage_runs`.

### 3.1 Ф3 workspaces and resource profiles
- **Workspaces by repo count** (`0 / 1 / ≥2`): `dir` (empty dir) / `ro-main` (read-only worktree at pinned `origin/main`) / `ro-main-set` (one per repo); `worktree` is the vault lane's deliver checkout. Every workspace is `workspace_root/<32 hex>/`.
- **Resource profiles (D-117, `x-faro-resource-profiles`):** `execute` uses profile `agent` (`work`, 1 CPU token, **3,072 MiB** RAM, GPU `none`); vault `deliver` uses profile `light` (`work`, 1 CPU token, **512 MiB** RAM, GPU `none`). Every stage declares its whole need up front with `max_hold_s` = wall budget and `wait_timeout_s: null`.
- **Repo contract override (D-117):** `job.paths.temp_root` is always `config.server.temp_root`; the worker alone reads and validates `origin/main:faro-contract.toml` via `contract/decode` to apply any repo `temp_root` override (failing `protocol_error` if invalid).

---

## 4. Scheduling, capacity, route pins, and retry behavior

- **FR-22** [Ф3] Scheduling order is priority class (`p1`, `p2`, `p3`), then FIFO by `enqueue_seq`; aging raises a waiter one class per `aging_s`, never into `p1`. `queued` tasks and `waiting` agent runs compete in one order.
- **FR-23** [Ф3] No task claim or agent-stage admission ever causes active agent stage runs to exceed effective `agent_slots` (config `1..64`, runtime switch override `0..64`, `null` = config; verified by property test). Lowering the override below current active usage is accepted and blocks new claims and waiting-agent admissions (`agent_slots` wait) while active runs drain naturally (no preempt, D-006, D-117). At override `0`, non-agent stages (`deliver`) continue.
- **FR-25** [Ф3] At most one stage run per repo holds the repo lease (Ф3: vault `deliver` on `second-brain`); its fencing token is the writer `seq` of the admitting event (`stage_run.admitted`) from the envelope in the same transaction; a result for a non-holder or older attempt is rejected.
- **FR-26** [Ф3] Every queued task and active stage run exposes a typed wait-reason list (`paused`, `priority`, `agent_slots`, `account_busy`, `retry_backoff`, `repo_lease`, `hostres_unavailable`, `hostres_queued`) computed from one `store.ReadTx` snapshot by the same pure `core/queue.Evaluate` used for scheduling. Live `hostres_wait` detail is attached only when a queued broker sample's `(lease_id, history_gen)` matches the snapshot row (and `lease_gen` when non-null); otherwise `wait.hostres = null` (D-114, D-121). Startup fails closed naming conflicting tasks/runs if any non-terminal task's `role`/`repos[]` or any non-terminal route-pinned run's `account_id` is missing or `enabled: false` (alongside unchanged `config.v1` loader rules, D-123).
- **FR-27** [Ф3] Scheduling is deterministic: the same snapshot yields the same decisions; every derived ID uses the input's ID and one shared cursor across aggregates and `notify.For`, so replay is byte-identical.
- **FR-105** [Ф3] Deadlines live on their owners (`gates.deadline`, `switches.expires_at`, `stage_runs.retry_after`, `outbox.not_before`); no timer table exists. The writer drains due work to a fixed point, sampling `now` inside each decision's transaction (D-127), then wakes at the earliest deadline strictly after `now` (`NextDeadline(now)`); a missed wake-up only delays a level-triggered decision.
- **FR-31** [Ф3] Routing table `(work_type × stage × tier) → ordered candidates` resolves by most specific match; an ambiguous or unknown key fails config load. Ф3 runs one Claude account with no quota pools (D-046).
- **FR-34** [Ф3] Resolved `(cli, model, effort, account_id)` is stored on the stage run.
- **FR-39** [Ф3] Retries follow the retry ladder; the same `(stage, failure_class, signature)` twice in a row opens a `failure` gate at once, except `limit` and `auth`.
- **FR-106** [Ф3] A ladder retry creates the next stage run (attempt + 1) in the **same transaction** as the failure, with `retry_after` when it must wait; `/v1/queue` shows it (`retry_backoff`), and cancelling a waiting run of any kind ends it at once (`stopped(cancel)`, no command).

### 4.1 Retry ladder and route pinning
| `failure_class` | Ф3 action |
|---|---|
| `limit` | Same route (pinned), `retry_after` = terminal event's `resets_at`. Missing `resets_at` is stored as `protocol_error` and opens a `failure` gate immediately with no retry (D-099). |
| `auth` | `failure` gate immediately. |
| `transient` | Same route (pinned), `retry_after` = **60 s**, then **300 s**, then `failure` gate. |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | Resume session (`resumed_from` set, route pinned) up to 2 times, then 1 fresh session (not route-pinned) briefed from last typed result; for `deliver`, a new attempt (probe first); then `failure` gate. |
| `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` | `failure` gate immediately. |

Route identity (`cli`, `model`, `effort`, `account_id`) for a pinned retry (`limit`, `transient`, or `resumed_from`) is intended to match the immediately preceding attempt (contiguous `1..N` per stage): `limit`/`transient` backoff retries inspect `attempt - 1` only, while session resumes follow `resumed_from` (with `X-12` explicitly accepting the residual risk of a corrupt `resumed_from` pointer targeting an older attempt); fresh session-loss retries and runs after a gate resume are not route-pinned (D-102, D-110).

---

## 5. Hostres lease, cancellation, restart, and recovery guarantees

### 5.1 Broker requirements and Faro lease behavior
- **FR-40** [Ф3] Every stage run takes one whole-need `hostres` lease in `Worker.Prepare` and starts its unit via `hostres exec`. **Confirm is the entry fence:** the payload enters only while `hostres` confirms the lease `granted` inside the verified lease slice. If the lease is later lost, the slice enters `draining` and remains charged while Faro stops the unit to inactivity (preserving both FR-40 and FR-101 / hostres FR-17).
- **FR-41** [Ф3] While `hostres` is unreachable, no new run starts (`hostres_unavailable`), runs in `reconcileIntent` stay in their current state with `hostres_unavailable` wait (firing `hostres_unreachable` alert after a fixed time), running units continue, and the same session resumes afterwards.
- **FR-99** [Ф3] Submit intent is the hostres `request_id` (UUIDv7), persisted in SQLite (`stage_runs.hostres_session_id`, `hostres_request_id`) before the first send. One unbounded function (`reconcileIntent`) reconciles lost/ambiguous replies on live attempts, stop/cancel, and restart (resending `POST /v1/leases` in current `S` per hostres FR-10, or `GET /v1/sessions/{S}/lease?request_id=K` in ended `S` per hostres FR-27, with capped backoff and no `failed(unreconciled)` bound, D-123). Only a reply with the contract's status and a decoded body, in the current history, decides anything, and a rejected intent stays until its run has ended (D-131). A history rollback abandons every intent: it is never looked up or replayed again (`R-9`, D-132). Later dispatch attempts recover before relaunching (attach live unit, collect exited run, spawn only when confirmed unstarted); uncertain starts end in one execution or a `failure` gate.
- **FR-100** [Ф3] Cancelling a `starting` run ends its lease and emits `stopped(cancel)` even if no unit ever existed. No payload starts after cancel: `ClaimCommandAttempt` re-checks run state and stop absence atomically (V-10), a local per-run spawn mutex blocks in-process post-stop spawns, and the worker reconciles any timed-out `StartTransientUnit` systemd job and unit until inactive before emitting `stage_run.ended` (X-2, X-3, D-120). Prepared metadata (unit, run dir, temp dir, resolved lease) is recorded before the terminal event (G-1, V-3). On `stage_run.ended`, a recorded cancel wins at the task boundary while preserving any valid late result on the run (V-11, D-073).
- **FR-101** [Ф3] In `starting` or `running`, a stored lease view whose state is `unknown` or outside `{queued, granted}` with `end_reason != client_release` triggers `stopping(lease_lost)` + `stop_job` (D-103); no new attempt starts until the old unit is inactive. On normal completion, release runs after unit inactivity; on the cancellation race (`G-2g`), release may precede stopping a late unit, still requiring job reconciliation and unit inactivity before `stage_run.ended`.
- **FR-104** [Ф3] Outbound hostres requests validate strictly against vendored pinned schemas (`contracts/hostres/PIN.json`, `v0.6.0`, explicit `wait_timeout_s: null`); inbound hostres data is stored only as explicit projections mapping unknown enum values to `unknown`.
- **FR-107** [Ф3] A stage run's `stage_run.ended` closes every open outbox command of that run in the same transaction (`CloseRunCommands`, G-1).
- **FR-108** [Ф3] Within one hostres history, Faro retains each session reference (`sessions_file` `{current, retiring[], history_gen}`) until `reconcileIntent` returns a terminal state or confirmed `404` and while open in SQLite `OpenLeases` (`stage_run.ended` alone never retires a session; a `draining` view is watched to terminal); a history reset drops them all (`R-9`). Faro writes `lease.json` before unit start and never replays `request_id` in a newer session without confirmed `404`.
- **FR-109** [Ф3] `hostres exec` exit codes map as: `77` → `lease_lost`; `69` (broker unavailable) and `2` (bad argv/env) → `spawn_error` (never `lost`), releasing the lease `abandoned`.
- **FR-42** [Ф2, owner: hostres] Leases queue by class, then FIFO by lease seq; the broker owns wait-reason publication and attribution (hostres FR-35/36/39), and Faro attaches matching live wait detail (D-121).
- **FR-43** [Ф2, owner: hostres] CPU is shared by `cpu.weight` (idle CPU bursts).
- **FR-44** [Ф2, owner: hostres] GPU is an exclusive lease; no holder yields, freezes, or is preempted.
- **FR-45** [Ф2, owner: hostres] Leases belong to a heartbeated session; lease `seq` is the fencing token; terminal lease views carry usage and waits.
- **FR-46** [Ф2, owner: hostres] Without cgroups, hostres serves the same API in slots mode.

### 5.2 Required recovery and acceptance outcomes
Every scenario ID below is pinned by fault-injection tests (owner per step in `ARCHITECTURE.md §8`; rerun integrated in step 14).

- **Uncertain start (`G-1`, FR-99):**
  - `G-1a`: fast unit exits before `started` commits → attempt 2 Collects `exit.json` + `result.json`, emits `started(recovered, process: null)` + `ended(succeeded)`; CLI count 1.
  - `G-1b`: unit still running at restart → attach (`started(recovered, process)`), terminal event after inactivity; CLI count 1.
  - `G-1c`: granted (`lease.json`), never started, unconfirmed → Recover starts unit under same name; CLI count 1.
  - `G-1d`: payload began (`exec.json`) and vanished → `started(recovered)` + `ended(failed: lost)` + attempt 2 in same tx; never two live units.
  - `G-1e`: deliver push reply lost and remote unreachable during probe → `ended(failed: unreconciled)` → `failure` gate; no second push.
  - `G-1f`: superseded attempt reports late → `event.rejected(stale_attempt)`, run unchanged.
  - `G-1g`: restart while already `running` (`run_started_at` set) → Recover skips `stage_run.started`, attaches; no `UNIQUE` violation; one terminal event.
  - `G-1h`: lost submit reply + session expired across restart → FR-27 lookup (`GET /v1/sessions/S/lease?request_id=C`) returns terminal L → `started(L)` + `ended(failed: lease_lost)` + terminal view stored + attempt 2 in S2 (never replay C in S2); variant `404` updates intent to `(S2, C)` and submits once.
  - `G-1i`: lost submit reply while Faro stays running → unbounded `reconcileIntent` (FR-10 in current `S`, FR-27 if rotated) resumes to spawn on replay, holds `starting` with `hostres_unavailable` wait + alert if unreachable, yields to `stop_job` on cancel, or emits `started(L)` + `ended(failed: lease_lost)` if `S` expired.
- **Cancel while queued / starting (`G-2`, FR-100):**
  - `G-2`: cancel while lease queued (`pause_work=1`) → `stopping(cancel)` + `stop_job` dispatched at once; `started(recovered, process: null)`, release `abandoned`, `ended(stopped)`, both commands closed; resuming `work` spawns no unit.
  - `G-2b`: stop reconciles `(S, C)` before `started(L)` then releases `abandoned`; defense-in-depth late external/pre-mutex unit start exits `77`, CLI count 0, `ended(stopped)` after inactivity, terminal view stored (never `started` with `hostres_lease: null` if request landed). **Fault variant:** crash after `lease.json` gains `L` and before `started` commits → restart `stop_job` attempt 2 reuses `L` from `lease.json`, emits `started(L)` once, and does not replay the submit.
  - `G-2c`: crash right after cancel commits → restart runs `stop_job`, never dispatches `start_job`.
  - `G-2d`: cancel when granted and confirmed → release answers `draining`, unit stopped, `ended(stopped)` (or `succeeded` if valid result in grace) after inactivity, watcher stores terminal view.
  - `G-2e`: Faro down 400 s before `started` (session expired) → stop reads terminal view with S's secret, never replays in S2, drops S only after terminal view stored; variants: `e2` (lost submit reply recovered via FR-27), `e3` (FR-27 `404` → `started(null)` + `ended(stopped)`), `e4` (retiring secret retained across further restarts until every intent resolves or confirms `404`).
  - `G-2f`: stale dispatch selection when cancel commits → `ClaimCommandAttempt` updates 0 rows (both `pending` and crashed `dispatched` variants); no IO for `start_job`.
  - `G-2g`: `StartTransientUnit` D-Bus timeout while Faro stays running → start path reconciles `ListJobs`/`GetUnit` (attach, Collect, or release + `spawn_error` once confirmed absent); stop path releases, cancels/reconciles in-flight start job, stops unit, and emits `ended(stopped)` only once no job is in flight and unit is inactive.
- **Vault push recovery (`G-3`, FR-102):**
  - `G-3`: commit C pushed, crash before `result.json`, another commit C2 lands → Recover fetches, sees C ancestor of `origin/main`, emits `delivered {ref: P, commit: C, blob: B, recovered: true}` without pushing again.
  - `G-3b`: no `intent.json` written → pushes once (`recovered: false`).
  - `G-3c`: retry across UTC midnight → same path P and bytes B (from task `created`), no second push.
  - `G-3d`: target path holds different blob → `rejected(path_exists)` → `failure` gate.
  - `G-3e`: `main` moved before push → fetch, recommit, rewrite `intent.json`, up to **3 non-fast-forward retries** (**4 push attempts total**: 1 initial + 3 retries), then `rejected(push_raced)`.
  - `G-3f`: execute run dir already GC'd → deliver job carries stored `research` result, reads nothing from execute run dir.
  - `G-3g`: `notes_dir` changes before retry stage run → reads first path P from task `delivery_dir/intent.json`, never re-derives under new dir.
- **Lease loss & terminal views (`L`, FR-101, FR-93):**
  - `L-1`: Faro down > TTL → `draining(session_expired)` → `stopping(lease_lost)` + `stop_job` → `ended(failed: lease_lost)` only after unit inactivity + attempt 2 in S2.
  - `L-2`: crash after SIGTERM → `stop_job` attempt 2 sees unit inactive, one terminal event.
  - `L-3`: valid result written in grace after `lease_lost` → `ended(succeeded)`, `stop_job` closed `cancelled`, task advances to `deliver`.
  - `L-3b`: recorded cancel wins at task boundary even if valid result arrives in grace (result stored on run, task `cancelled`, no deliver/retry/gate; variants: `b2` failure in grace, `b3` non-interruptible deliver with `pending_intent = cancel`, `b4` cancel while already `stopping(lease_lost)`).
  - `L-4`: stall watchdog fires while Faro is down → `exit.json {watchdog: stall}` → `ended(failed: stalled)`.
  - `L-5`: stale grant at spawn → `hostres exec` exit 77, no `exec.json`, `failed(lease_lost)`, CLI count 0.
  - `L-6`: terminal `lease_observed` arrives in `stopping` before `ended` → stored, not overwritten by `ended`, rev deduped/ordered.
  - `L-7`: operator revokes lease → `stopping(lease_lost)`, tombstone handled, terminal view stored.
  - `L-8` (`V-2`; hostres `S-11`): SSE lease event triggers `GET /v1/leases/L`; event payload is never stored as projection (warning/alert events import per `G-13`). **Failed-GET variant:** if `GET` fails (hostres unreachable), the projection stays untouched and a later long poll retrieves the view.
- **Core, cursor, and deadline cases (`R`):**
  - `R-1`: cancel during `limit` retry backoff → `stopped(cancel)` at once, task `cancelled`, nothing admitted at `retry_after`.
  - `R-2`: cancel of waiting `deliver` → `stopped(cancel)` at once, no push.
  - `R-3`: `hostres exec` exit 69 → `failed(spawn_error)` (never `lost`), lease released `abandoned`.
  - `R-4` (`G-13`, `V-5`): hostres DB restore (`410 cursor_unknown`) → history reset (`R-9`), events re-read from `since=0`, dedupe by `(host_id, event_id)`, `/health` green.
  - `R-5` (`G-13`): one-shot hostres warnings → one `hostres.event_imported` + notification each, no open alert, `hostres_warnings_24h` incremented.
  - `R-6`: unknown input event kind → `event.rejected {rejected_kind, schema_invalid}`.
  - `R-7`: crash after temp dir + `.faro-owner`, before `job.json` → attempt 2 reuses dir; GC reclaims after run is terminal.
  - `R-8`: gate deadline passes while Faro is down → first Schedule pass submits `gate.answered(cancel)` by `system`.
  - `R-9` (D-132): a hostres history rollback means every lease is lost. **Triggers:** `410 cursor_unknown`; a restarted broker (`instance_id` differs from the one stored with the lease view, D-134) answering a lower lease `rev`; a lease or session reply contradicting the record (`404 unknown_lease` for a recorded lease, a recorded lease under another session or `request_id`, `404 unknown_session` for the current session's heartbeat). An instance change alone keeps same-history recovery. **One transaction:** `history_gen + 1`; every open lease is stored `unknown` (`starting`/`running` → `stopping(lease_lost)` + `stop_job`; a recorded cancel still wins); every unrecorded intent is cleared and its `starting` run ends `failed(lease_lost)`; both requeue through the normal retry ladder; one `hostres_history_reset` alert. **Sessions:** all abandoned, a fresh one opens; old session, lease and request IDs are never looked up, replayed or released (broker expiry reclaims them), and the reset cancels every admitted request carrying an old secret before it commits (D-134). Late old-history replies change nothing.
  - `R-10`: elapsed `retry_after` behind busy account does not mask later gate deadline (`NextDeadline(now)` strictly > `now`, no spin; `retry_after` kept for wait split).
  - `R-11`: stale `switch.set {cause: expired, expires_set_seq}` after operator replacement → `event.rejected(invalid_transition)` (pinned at step-4 `core/ops` boundary; prevented on normal engine path by single `BEGIN IMMEDIATE` tx).
- **Plan gates (`P`) & pre-step-4 hardening (`H2-AC`):**
  - `P-1` (`V-15`): hostres S-16 prerequisites pass before each gated Faro step starts.
  - `P-2` (`V-16`): every scenario has one step owner and reruns integrated in step 14.
  - `H2-AC-1` (canonical 30-char UTC & 9 SQL queries), `H2-AC-2` (exact `TEXT` `cost_usd`), `H2-AC-3` (generated resource profiles & complete `job.v1`), `H2-AC-4` (outbox startup requeue & pending-only dispatch), `H2-AC-5` (maintenance anchor, unique index & `not_before`), `H2-AC-6` (`OpenLeases` excluding `unknown` + index), `H2-AC-7` (fenced cursor & crash-final reset), `H2-AC-8` (persisted submit intent & `UpdateStageRunLease`), `H2-AC-9` (unified `EventByIdempotencyKey` & HTTP mapping), `H2-AC-10` (NUL boundary checks & step-3 contract carry-overs) — all landed on `main` (H2e).
- **Deferred Ф4 cases (`D-1`–`D-3`, `G-7`):** deploy retry (`D-1`), newer deploy superseding a stale deploy (`D-2`), and serial-per-target execution covering deploy + verify (`D-3`) move to Ф4.

---

## 6. Worker execution, capture, and vault delivery

- **FR-28** [Ф3] Agents run only through official CLIs on subscription credentials with the account's home (`claude` in Ф3).
- **FR-29** [Ф3] Agent output is obtained via CLI native schema flag (`--json-schema`) or recorded fallback, validated against the stage contract, given one repair turn by resume, then failed `invalid_output`.
- **FR-30** [Ф3] Limit, auth, and transient failures are classified only from typed fields of the CLI terminal event; a missing or unknown terminal shape is `protocol_error`.
- **FR-36** [Ф3] CLI session ID is assigned before launch; an interrupted stage run resumes that session.
- **FR-37** [Ф3] The stall watchdog (inside the unit) stops a run with no CLI event for `stall_s` (`stalled`); a process outliving its terminal event by `exit_grace_s` is killed; both survive Faro restarts.
- **FR-38** [Ф3] Wall budget counts only the agent's `running` time and is configured per tier.
- **FR-58** [Ф3] After a read-only stage, workspace tree/status and live checkouts' HEAD/status are unchanged, else `permission_violation`.
- **FR-87** [Ф3] A stage run is a serialisable `job.v1` carrying every worker input, executed through the `Worker` interface (local worker only in Ф3).
- **FR-95** [Ф3] Every CLI invocation's stdout and stderr are saved byte for byte in the run dir before decoding.
- **FR-96** [Ф3] Each stage run records a pointer to the CLI's native transcript (`path`, `sha256`, `bytes`, `offset_start`, `offset_end`), never a copy; not found is `null`.
- **FR-97** [Ф3] Each stage run writes `faro.run-manifest.v1` (embedding `stage-run.v1` plus `faro_revision`, `written_at`, `cli_home`) atomically at Collect and terminal state; manifests hold no message text.
- **FR-98** [Ф3] Usage is stored per invocation with the CLI's reported model.

### 6.1 Vault delivery (`deliver(vault)`)
- **FR-65** [Ф3] The vault lane delivers to `second-brain` under its repo lease and validates note front-matter against `faro-contract.toml` before push.
- **FR-102** [Ф3] Path and note bytes are pure functions of job inputs (`research` result carried in job, `task_seq`, `title`, `created` = task creation time) and `notes_dir`: `<notes_dir>/<created date>-<slug(title)>-<task_seq>.md`.
  - **Slug & pre-push validation (D-110, D-119):** `slug(title)` is a zero-regex rune function (lowercase, Russian Cyrillic `а–я`/`ё` → ASCII transliteration, keep `[a-z0-9]`, collapse other runs to `-`, trim `-`, cap at **64 ASCII chars**, fallback `"note"`). Before writing `intent.json`, committing, or pushing, the worker validates candidate `ref` (**≤ 471 UTF-8 chars**, guaranteeing `path@sha` fits **512-char** `outcome.delivery_ref`, valid `rel_path`/`AgentText`) and front-matter: invalid `ref` fails locally `failed(invalid_output)` with zero remote mutation; invalid front-matter returns `rejected(front_matter_invalid)`; malformed `faro-contract.toml` fails `failed(protocol_error)`.
  - **Intent & recovery:** `intent.json {ref, expected_old, commit, path, blob}` lives in a per-task `delivery_dir`; every retry reuses its first resolved path across midnight and `notes_dir` changes. After any ambiguous outcome, the worker fetches first: commit reachable on `origin/main` or path holding this blob returns `delivered` with the original SHA (`recovered: true`); another blob returns `rejected(path_exists)`; non-fast-forward retries up to **3 times** inside the stage (**4 push attempts total**: 1 initial + 3 retries; fetch before repush), then `rejected(push_raced)`.

---

## 7. Read API, observability, maintenance, and retention

- **FR-70** [Ф3] All state changes are events in `event.v1`; each input appends itself and its derived events in one transaction.
- **FR-71** [Ф3] Per-task stage timeline (states, run time, wait time per run) is computed from events.
- **FR-72** [Ф3] Tokens and exact decimal `cost_usd` (`TEXT`, never `REAL`) are stored per invocation only and summed in Go per stage run, stage, and task (`all NULL → null`); usage without a terminal event is summed from typed stream events and marked `partial: true`.
- **FR-73** [Ф3] Saved queries (`cost`, `time`, `failure_rate`) are served by `GET /v1/insights/{name}`; each decision's wait is counted once.
- **FR-74** [Ф3] The read API is versioned (`/v1`, 7 read + 4 write = 11 operations), schema-pinned, and the event log is readable by seq (`since=`).
- **FR-90** [Ф3] Logs are one JSON object per line on stderr (journald) with `ts`, `level`, fixed `msg` code, and applicable `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id`.
- **FR-91** [Ф3] Claim and admit decisions record wait splits (`paused_s`, `retry_backoff_s`, `contention_s`) computed at decision time from durable rows only; hostres queue wait per reason comes from the lease's terminal view.
- **FR-93** [Ф3] Each stage run stores the highest `(history_gen, rev)` projection of its hostres lease view (fenced against `hostres_cursor.history_gen`, preserving terminal views on terminal runs); `OpenLeases` watches only `lease_json IS NULL` or `state IN ('queued', 'granted', 'draining')` (excluding `'unknown'` and terminal states); lease events only trigger `GET`; a history rollback stores every open lease `unknown` in the transaction that raises `history_gen` (`R-9`); `/health` shows hostres health.
- **FR-75** [Ф3] Config with an unknown key or type error fails load and stops startup.
- **FR-76** [Ф3] Global `pause` switch stops claims with actor, reason, and optional `expires_at`; queued tasks show `paused`; intake queues by default (`reject_if_paused` opts out).
- **FR-80** [Ф3] `/health` reports DB, engine lag, due outbox rows, next deadline, hostres (reachability, contract, sessions, health), runner CLI versions, disk, last GC and backup, open alerts, and `hostres_warnings_24h`.
- **FR-81** [Ф3] Health degradations raise and clear typed alerts through `notify`. Hostres warning/alert events are imported once keyed by `(host_id, event_id)`, notified, and never left open; cursor `(instance_id, seq)` commits with each import (and info events); `410 cursor_unknown` triggers a history reset (`R-9`) and a re-read from `since=0`.
- **FR-82** [Ф3] Online SQLite backup runs every `backup_every_s` (default daily) and before each migration; restore check verifies integrity and event count.
- **FR-83** [Ф3] GC runs inside Faro every `gc_every_s`: deletes raw CLI logs after `cli_log_retention_days` (≥ 30), run dirs and workspaces after retention (never removing a `run_dir` while SQLite shows an open lease or unreconciled submit intent), any temp or workspace dir whose `.faro-owner` names a terminal run, and `delivery_dir` only once its task is terminal. Manifests are never deleted. Each run emits `command.finished`.
- **FR-84** [Ф3] Every switch stores actor, reason, and optional `expires_at`; expiry reverts to default via `switch.set {cause: expired, expires_set_seq}` naming the row it expires (never clearing a newer row) and notifies.

---

## 8. Non-functional requirements and stable FR/NFR index

### 8.1 Non-functional requirements (`NFR-1`–`NFR-23`)
- **NFR-1** [Ф3] No decision from free text: no decision reads a prose field; tool output is parsed only from machine formats (JSON, `--porcelain`, `-z`, JUnit XML).
- **NFR-2** [Ф3] Contracts have one source (`contracts/` JSON Schemas); Go types, HQ TypeScript types, and wire schemas are generated, and CI fails on stale or untracked generated code.
- **NFR-3** [Ф3] Schema is relational with one `goose` migration per phase, written when the phase starts; no KV table; each column group has one writer. Migrations freeze at the first real deployment (Ф5): until then only a database created with the embedded schema starts (a missing or different fingerprint is refused before recovery writes, and `0001` may change); after it every schema change is a new numbered migration (D-133).
- **NFR-4** [Ф3] Fail closed: unknown enum values, config keys, CLI shapes, or corrupt DB state stop that decision with an error and never take a default.
- **NFR-5** [Ф3] Transitions are idempotent by event ID, command ID + attempt, `(history_gen, rev)`, SHA, or boot ID; never by time window or ID order.
- **NFR-6** [Ф3] `core/` imports no IO, clock, randomness, network, filesystem, exec, or DB package (`depguard` + `forbidigo`).
- **NFR-7** [Ф3] `exhaustive` lint (`default-signifies-exhaustive: false`) passes on every state/kind switch.
- **NFR-8** [Ф3] Tests are deterministic (fake clock, IDSource, CLI, hostres, git remote); real processes only under tag `realproc`.
- **NFR-9** [Ф3] Only the Faro daemon writes the DB; a second writer fails to start (exclusive lock file).
- **NFR-10** [Ф3] Size budget: ≤ 2,000 lines per package, ≤ 80 lines per function; each feature spec-lite names its kill metric and date.
- **NFR-11** [Ф3] `kill -9` of Faro at any point never duplicates a state-mutating side effect and never kills a running agent (intent → probe → one event); Discord notifications (`send_notification`) are the explicit exception—at-least-once delivery with no recovery probe, recording each attempt via `command.finished`.
- **NFR-12** [Ф3] All timestamps are UTC from the injected clock; order comes from writer `seq`, never timestamps or IDs.
- **NFR-13** [Ф3] Every file Faro writes that another process reads uses temp file + rename (+ fsync for intents/sessions).
- **NFR-14** [Ф3] Faro deletes files only inside Faro-owned roots, never paths read from tool output, and never touches CLI account homes.
- **NFR-15** [Ф3] Every subprocess and network call has an explicit timeout from config.
- **NFR-16** [Ф3] Faro code holds no repo-specific rule; per-repo behavior comes from `faro-contract.toml`.
- **NFR-17** [Ф3] One static binary (`CGO_ENABLED=0`) for `linux/amd64` and `linux/arm64` (`darwin/arm64` worker in Ф6).
- **NFR-18** [Ф3] Raw CLI streams (FR-95) form a replay corpus pinning classification decisions (non-regression enforced from Ф4).
- **NFR-19** [Ф3] No regex anywhere: zero `regexp` imports in module code or tests, zero JSON Schema regex keywords (vendored included), no regex lint exclusions; any exception needs Dima's approval via ADR.
- **NFR-20** [Ф3] Identity IDs are UUIDv7 generated outside pure core; systemd unit names use 32 hex digits, never dashed UUIDs.
- **NFR-21** [Ф3] Native transcripts and raw CLI logs are `0600` in `0700` dirs and never served by API, HQ, or Discord.
- **NFR-22** [Ф3] Retention: events, stage runs, invocations, and manifests kept forever (backed up); raw CLI logs ≥ 30 days; journald by host policy.
- **NFR-23** [Ф3] Contracts, declarations, and DDL hold only the current phase; later phases design their schemas, enums, and migrations when they start.

### 8.2 Stable index of deferred, removed, and hostres-future FRs
All active Ф3 requirements (`FR-1`–`FR-3`, `FR-11`–`FR-15`, `FR-19`–`FR-23`, `FR-25`–`FR-31`, `FR-34`, `FR-36`–`FR-46`, `FR-58`, `FR-65`–`FR-66`, `FR-68`, `FR-70`–`FR-76`, `FR-80`–`FR-84`, `FR-87`, `FR-90`–`FR-91`, `FR-93`, `FR-95`–`FR-102`, `FR-104`–`FR-109`) are specified in §§2–7 above. Reserved later-phase or removed IDs (not designed in Ф3 contracts or DDL per NFR-23):

| IDs | Phase / status | Summary |
|---|---|---|
| **FR-4**, **FR-5** | Ф4 | Task dependency DAG, cycle rejection, and `dependency_failed` gate on failed/cancelled parent. |
| **FR-6**, **FR-7** | Ф4 | Typed task comments (`dima\|randy\|agent\|system\|external`) and `steer` comments (≤ 3 per run, `dima`/`randy` only). |
| **FR-8** | Ф4 | `draft` task state released only via `faro task release`. |
| **FR-9** | Ф6 | External system per-system API tokens mapped to `external:<system>`. |
| **FR-10** | Ф5 | Discord adapter creating tasks and answering gates through HTTP API. |
| **FR-16**, **FR-17**, **FR-18** | Ф4 / Ф5 / Ф6 | Work types: `dev.repo`, `adr`, `report` (Ф4); `host.inspect`, `host.change`, `ops.deploy` (Ф5); `micro`, `dev.multi` (Ф6). |
| **FR-24** | Ф4 | Per-repo running-task limit and `exclusive` repo mode. |
| **FR-32**, **FR-33**, **FR-35** | Ф4 | Multi-account per-model quota pool eligibility, `(account, pool)` cooldowns, and task CLI/model pins. |
| **FR-47** | Removed | GPU yield deferred in `hostres` v1 (D-032). |
| **FR-48** | Ф6 (`owner: hostres`) | Admission charging measured usage instead of declared tokens. |
| **FR-49**–**FR-57** | Ф4 | Repo-contract checks, JUnit-only parsing, red-tree memory with audited rerun grant, fresh `origin/main` merge, in-diff attribution, skipped tests red, `overrun` gate, AC-numbered review with 2-loop limit (all nine IDs: FR-49, FR-50, FR-51, FR-52, FR-53, FR-54, FR-55, FR-56, FR-57). |
| **FR-59**–**FR-64**, **FR-103** | Ф4 | Integrate (already-landed check, porcelain push classes, conflict loop, landed final for agents), policy-gated deploy/rollback with probes, `superseded`, and deploy intents before effects (cases `D-1`–`D-3`; all seven IDs: FR-59, FR-60, FR-61, FR-62, FR-63, FR-64, FR-103). |
| **FR-67** | Ф4 | Approval gates never auto-approve on timeout or error. |
| **FR-69** | Ф5 | Typed manual action for `host.change` apply. |
| **FR-77**, **FR-78**, **FR-79** | Ф4 | `hold` (checkpoint stop), `drain` (stop new runs until zero), and stopped-daemon self-deploy with verification. |
| **FR-85**, **FR-86** | Ф5 | Import open Hermes Kanban cards and migrate `kanban.db` consumers to Faro API / frozen archive. |
| **FR-88**, **FR-89** | Ф6 | Remote `faro worker` on Linux (hostres leases) or macOS (**Faro slots, no hostres** per D-089), and heartbeat TTL expiry → `lost`. |
| **FR-92**, **FR-94** | Ф4 | Per-pool quota time series and `GET /v1/routing`. |
