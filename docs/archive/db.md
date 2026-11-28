> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3.

# faro DB: tables, owners, events

Schema: [`db/migrations/0001_init.sql`](../db/migrations/0001_init.sql) (goose; Ф3 only; each later phase writes its own migration when it starts). Queries: [`db/queries/`](../db/queries/) (sqlc).
SQLite WAL; the `engine` is the only writer (ADR-0001 §3, NFR-9). Each column group has exactly **one owner**: the aggregate whose `Apply` decides it, or the engine for log mechanics. The engine persists the owner's decision in the transaction of the input that caused it. `core/queue` proposes decisions and owns nothing. No key-value table; JSON columns hold whole schema-validated documents.

## Tables (10)
`events`, `outbox`, `work_types`, `tasks`, `stage_runs`, `invocations`, `gates`, `switches`, `alerts`, `hostres_cursor`.

Not tables: config (repos, accounts, roles) is held in memory and recorded by `config.applied`; agent slots, account concurrency and the vault repo lease are computed from active `stage_runs` (the repo lease is two columns plus a partial unique index); deadlines are columns on their owners; artifacts are fixed run-dir files whose hashes sit on `invocations` and `stage_runs`; workspaces are `stage_runs.workspace_path`.

## Owner table
| table | column group | owner | inputs that change it |
|---|---|---|---|
| `events` | all | engine (append; `seq` assigned here) | every input and derived event |
| `outbox` | row insert | the aggregate whose `Apply` returned the command, or `notify.For` | the causing input |
| `outbox` | `state`, `attempts`, `dispatched_at`, `done_at`, `result_event_id`, `cancelled_by_event` | engine | each attempt claimed before IO (`ClaimCommandAttempt`; a start_job only while its run is starting or running and has no stop_job, V-10); `command.finished`; `stage_run.ended` closes every open row of its run (`CloseRunCommands`, G-1) |
| `work_types` | all | engine on config load | `config.applied` |
| `tasks` | identity, `submit_sha256`, `spec_json`, `title`, class, tier, role, `primary_repo`, `created_at` | core/task | `task.submitted` |
| `tasks` | `state`, `pending_intent`, `outcome_*`, `current_stage`, `enqueued_at`, `enqueue_seq`, `updated_at`, `closed_at` | core/task | `task.claimed/cancelled`, `stage_run.ended`, `gate.answered` (→ `task.state_changed`) |
| `stage_runs` | identity (`task_id`, `stage`, `kind`, `attempt`, `created_seq`, `resumed_from`, `retry_after`) | core/task | inputs that derive `stage_run.created`; a ladder retry in the failure's transaction (G-5) |
| `stage_runs` | routing (`resolved_*`, `account_id`, `route_source`, `role`, `repo_lease_*`) | core/task (applying the admit decision) | `stage_run.admitted`; fencing token = its envelope seq (G-8) |
| `stage_runs` | preparation (`unit`, `run_dir`, `workspace_path`, `temp_dir`, `pid`, `boot_id`, `session_id`, `cli_version*`, `prompt_sha256`, `agent_skills_commit`, `hostres_*`, `started_at`) | core/task (submit intent `hostres_session_id`/`hostres_request_id` persisted through the single writer before first hostres send, D-123) | `stage_run.started` from start_job or stop_job (G-1) |
| `stage_runs` | end (`state`, `failure_*`, `stop_cause`, `ended_at`, `running_s`, `transcript_*`, `result_*`, `routing_key`, `tree_sha`) | core/task | `stage_run.ended`; stops from `task.cancelled` and `stage_run.lease_observed`; a waiting run is stopped by `task.cancelled` directly |
| `stage_runs` | `lease_json`, `lease_gen`, `lease_rev` (plus `hostres_lease_id`/`hostres_session_id` on pre-`started` first observation) | core/task | `stage_run.lease_observed`, fenced by `hostres_cursor.history_gen` and persisted atomically via `UpdateStageRunLease` (preserving terminal views on terminal runs, R-9c; `OpenLeases` excludes `'unknown'` and terminal states, D-115, D-123) |
| `invocations` | all (`cost_usd` exact `TEXT` decimal, D-116) | core/task | `stage_run.ended` (`invocations[]`) |
| `gates` | all | core/task | `gate.opened` from a result or the ladder; `gate.answered` (human or the deadline decision) and `task.cancelled` (→ `gate.closed`) |
| `switches` | all | core/ops | `switch.set` (operator, or the expiry decision): new row, the previous active row gets `superseded_at`; an expiry applies only if the row it names (`expires_set_seq`) is still active and due (V-7) |
| `alerts` | all | core/ops | `alert.raised`, `alert.cleared` (health checker only, G-13) |
| `hostres_cursor` | all (`instance_id`, `seq`, `history_gen`, `rescan_needed`) | engine (log mechanics) | generation- and `rescan_needed`-fenced `AdvanceHostresCursor` on each `hostres.event_imported` and info event; on detected history loss, fenced `ResetHostresHistory` sets `seq = 0`, `history_gen + 1`, `rescan_needed = 1`, cleared only by `MarkHostresRescanComplete` after baseline rescan commits (G-13, V-5, D-115) |

