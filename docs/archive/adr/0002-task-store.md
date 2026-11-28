> Historical, not authoritative. Current: docs/SPEC.md §2 and docs/ARCHITECTURE.md §3.

# ADR-0002: own task store

- Status: proposed (step 06: Ф3 cut to its exit gate; review 0003 G-5 applied; step 07: V-11; amended 2026-11-28 by [ADR-0006](0006-f3-hardening-and-ownership.md) H1/H1b/H1c)
- Date: 2026-11-26 (amended 2026-11-28)
- Inputs: plan §3 and §7, decision log 2 and 7, research `2026-11-shuffler-reset-task-tracker.md`, `E-board.md`, reviews 0001–0003, H1 audit (`plan/trap-hunt.md`, `plan/trap-hunt-verify.md`)
- Related: [ADR-0001](0001-faro-architecture.md) (engine, events, stage runs), [ADR-0006](0006-f3-hardening-and-ownership.md) (hardening & ownership), [PROJECT_SPEC](../PROJECT_SPEC.md) FR-1–FR-10, FR-66–FR-69, FR-85, FR-86

## Context
Since 1 Nov every assigned Hermes card has gone to shuffler, and Hermes' own dispatcher has not spawned a worker since 19 Oct. The board still interferes: it reclaims claims, routes repeated blocks to `triage` (exit only by raw SQL), leaks notify subscriptions, stores comment authors as free text and keeps control fields as YAML in the card body. An external tracker cannot claim a task in the same transaction as faro's stage-run rows. Dima needs no hand-moved board; HQ is the only human UI (decision log 2). The Ф3 exit gate is 10 independent research tasks, so Ф3 keeps only what they need (§Later).

## Decision

### 1. faro owns its task store
Tasks, gates and the event log live in faro's SQLite DB, written only by the engine. No other scheduler, no LLM feature in the store, no UI outside HQ. Writes go through the CLI (Randy), the HTTP API (Discord adapter, later external systems) and later HQ. Ideas stay in the vault.

### 2. Task record (`task-spec.v1` + `tasks`)
| field | rule |
|---|---|
| `id`, `seq` | UUIDv7 identity; `seq` = writer seq of `task.submitted`, the number humans use (`faro task show 42`) |
| `spec` | the validated `task-spec.v1`, stored whole in `tasks.spec_json`, never changed |
| `title`, `brief_md` | brief is prose for the agent only; no decision reads it |
| `acceptance[]` | `{n, text}`, shown as `AC-n`; integers, never a string to parse |
| `work_type` | name or intake alias; intake pins `{name, version, sha256}` (FR-12) |
| `repos[]` | `{repo_id, kind: primary\|extra}`; ids from the registry; `tasks.primary_repo` for listing |
| `priority_class`, `tier`, `role`, `options.web`, `reject_if_paused` | the other Ф3 fields |
| `state`, `pending_intent`, `outcome`, `current_stage`, `enqueued_at`, `enqueue_seq`, `created_at` | engine-owned; `created_at` = ts of `task.submitted`, also the vault note's `created` (G-14) |

Typed columns exist only for what queries decide or filter on. Per-type rules (repo counts, minimum acceptance, allowed options, aliases) live in the declaration's `intake` and `workspace` blocks and are checked after schema validation (F-21).

### 3. Task lifecycle
States: `queued`, `running`, `blocked`, `done`, `cancelled`. Every change is the derived event `task.state_changed {from, to, cause}`. `running` means claimed; while running the task **always has a current stage run** (waiting, starting, running or stopping), retries included (G-5). Wait reasons are computed live.

