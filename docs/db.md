# faro DB: tables, owners, events

Schema: [`db/migrations/`](../db/migrations/) (goose, split by phase: `0001_init.sql` Ф3, `0002_phase4.sql`, `0003_phase5.sql`, `0004_phase6.sql`). Queries: [`db/queries/`](../db/queries/) (Ф3) and `db/queries/next/` (sqlc).
SQLite WAL; the `engine` is the only writer (ADR-0001 §3, NFR-9). Each column group has exactly **one owner**: the aggregate whose `Apply` decides it, or the engine for log mechanics. The engine persists the owner's decision in the transaction of the input that caused it. `core/queue` proposes decisions and owns nothing (F-17). No key-value table; JSON columns hold whole schema-validated documents and are never partially updated.

## Tables by phase
| phase | tables | count |
|---|---|---|
| Ф3 | `events`, `outbox`, `work_types`, `tasks`, `task_repos`, `task_deps`, `task_comments`, `workspaces`, `stage_runs`, `invocations`, `repo_leases`, `gates`, `switches`, `timers`, `alerts`, `artifacts` | 16 |
| Ф4 | + `checks`, `rerun_grants`, `integrations`, `quota_readings`, `account_blocks`; columns: task pins and `exclusive`, stage-run checkpoint, comment `delivered_event_id` | 21 |
| Ф5 | + `task_search` (FTS5, not a source of truth); task `legacy_ref`, `needs_rewrite` | 22 |
| Ф6 | task `deadline` | 22 |

Config (repos, accounts, pools, models, roles) is held in memory, validated at load and recorded by `config.applied` (F-1). `work_types` stays because tasks pin a declaration by sha (FR-12).

## Owner table
| table | column group | owner | inputs that change it (derived events written alongside) |
|---|---|---|---|
| `events` | all | engine (append; `seq` assigned here) | every input and derived event |
| `outbox` | row insert | the aggregate whose `Apply` returned the command, or `notify.For` | the causing input |
| `outbox` | `state`, `attempts`, `dispatched_at`, `done_at`, `result_event_id`, `cancelled_by_event` | engine | each dispatch attempt is claimed here before IO (`ClaimCommandAttempt`, X-1); `command.completed/failed` and other results (causation = command, same attempt); `cancelled` when core emits `stop_job` for a pending `start_job`, or by the run's terminal event for a dispatched one (F-13, X-2) |
| `work_types` | all | engine on config load | `config.applied` |
| `tasks` | identity, `submit_sha256` | core/task | `task.submitted` only: the hash of the original submission, compared on intake replay (X-13) |
| `tasks` | `spec_json`, `title`, class, tier, role | core/task | `task.submitted`, `task.edited` |
| `tasks` | `state`, `pending_intent`, `outcome_*`, `current_stage`, `enqueued_at`, `enqueue_seq`, `updated_at`, `closed_at` | core/task | `task.released/parked/cancelled/claimed`, `dep.failed`, `stage_run.succeeded/failed/stopped`, `gate.answered`, `timer.fired` (→ `task.state_changed`) |
| `task_repos` | all | core/task | `task.submitted`, `task.edited` |
| `task_deps` | all | core/task (cycle check) | `task.submitted`, `dep.linked`, `dep.unlinked`, `gate.answered` (continue_without, fix_task) |
| `task_comments` | row | core/task | `comment.added` |
| `workspaces` | row, `state` | core/task | `stage_run.started` (created by the worker in Prepare); `command.completed(remove_workspace)` |
| `stage_runs` | identity (`task_id`, `stage`, `kind`, `attempt`, `created_seq`, `resumed_from`) | core/task | inputs that derive `stage_run.created` |
| `stage_runs` | routing (`resolved_*`, `account_id`, `route_source`, `role`, `repo_lease_*`) | core/task (applying the admit decision) | `stage_run.admitted` |
| `stage_runs` | process and preparation (`unit`, `run_dir`, `temp_dir`, `pid`, `boot_id`, `session_id`, `cli_version*`, `prompt_sha256`, `agent_skills_commit`, `workspace_id`, `hostres_*`, `started_at`) | core/task | `stage_run.started` (also `recovered`, X-1) |
| `stage_runs` | end (`state`, `failure_*`, `stop_*`, `ended_at`, `running_s`, `transcript_*`, `result_*`, `routing_key`, `tree_sha`) | core/task (ladder, result routing) | `stage_run.succeeded/failed/stopped`; stop requests from `task.cancelled` and `stage_run.lease_observed` (→ `stage_run.stop_requested`, X-3). No usage columns: usage is only in `invocations` (X-19) |
| `stage_runs` | `lease_receipt_json` | core/task | the terminal result; a `draining` receipt is settled (state, end reason, usage) by `stage_run.lease_observed` (X-10) |
| `invocations` | all | core/task | `stage_run.succeeded/failed/stopped` (`invocations[]`) |
| `artifacts` | row | core/task | `stage_run.started`, `stage_run.succeeded/failed/stopped` (`artifacts[]`) |
| `artifacts` | `retained` | core/ops | `command.completed(run_maintenance gc)` |
| `repo_leases` | holder, `fencing_token`, `acquired_event_id` | core/task | `stage_run.admitted` (acquire; token = its seq; Ф6: a dev.multi integrate holds several rows, all acquired in that one transaction, X-15); the holder's end once the unit is confirmed inactive (F-7) |
| `gates` | all | core/task | `gate.opened` from a result, ladder or `dep.failed`; `gate.answered`, `timer.fired` (→ `gate.resolved`, `gate.reminded`); `task.cancelled` (→ `gate.cancelled`) |
| `timers` | rows | the aggregate that set the deadline (core/task: gate, retry, workspace GC; core/ops: switch expiry, maintenance) | the input of that transition; `created_seq` = its seq, `ordinal` = position among the timers it creates (equal deadlines fire in that order, X-17) |
| `timers` | `state`, `fired_event_id` | engine (timer scanner) | `timer.fired` |
| `switches` | all | core/ops | `switch.set`, `switch.cleared`, `timer.fired` (→ `switch.expired`) |
| `alerts` | all | core/ops | `alert.raised`, `alert.cleared` (from the health checker and the hostres event subscriber) |
| `checks` (Ф4) | all | core/task | `stage_run.succeeded` (checks, integrate land steps with `phase=land`, F-26) |
| `rerun_grants` (Ф4) | row; `consumed_by` | core/task | `checks.rerun_allowed`; `consumed_by` is claimed by the `stage_run.admitted` of the one run it authorises; a redispatch of that run reuses it, a new run needs a new grant (X-16) |
| `integrations` (Ф4) | all | core/task | `stage_run.succeeded` (integrate; deploy and verify columns) |
| `quota_readings` (Ф4) | all | core/route | `quota.reading` |
| `account_blocks` (Ф4) | all | core/route | `stage_run.failed(limit\|auth)` (→ `account_block.set`), `quota.reading`, `timer.fired`, `config.applied` (→ `account_block.cleared`) |
| `task_search` (Ф5) | all | engine (index of `task.submitted`, `task.edited`, `comment.added`) | same |