Events without a state table: `event.rejected`, `command.finished` (also on `outbox`), `hostres.event_imported` (only the cursor).

## JSON columns
| column | schema |
|---|---|
| `events.payload_json` | `faro/event.v1#/$defs/payload/<kind with dots as underscores>` |
| `outbox.payload_json` | `faro/command.v1#/$defs/payload/<kind>` |
| `work_types.declaration_json` | `faro/work-type.v1` |
| `tasks.spec_json`, `tasks.outcome_json` | `faro/task-spec.v1`, `faro/common.v1#/$defs/outcome` |
| `stage_runs.lease_json` | `faro/common.v1#/$defs/hostres_lease` (projection, ADR-0001 §9) |
| `stage_runs.result_json` | the `$id` in `stage_runs.result_schema` |
| `gates.options_json`, `gates.context_json` | `faro/gate.v1#/properties/options`, `#/$defs/context` |

## Notes
- **Ids and order.** Ids are UUIDv7 text (36 chars), from the engine's `IDSource`. `events.seq` and `outbox.seq` are `INTEGER PRIMARY KEY AUTOINCREMENT`; `tasks.seq`, `tasks.enqueue_seq`, `stage_runs.created_seq` and repo-lease fencing tokens are event seqs. Every ORDER BY uses seq.
- **No string patterns.** No LIKE, GLOB or regex in CHECKs (NFR-19): every timestamp column enforces canonical 30-char UTC (`2006-01-02T15:04:05.000000000Z`, `length = 30`, `substr` checks on `T`, `.`, `Z`, D-116); paths use `substr`/`instr`.
- **Waits are not stored.** Live reasons are computed from one `store.ReadTx` snapshot by `core/queue.Evaluate` at read time (with live `hostres_wait` attached only when `(lease_id, history_gen)` matches, D-114, D-121); the claim and admit decisions carry `waited_s` and the wait split computed from durable rows (pause history, `retry_after`), so nothing depends on how often Schedule ran (G-14).
- **Invariants as CHECKs:** terminal task state ⇔ `closed_at` and outcome; `failed` ⇔ `failure_class`; `stopped` ⇒ `stop_cause = cancel`; `succeeded` ⇔ result + routing key; terminal run ⇔ `ended_at`; `hostres_lease_seq IS NULL OR hostres_lease_id IS NOT NULL`; a gate deadline only with a cancel default (Q3); one open gate per task; one active switch per kind; one active holder per repo lease; one open scheduled `run_maintenance` per kind (`outbox_open_scheduled_maint`); `cancelled` outbox row ⇔ its cancelling event; `not_before` only on `run_maintenance` and `send_notification` (D-118, D-121, D-123).
- **Enums are CHECKs** with `-- enum:` markers; the validator compares them with the schema enums.
- `*_event_id` foreign keys are `DEFERRABLE INITIALLY DEFERRED` (state rows and their event share a transaction); they reference `events.id` (UNIQUE).
