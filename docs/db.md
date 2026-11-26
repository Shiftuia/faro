# faro DB: tables, owners, events

Schema: [`db/migrations/0001_init.sql`](../db/migrations/0001_init.sql) (goose). Queries: [`db/queries/`](../db/queries/) (sqlc).
SQLite WAL; the `engine` is the only writer (ADR-0001 §3, NFR-9). "Owner" below is the single component whose
decision produces the rows; `engine` persists them in the same transaction as the event. Nothing else writes.
No key-value table. JSON columns hold only schema-validated payloads, and each names its schema.

## Owner table
| table | column group | owner (decides) | events that change it |
|---|---|---|---|
| `events` | all | engine (append only) | every event |
| `outbox` | row insert | core/* via engine (commands returned by `Apply`/`Schedule`) | the event that caused it |
| `outbox` | `state`, `attempts`, `dispatched_at`, `done_at`, `result_event_id` | engine on dispatch reports | `command.dispatched`, result event (`causation_id` = command id), `command.failed` |
| `repos` | registry columns | engine on config load | `config.applied` |
| `repos` | `fencing_seq` | core/task (repo integration lease) | `repo_lease.acquired` |
| `work_types` | all | engine on config load | `config.applied` |
| `accounts`, `pools`, `account_pools` | config columns | engine on config load | `config.applied` |
| `accounts` | `auth_state`, `auth_failed_credential_sha256` | core/route | `account.auth_failed`, `account.auth_restored` |
| `quota_snapshots`, `quota_snapshot_pools` | all | routing adapter result → engine | `quota.snapshot` |
| `cooldowns` | all | core/route | `cooldown.started`, `cooldown.cleared` |
| `tasks` | spec columns, `payload_sha256`, `legacy_ref`, `needs_rewrite` | tracker intake → core/task | `task.submitted`, `task.edited` |
| `tasks` | `state`, `outcome_*`, `current_stage`, `enqueued_at`, `updated_at`, `closed_at` | core/task (lifecycle), core/queue (claim) | `task.released`, `task.parked`, `task.claimed`, `task.held`, `task.cancelled`, `task.closed`, `task.blocked`, `task.requeued`, `dep.failed`, `gate.resolved` |
| `task_repos`, `task_acceptance`, `task_grants` | all | tracker intake → core/task | `task.submitted`, `task.edited` |
| `task_deps` | all | core/graph (cycle check) | `dep.linked`, `dep.unlinked`, `task.submitted` (parents) |
| `task_comments` | row | tracker → core/task | `comment.added` |
| `task_comments` | `delivered_event_id` | core/task | `steer.delivered` |
| `task_search` | all (FTS5 index, not a source of truth) | engine | `task.submitted`, `task.edited`, `comment.added` |
| `workspaces` | all | core/task (requests), workspace adapter results | `workspace.created`, `workspace.removed` |
| `stage_runs` | identity (`task_id`, `stage`, `kind`, `attempt`, `resumed_from`, `enqueued_at`) | core/graph + core/task | `stage_run.created` |
| `stage_runs` | routing (`resolved_*`, `account_id`, `route_source`, `role`, `prompt_sha256`, `agent_skills_commit`, `workspace_id`, `repo_lease_fencing_token`) | core/route + core/queue | `stage_run.admitted` |
| `stage_runs` | hostres lease (`hostres_*`) | core/queue (request), leases adapter results | `hostres_lease.requested`, `.granted`, `.released`, `.lost` |
| `stage_runs` | process (`unit`, `pid`, `pid_start_time`, `boot_id`, `cli_version*`, `session_id`, `started_at`) | runner results | `runner.started`, `runner.session` |
| `stage_runs` | end (`state`, `failure_*`, `stop_*`, `ended_at`, `running_s`, usage, `result_*`, `routing_key`, `tree_sha`) | core/task (retry ladder, result routing) | `stage_run.stop_requested`, `.succeeded`, `.failed`, `.stopped`, `.lost` |
| `repo_leases` | all (row = held) | core/queue | `repo_lease.acquired`, `repo_lease.released` |
| `checks`, `check_failures` | all | verify adapter result → core/task | `stage_run.succeeded` (checks or integrate result) |
| `rerun_grants` | row | tracker → core/task | `checks.rerun_allowed` |
| `rerun_grants` | `consumed_by` | core/task | `stage_run.admitted` (checks run that uses it) |
| `integrations` | all except deploy columns | integrate adapter result → core/task | `stage_run.succeeded` (integrate), `integration.landed`, `integration.partial` |
| `integrations` | `deployed_revision`, `deploy_stage_run_id`, `verified_stage_run_id` | core/task | `stage_run.succeeded` (deploy, verify) |
| `gates`, `gate_options` | opening columns | core/task | `gate.opened` |
| `gates` | `deadline` (reminder), answer columns, `state`, `closed_at` | core/task | `gate.reminded`, `gate.resolved`, `gate.cancelled` |
| `switches` | all | tracker (operator) → engine; core/queue (expiry) | `switch.set`, `switch.cleared`, `switch.expired` |
| `timers` | rows | core/* (any transition that sets a deadline: gate deadline, retry backoff, micro deadline, switch expiry, schedules) | the event of that transition |
| `timers` | `state`, `fired_event_id` | engine timer scanner | `timer.fired` |
| `alerts` | all | engine health checks, core/queue (switch expiry) | `alert.raised`, `alert.cleared` |
| `artifacts` | all | adapter results → engine | `artifact.recorded` |
| `self_deploys` | all | core/task (faro's own deploy stage) + self-deploy procedure | `self_deploy.requested`, `.started`, `.verified`, `.rolled_back` |

Events without a state table (the log is their only store): `notification.sent`, `notification.failed`,
`gc.completed`, `gc.failed`, `backup.completed`, `backup.failed`, `event.rejected`, `hostres_lease.yield_requested`
(its effect is a `stage_run.stop_requested`).

## JSON columns
| column | schema |
|---|---|
| `events.payload_json` | `faro/event.v1#/$defs/payload/<kind>` |
| `outbox.payload_json` | `faro/command.v1#/$defs/payload/<kind>` |
| `work_types.declaration_json` | `faro/work-type.v1` |
| `stage_runs.result_json` | the `$id` in `stage_runs.result_schema` |
| `gates.context_json` | `faro/gate.v1#/$defs/context` |
| `switches.overlay_json` | `faro/switch.v1#/$defs/value/properties/overlay` |
| `tasks.micro_input_json` | the caller's registered input schema for `tasks.micro_contract` |

## Notes
- **Waits are not stored.** They are computed from the queue snapshot (`db/queries/queue.sql`) at read time. For the
  `wait_time` insight (FR-73), `task.claimed` and `stage_run.admitted` carry `waited_s` and the typed
  `last_wait_kinds`; nothing stores wait text.
- **The red-tree fact (FR-51) has one table**, `checks`: `(repo, tree, step)` is red iff a red row exists and no
  unconsumed `rerun_grants` row is newer (query `RedTree`).
- **Landed is final (FR-61):** a partial unique index allows one `landed` integration per `(task, repo)`.
- **Slots are not rows.** Global and per-repo agent slots are the running tasks; account concurrency is the active
  stage runs per account. Only the repo integration lease has a row (it carries a fencing token).
- **Invariants as CHECKs:** terminal state ⇔ `closed_at` and `outcome_code`; `failed` ⇔ `failure_class`; `stopped` ⇔
  `stop_reason`; `succeeded` ⇔ result + routing key; steer only from dima/randy; approval default `reject` and only
  dima; `apply_default` only with a stop/wait default (Q3); one open gate per task; one active switch per scope.
- Booleans are `INTEGER` 0/1 with a `CHECK`; tables are `STRICT`.
- `*_event_id` foreign keys are `DEFERRABLE INITIALLY DEFERRED`: state rows and their event are written in one transaction.
