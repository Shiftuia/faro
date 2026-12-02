---
name: store-and-migrations
description: Use when changing the SQLite schema, a migration, a query or the sqlc bindings, the store package, timestamp or cost storage, startup integrity checks, or the schema fingerprint that refuses databases from another build.
---
# Store, migrations and the schema fingerprint

The rules are in `docs/SPEC.md` ("SQLite store and ownership", "Upgrades", INV-7, INV-8, INV-10, INV-23) and ADR 0028.

## Files
- `db/migrations/0001_init.sql`: the first migration (10 `STRICT` tables). `db/` embeds the migrations.
- `db/queries/queue.sql`, `db/queries/read_api.sql`, `db/queries/write.sql`: named sqlc queries. `sqlc.yaml` generates `store/internal/sqlcgen`.
- `store/migrate.go` (`MigrateUp`, `MigrateDown`, fingerprint), `store/startup.go` (`CheckStartup`), `store/tx.go` (`WriteTx`, `ReadTx`), `store/timestamp.go` (`CanonicalTS`), `store/queries.go` and `store/writes.go` (wrappers that canonicalise every timestamp parameter).

## The fingerprint (INV-23)
- `MigrateUp` on an empty database runs goose and then stamps `PRAGMA user_version` with a hash of every embedded migration's name and bytes. On a non-empty database it only checks the stamp. Goose may run or stamp only when the ledger is absent or holds exactly one applied version-0 row; any other ledger is refused. Before opening, every non-empty database is classified on a private copy (main file plus WAL), so recovery and sidecars never touch the original; the copy is scheduled for deletion. `CheckStartup` checks it again inside the startup snapshot, before any recovery write.
- Consequence: **any byte change to a migration file, comments included, refuses every database created before it.** Never edit an applied migration: a schema change is a new numbered forward migration (ADR 0028). `0001_init.sql` comments still cite retired document sections; they stay (Known defects in `docs/status.md`).
- Not built yet: applying forward migrations to an existing database at startup. Today the binary still refuses any database whose fingerprint differs.

## Column ownership
Each column group has exactly one writer (NFR-3).

| Table | Column group | Owner | Changed by |
|---|---|---|---|
| `events` | all (`seq` AUTOINCREMENT) | engine | every input and derived event |
| `outbox` | row insert | `Apply` or `notify.For` | the causing input |
| `outbox` | `state`, `attempts`, `dispatched_at`, `done_at`, `result_event_id`, `cancelled_by_event` | engine | `RequeueDispatchedCommands` at startup, `ClaimCommandAttempt` before IO, `command.finished`, `CloseRunCommands` on `stage_run.ended` |
| `work_types` | all | engine on config load | `config.applied` |
| `tasks` | identity, `submit_sha256`, `spec_json`, `title`, class, tier, role, `primary_repo`, `created_at`, `parent_task_id`, `rerun_of_task_id` | `core/task` | `task.submitted` |
| `tasks` | `state`, `pending_intent`, `outcome_*`, `current_stage`, `enqueued_at`, `enqueue_seq`, `updated_at`, `closed_at` | `core/task` | `task.claimed`, `task.cancelled`, `stage_run.ended`, `gate.answered` |
| `stage_runs` | identity (`task_id`, `stage`, `kind`, `attempt`, `created_seq`, `resumed_from`, `retry_after`) | `core/task` | inputs deriving `stage_run.created` (the ladder retry in the failure transaction) |
| `stage_runs` | routing (`resolved_*`, `account_id`, `route_source`, `role`, `repo_lease_*`) | `core/task` | `stage_run.admitted` (fencing token = envelope `seq`) |
| `stage_runs` | preparation (`unit`, `run_dir`, `workspace_path`, `temp_dir`, `pid`, `pid_start_time`, `boot_id`, `session_id`, `cli_version*`, `prompt_sha256`, `agent_skills_commit`, `started_at`) | `core/task` | `stage_run.started` (from `start_job` or `stop_job`) |
| `stage_runs` | reference and request intent (`broker_ref`, `broker_pending`) | engine, for itself and adapters | marked before a port request; an adapter's intent is bound, moved or cleared while the run has no observation; `stage_run.started` and observations record the reference; a refused request is marked settled |
| `stage_runs` | observation (`broker_status`, `broker_reason`, `broker_generation`, `broker_version`, `broker_settled`, `broker_waited_ms`, `broker_usage`) | `core/task`, fenced by the engine against `broker_cursor.history_gen` | `stage_run.capacity_observed` through `UpdateStageRunCapacity` |
| `stage_runs` | end (`state`, `failure_*`, `stop_cause`, `ended_at`, `running_s`, `session_id`, `transcript_*`, `result_*`, `routing_key`, `tree_sha`) | `core/task` | `stage_run.ended`, `task.cancelled`, `stage_run.capacity_observed` |
| `invocations` | all | `core/task` | `stage_run.ended` (`invocations[]`) |
| `gates` | all (`allowed_actors_json` from config at opening) | `core/task` | `gate.opened`, `gate.answered`, `task.cancelled` |
| `switches` | all | `core/ops` | `switch.set` (operator, or `expired` naming `expires_set_seq`) |
| `alerts` | all | `core/ops` | `alert.raised`, `alert.cleared` (health checker; adapters for the broker kinds) |
| `broker_cursor` | `instance_id`, `seq`, `history_gen`, `rescan_needed`, `updated_at` | engine | `InitBrokerCursor`, fenced `RebindBrokerInstance` + `AdvanceBrokerCursor` (every advance runs both), fenced `ResetBrokerHistory`, `MarkBrokerRescanComplete` |

## Changing the schema
- Contracts first (`contracts/`), then DDL, then queries, then logic, in one step that owns them (ADR 0013).
- Every enum column has `CHECK (col IN (...))` with an `-- enum: <schema def>` marker; tests compare it with the contract enum. No `LIKE`, `GLOB` or regex (INV-2).
- Timestamp columns use the 30-character check; cost columns stay `TEXT`.
- `*_event_id` foreign keys are `DEFERRABLE INITIALLY DEFERRED` to `events.id`.
- `OpenLeases` and the partial index `stage_runs_open_lease` must keep the same predicate.

## Changing a query
- Edit `db/queries/*.sql`, then run `sqlc generate` (sqlc v1.31.1, `sqlc.yaml`). Keep query comments ASCII-only in `queue.sql`, qualify columns where sqlc would otherwise mis-infer, and cast where it would emit `interface{}`. sqlc copies each `-- ` comment line into the generated Go as `// `, so the comment rules of `AGENTS.md` apply to query comments too. Never edit `store/internal/sqlcgen` by hand: if sqlc cannot run in your environment, stop and report it in the step result's `questions`.
- Add a `store` wrapper for every new query; every timestamp parameter goes through `CanonicalTS` (a test follows the calls). Keep the generated handle private.
- A timestamp-comparing query is one of the nine named in the spec; adding one means adding it to the codec tests.

## Startup integrity
`CheckStartup` refuses, naming every conflicting task and active run: another schema, unconfigured roles or repos, specs without `repos`, unresolvable pinned execute roles, active execute runs with a missing or incompatible role, missing or disabled pinned accounts, non-waiting execute runs without an account, corrupt backoff retries.

## Tests
`acceptance/step5/` (goose round trip, bindings, `ReadTx` snapshot, timestamp codec, startup checks), `acceptance/h2/` (SQL shapes and indexes), `acceptance/step1/ddl_test.go` (DDL markers, queries compile), `acceptance/step7/` (fingerprint at goose version 1, the `pre-7e` fixture under `acceptance/step7/testdata/pre-7e`).