| from | input | guard | to | derived / commands |
|---|---|---|---|---|
| — | `task.submitted` | spec and intake rules valid | `queued` | `enqueue_seq` = input seq |
| `queued` | `task.claimed` (decision) | no pause, agent slot free | `running` | `stage_run.created` at `current_stage` (entry for a new task) |
| `queued` | `task.cancelled` | — | `cancelled` | — |
| `running` | `stage_run.ended` (any state) | **a recorded cancel**: the run's `stop_cause = cancel`, or `pending_intent = cancel` | `cancelled` | the run's actual state and result or failure are stored first (F-8); **no** successor, retry or gate (V-11). Checked before every row below |
| `running` | `stage_run.ended(succeeded)` | edge → stage | `running` | `stage_run.created` |
| `running` | `stage_run.ended(succeeded)` | edge → end | `done` | outcome |
| `running` | `stage_run.ended(succeeded)` | edge → gate | `blocked` | `gate.opened` |
| `running` | `stage_run.ended(failed)` | ladder retries | `running` | `stage_run.created` (attempt + 1, `retry_after` if it must wait) in the same transaction |
| `running` | `stage_run.ended(failed)` | ladder exhausted or breaker | `blocked` | `gate.opened(failure)` |
| `running` | `task.cancelled` | current run `waiting` (any kind) | `cancelled` | run → `stopped(cancel)` in this transaction; no command (G-5) |
| `running` | `task.cancelled` | current run `starting`, or `running`/`stopping` and interruptible | `running` | run → `stopping(cancel)` + `stop_job`; on its `ended`, whatever its state: `cancelled` (first row) |
| `running` | `task.cancelled` | current run `running`/`stopping` and not interruptible (deliver) | `running` | `pending_intent = cancel`; applied when the run ends (F-9) |
| `blocked` | `gate.answered` (human, or the default at the deadline) | option effect **resume** | `queued` | `gate.closed(resolved)`; `current_stage` = the stage whose run opened the gate |
| `blocked` | as above | effect **cancel** | `cancelled` | `gate.closed(resolved)` |
| `blocked` | `task.cancelled` | — | `cancelled` | `gate.closed(cancelled)` |
| `done`, `cancelled` | anything | — | — | `event.rejected(invalid_transition)` |

- `queued` tasks and `waiting` agent runs compete for agent slots in one order: effective class (aging, never into p1), then `enqueue_seq` (FR-22). A slot is an active agent stage run.
- No hidden routing: no `triage`, no auto-reclaim; every repeated failure ends in a typed gate.

### 4. Gates
A gate is `{kind, question, options[], default_option, deadline, allowed_actors, context}`. Option semantics are defined once in `gate.v1` `x-faro-gate-kinds` and generated into the Go table and this list (F-19). Resume always targets the stage whose run opened the gate.

| kind | opened when | options → effect (default first) | actors | deadline (default applies) |
|---|---|---|---|---|
| `decision` | agent result `blocked` with a question | cancel; agent options → resume with the answer | dima, randy | only if the declaration allows it and the default is cancel |
| `failure` | ladder exhausted or breaker; deliver rejected; `auth` | cancel; retry → resume; extend_budget → resume | dima, randy | `gates.deadline_s.failure` (cancel) |

Gate states: `open` → `resolved` (an answer, or at the deadline a `gate.answered` decision by actor `system` with the default) | `cancelled` (task cancelled), all through `gate.closed`. One open gate per task; a gate without a deadline stays open until answered. Notifications go through `notify.For(gate.opened)`.

### 5. Intake and idempotency
| channel | actor | path |
|---|---|---|
| CLI `faro task create/cancel/show/list`, `faro gate answer`, `faro switch set` | `randy` or `dima` (local user mapping) | HTTP API on the unix socket |
| HTTP `POST /v1/tasks` | per-client token → actor | same handler |

Every write endpoint (`POST /v1/tasks`, `POST /v1/tasks/{id}/cancel`, `POST /v1/gates/{id}/answer`, `POST /v1/switches`) validates syntax/schema first (`422`, stores nothing and consumes no key, FR-1), then runs the **same** `EventByIdempotencyKey(actor_kind, actor_id, idempotency_key)` lookup inside `BEGIN IMMEDIATE` **before** applying current admission rules (`reject_if_paused`) or choosing a replay response (D-121): a cross-endpoint key collision (`existing.kind != endpoint_kind`, e.g. `switch.set` K followed by `task.submitted` K) returns `409 idempotency_conflict` without touching `events_actor_idem`. For a matched `task.submitted`, replay compares `tasks.submit_sha256` (same hash → `200` existing task regardless of a later pause; different hash → `409 idempotency_conflict`, FR-3, X-13); fresh intake resolves aliases (`research.repo|multi|web` → `research`, F-6) and checks declaration intake rules and `reject_if_paused` atomically inside the same transaction (pre-persist failures store nothing and consume no key, D-114). For matched non-intake writes (`cancel`, `gate answer`, `switch set`), replay compares canonical caller-supplied request identity `(kind, target_id, caller_fields)` ignoring server-generated fields (`switch_id`): mismatch → `409 idempotency_conflict`, match + accepted → `200 accepted {replayed: true}`, match + derived `event.rejected` → the mapped HTTP error (`unknown_entity` → `404 unknown_task` on cancel or `404 not_found` on gate answer; never `200`, D-119, D-121).