Events without a state table: `event.rejected`, `command.failed` (also on `outbox`), `self_deploy.*` (Ф4).

## JSON columns
| column | schema |
|---|---|
| `events.payload_json` | `faro/event.v1#/$defs/payload/<kind with dots as underscores>` |
| `stage_runs.lease_receipt_json` | `faro/common.v1#/$defs/hostres_receipt` (projection, ADR-0001 §9) |
| `outbox.payload_json` | `faro/command.v1#/$defs/payload/<kind>` |
| `work_types.declaration_json` | `faro/work-type.v1` |
| `tasks.spec_json`, `tasks.outcome_json` | `faro/task-spec.v1`, `faro/common.v1#/$defs/outcome` |
| `workspaces.repo_ids_json` | array of `common.v1` `repo_id` |
| `stage_runs.result_json` | the `$id` in `stage_runs.result_schema` |
| `gates.options_json`, `gates.context_json` | `faro/gate.v1#/properties/options`, `#/$defs/context` |
| `switches.overlay_json` (Ф4) | `faro/routing.v1#/properties/table/items` |
| `checks.failing_json` (Ф4) | `faro/checks.v1#/$defs/step_result/properties/failing` |

## Notes
- **Ids and order.** Ids are UUIDv7 text (36 chars), from the engine's `IDSource`. `events.seq` and `outbox.seq` are `INTEGER PRIMARY KEY AUTOINCREMENT`; `tasks.seq`, `tasks.enqueue_seq`, `stage_runs.created_seq` and repo-lease fencing tokens are event seqs. Every ORDER BY uses seq (F-29).
- **No string patterns.** No LIKE, GLOB or regex in CHECKs: timestamps are checked by `substr(x, -1) = 'Z'` and length; paths by `substr`/`instr`.
- **Waits are not stored.** They are computed from the snapshot (`queue.sql`) at read time; the claim and admit decisions carry `waited_s` and `wait_s_by_reason` for the insights.
- **Slots are not rows.** Agent slots are the active agent stage runs; account concurrency is the active runs per account; only the repo lease has a row (with a fencing token).
- **Invariants as CHECKs:** terminal state ⇔ `closed_at` and outcome; `failed` ⇔ `failure_class`; `stopped` ⇔ `stop_reason`; `succeeded` ⇔ result + routing key; terminal stage-run state ⇔ `ended_at`; `apply_default` only with a stop/wait default (Q3); Ф4 approval default `reject` and Dima only; one open gate per task; one active switch per scope; `cancelled` outbox row ⇔ its cancelling event.
- **Enums are CHECKs** with `-- enum:` markers; the validator compares them with the schema enum at the migration's `-- phase:`. A later phase widens a CHECK by rebuilding the table (SQLite 12-step procedure: foreign keys off, one transaction, `goose NO TRANSACTION`, backup first). Migrations after `0001` are forward-only; restore the pre-migration backup to go back.
- `*_event_id` foreign keys are `DEFERRABLE INITIALLY DEFERRED` (state rows and their event share a transaction); they reference `events.id` (UNIQUE).