### 6. HQ read API (`/v1`, versioned)
| endpoint | returns |
|---|---|
| `GET /v1/tasks`, `GET /v1/tasks/{id}` | summaries with the open gate; task with stage timeline (run and wait time), stage runs with usage and lease, gates, live waits, totals |
| `GET /v1/stage-runs/{id}` | one stage run (the manifest's `stage_run`) |
| `GET /v1/queue` | queued tasks and **every** active stage run with live reasons and usage so far (G-5) |
| `GET /v1/events?since=<seq>` | the event log, polled by seq |
| `GET /v1/insights/{cost\|time\|failure_rate}` | saved queries |
| `GET /v1/health` | ADR-0001 §12 |
| writes | `POST /v1/tasks`, `POST /v1/tasks/{id}/cancel`, `POST /v1/gates/{id}/answer`, `POST /v1/switches` |

Each response carries `schema: faro.api.v1.<name>`; within v1 changes are additive. Multi-query read endpoints execute all SQLite queries inside one `store.ReadTx` (`BEGIN DEFERRED`) snapshot and compute live waits via `core/queue.Evaluate` (D-114); `hostres_wait` is a live pass-through from `leases` attached only when its `(lease_id, history_gen)` matches the SQLite snapshot row, else `null` (never fabricated from `lease_json`, D-121), and `cost_usd` totals are summed in Go from exact `TEXT` decimals (D-116). Raw CLI logs and transcripts are never served.

## Later
- **Ф4:** drafts (`task.released`, `task.parked`, `task.edited`, FR-8); dependencies and the `dependency_failed` gate (`task_deps`, `dep.*`, level-triggered, FR-4, FR-5); typed comments and steer (`task_comments`, FR-6, FR-7); hold and `held`/`failed` states; `approval`, `red_outside_diff`, `loop_exhausted`, `deploy_failed` gates and declared resume targets; gate reminders; SSE stream; `/v1/routing`; task pins and grants.
- **Ф5:** Hermes Kanban import (read with `mode=ro`, open cards → specs, authors as `external:hermes:<author>`, prose grants → drafts with `needs_rewrite`), FTS search, porting the 18 `kanban.db` consumer sites found on 2026-11-26 (hq snapshot and tasks section, automation watchdogs and backup hooks, agent-skills tracking skills, `~/.hermes/scripts/board_watch.py`); Discord intake; `host_action` gate.
- **Ф6:** external systems with per-system tokens (`external:<system>`); `partial_land`.

## Alternatives
- Keep Hermes Kanban behind an adapter: upstream semantics underneath, raw SQL writes, no same-transaction claim.
- beads: the best agent claim model, but Dolt plus a fast-moving third-party state machine; we copy its ready/claim idea.
- Backlog.md, Plane, Vikunja, Kanboard, Taiga, GitHub Issues, vault cards: no atomic claim, a human board UI Dima does not want, or a network dependency in the scheduling path.
- Keeping drafts, deps and comments in Ф3: none of the 10 exit tasks needs them, and each added states and inputs to verify.

## Consequences
- Claim and stage-run rows commit in one transaction; one source of truth for task state.
- A running task is never invisible: its current run is in `/v1/queue`, and a cancel always has a run to stop.
- faro provides CLI verbs, backup and an HQ read model itself; HQ, watchdogs, backup and Randy's skills are ported in Ф5.
