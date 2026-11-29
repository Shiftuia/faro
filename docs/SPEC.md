# Faro specification

The single description of the desired system. Ids `INV-n`, `FR-n`, `NFR-n` and scenario ids (`G-`, `L-`, `R-`, `P-`) are stable: never renumber one or reuse a removed one. Rationale for non-obvious choices is in `docs/decisions/`; domain detail loads on demand from `.agents/skills/`. Phase Ф3 (walking skeleton) is the current phase; later phases design their own contracts and DDL when they start (NFR-23).

## Scope and terms

Faro is the deterministic executor for Dima's AI-agent work (v2 of `shuffler`, which stays frozen). It owns its task store in SQLite, runs typed work items through declared stage graphs on subscription CLIs, and leases host resources from `hostres`, a mandatory broker on Linux.

- **Ф3 exit gate:** 10 real `research` tasks executed end to end (execute → vault delivery to `second-brain`), visible in the read-only HQ tasks panel (built in the HQ repo after step 12), after the integrated kill-matrix rerun (step 14) passes every release-gate and recovery scenario.
- **Non-goals:** multi-tenancy; cloud sandboxes; speculative merge pipelines; a workflow-engine UI or hand-moved board; free or OpenRouter models for real work; preemption and GPU yield; EASY backfill; weighted-random routing; a unified session format before the raw corpus exists; designing a phase's schemas before it starts.

Terms:
- **Task:** a durable work item (`tasks`), created from `task-spec.v1`. States `queued`, `running`, `blocked`, `done`, `cancelled`.
- **Work type:** a JSON declaration (`config/work-types/<name>.json`, schema `work-type.v1`) of stages, edges, workspaces, permissions, resource profiles, intake rules and aliases. Ф3 ships one: `research`.
- **Role:** an agent-skills manifest (`roles/<id>/role.yaml` at the commit recorded in `config.applied`) plus a `[roles.<id>]` config bridge that supplies the permission ceiling, default model and compatible work types.
- **Stage run:** one execution attempt of one stage (`stage_runs`). States `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed`, `stopped`. Task state and run state are separate; waits are typed reasons computed live, never states.
- **Invocation:** one CLI process inside a stage run (`invocations`), the only record of token usage and exact cost.
- **Lease:** a whole-need `hostres` lease taken per stage run.
- **Event:** an append-only `event.v1` record: 14 **input** kinds and 5 **derived** kinds.
- **Gate:** a typed human-in-the-loop stop (`gates`, `gate.v1`: `decision` or `failure`), never inferred from prose.

## Invariants

- **INV-1** The core is pure. `core/` imports no IO, clock, randomness, network, filesystem, exec, DB, `reflect`, `fmt` or `encoding/json`; `contract` is a validator-free leaf with the same bans. Core uses `time` only through UTC-only symbols (`time.UTC`; `Date` and `ParseInLocation` only with `time.UTC`; no `Now`, timers, `Local`, `LoadLocation`, `Unix*` or `Parse`).
- **INV-2** No regular expressions: no `regexp` import in the module (tests and tools included), no `pattern` or `patternProperties` in any schema (vendored included), no regex-valued lint exclusion, no `LIKE`, `GLOB` or `REGEXP` in SQL. An exception needs Dima's approval in an ADR.
- **INV-3** Fail closed. An unknown enum value (nested ones included), config key, CLI shape or corrupt loaded state stops that decision with an error and never takes a default; a pure aggregate returns exactly `(Output{}, err)`.
- **INV-4** Inbound bytes are decoded strictly: exactly one JSON object, no unknown member at any depth (a stage result body is open in its envelope and is checked against the result schema it names; `roles` map keys are data), member names case-sensitive, no duplicate member, valid UTF-8 without lone surrogates, number literals of at most 32 bytes, at most 1 MiB (a limit can only be lowered), and error messages of at most 256 bytes.
- **INV-5** Contracts have one source, the JSON Schemas in `contracts/`. Go models, the decoder registry, the gate-kind table, the resource profiles, the research constraints and the agent wire copy are generated and committed; a stale or untracked generated file fails `make check`.
- **INV-6** UUIDv7 identifies; it is generated outside the pure core and orders nothing. The writer's `seq` orders events, outbox rows, queues, cursors and fencing tokens. The k-th id derived while applying an input comes from the input's id and one cursor shared by every aggregate and `notify.For`, so a replay is byte-identical.
- **INV-7** All timestamps are UTC from the injected clock. SQLite stores and compares them only in the fixed 30-character form `2006-01-02T15:04:05.000000000Z`, through `store.CanonicalTS`.
- **INV-8** Every schema `number` is an exact `contract.Decimal`; `invocations.cost_usd` is nullable `TEXT`, never `REAL`, and is summed in Go.
- **INV-9** Only the engine writes the database. Each input, with its derived events, state rows and outbox rows, commits in one `BEGIN IMMEDIATE` transaction. Each scheduling decision samples `now`, reads a fresh snapshot, evaluates and applies inside its own transaction; nothing is carried across transactions.
- **INV-10** A read that decides or reports (startup checks, `/v1` reads, waits) runs on one `store.ReadTx` snapshot.
- **INV-11** One `(actor, idempotency_key)` namespace spans the four write endpoints. A replay is resolved before current admission rules; it returns the original outcome (success or mapped error) and a different request under the same key is `409 idempotency_conflict`. A fresh intake rejected before persisting stores nothing and leaves its key unused.
- **INV-12** A recorded cancel wins at the task boundary: when a run with `stop_cause = cancel` or `pending_intent = cancel` ends, its result or failure is stored and the task becomes `cancelled` with no successor, retry or gate.
- **INV-13** A stage's attempts are contiguous `1..N`. A ladder retry is created in the transaction of the failure. A `limit` or `transient` retry, and any run with `resumed_from`, keeps its predecessor's route `(cli, model, effort, account_id)`.
- **INV-14** Nothing is preempted. `pause` blocks new claims only; a waiting run of a running task is still admitted (FR-76). Lowering `agent_slots` blocks new claims and agent admissions while current holders drain (FR-23).
- **INV-15** At most one gate is open per task. Option semantics come only from the generated `x-faro-gate-kinds` table. Only a stopping (`cancel`) default that needs no human-supplied field applies by itself at a deadline.
- **INV-16** Side effects follow intent, probe, one event: the durable intent precedes the act, an ambiguous outcome is probed, and one event records the result. Discord notifications are the only exception: at least once, no probe, each attempt recorded by `command.finished`.
- **INV-17** Outbox commands run only after a claim through the writer. Startup requeues `dispatched` rows to `pending` keeping `attempts`; dispatch selects and claims `pending` rows only; a `start_job` claim re-checks that its run is `starting` or `running` and has no `stop_job`; `stop_job` never waits behind its run's `start_job`; `stage_run.ended` closes every open command of its run.
- **INV-18** A report from a superseded attempt is `event.rejected(stale_attempt)` and changes no state row (the report and its rejection are appended to the event log); a report that does not match its command, or names an unclaimed attempt, writes nothing.
- **INV-19** The hostres submit intent `(hostres_session_id, hostres_request_id)` is committed before the first submit. It is replayed in the current session, looked up by request after that session ends, and resubmitted in a newer session only after a confirmed `404 unknown_lease` in the current history.
- **INV-20** Only a confirmed, current answer decides: a reply with the status the contract gives it and a decoded body, asked in the current history generation, and still valid when applied.
- **INV-21** A hostres history rollback loses every lease and intent of the old history in one transaction and abandons every session; no old session, lease or request id is used again, and the reset cancels every admitted request that carries an old secret before it commits.
- **INV-22** Lease views are ordered by `(history_gen, rev)`, and a terminal run keeps its terminal view. A hostres event only triggers a `GET` of the view. The event cursor is `(instance_id, seq)` and imports are deduplicated by `(host_id, event_id)`.
- **INV-23** Until the first real deployment only a database created with the embedded schema starts: a missing or different schema fingerprint is refused before any recovery write.

## Design

### Components and boundaries
One Go module and one static binary (`faro serve|task|worker|admin`) over SQLite WAL (`modernc.org/sqlite`), sqlc, goose, generated contract types, `go-systemd` D-Bus, `log/slog` and `testing/synctest`. `go-arch-lint` (`.go-arch-lint.yml`) enforces the package edges; depguard and forbidigo enforce INV-1 and INV-2.

- `contract` imports only hostres `contractv1/types` (closure `{contract, contractv1/types, contractv1/enum}`, no standard library). Hostres `contractv1` (its decoders) is imported only by `contract/decode` and `leases`, which decodes broker replies with it.
- Pure packages: `core/task` (task, runs, gates), `core/ops` (switches, alerts, maintenance), `core/queue` (`Evaluate`), `core/graph` (stage graphs), `notify` (`For`). They import `contract` and lower `core/*` only.
- Only `engine` writes through `store`, including submit intents on behalf of `worker` and `leases`. `leases` reaches the database only through its `State` port, which `engine` satisfies; the port's row types live in `contract`, so neither package imports the other.
- `api` imports `engine` (submit), `worktype` and `contract/decode` (validation and intake hash), `store` (reads) and `core/queue` (read waits). `dispatch` imports `store` (outbox API), `worker` and `notifyout`, and submits results through an engine callback.
- `worker` alone composes its adapters (`runner`, `workspace`, `roles`, `leases`, `vault`); adapters never import `core/*`, `engine` or one another. Nothing imports `cmd/faro`.
- Planned edges (packages not built yet): `runner` uses `clock` and `sysexec`; `workspace` and `vault` use `gitx` and `clock`; `health` reads through `store` and `leases`; `notifyout` imports only `contract`; `gitx`, `sysexec` and `clock` import only the standard library, and every subprocess or network call they make takes its timeout from config.

### Events and the pure core
```go
func task.Apply(s State, in Input, env Env, ids IDSource) (Output, error) // core/task
func ops.Apply(s State, in task.Input, matched *contract.CommandPayloadRunMaintenance, cfg contract.Config, ids task.IDSource) (Output, error) // core/ops
func queue.Evaluate(s Snapshot) (*Decision, WaitMap, error) // core/queue
func notify.For(in contract.EventRecord, derived []contract.EventRecord, target string, nextID func() contract.UUID) []contract.CommandRecord
```
`Output` carries the new state, the derived events, the commands and (in `core/task`) `CloseRun`, the directive that the run's open outbox commands close, which the engine persists through `CloseRunCommands`; a refused input returns the state unchanged with one `event.rejected`, an error returns exactly `Output{}`.
- **Input kinds (14), by origin:** API writes `task.submitted`, `task.cancelled`, `gate.answered`, `switch.set`; scheduler decisions `task.claimed`, `stage_run.admitted`, and deadline `gate.answered`/`switch.set` by `system`; worker and dispatch `stage_run.started`, `stage_run.ended`, `command.finished`; leases `stage_run.lease_observed`; engine `config.applied`, `alert.raised`, `alert.cleared`, `hostres.event_imported`. **Derived kinds (5)**, produced only by `Apply`: `task.state_changed`, `stage_run.created`, `gate.opened`, `gate.closed`, `event.rejected`. `x-faro-origin` marks each.
- **Derived ids:** the engine gives each input a fresh UUIDv7; the k-th derived id is a UUIDv7 with the input's `ts` in Unix milliseconds and the first 74 bits of `sha256(input_id_bytes || uint64_be(k))`, with one cursor `k` shared by every aggregate that applies the input and then `notify.For`.
- **Fencing:** a repo-lease fencing token is the admitting event's envelope `seq`, never a payload field.
- **New stage kinds:** a declaration built from existing kinds needs only its file. A new kind adds an enum value (`exhaustive` checks every switch) and a `StageAdapter` in `worker` (a sketch until step 8 builds `worker`):
```go
type StageAdapter interface {
    Kind() contract.StageKind
    ValidateDecl(contract.StageDecl) error
    Prepare(ctx context.Context, j contract.Job) (Prepared, error)
    Collect(ctx context.Context, p Prepared) (contract.StageResult, error)
}
```

### Contracts, codegen and strict decoding
JSON Schema draft 2020-12, Ф3 only: 15 faro schema files, `contracts/api.v1.yaml`, and the vendored `hostres.v1`. No `next/` directory or other later-phase overlay exists. `$id` is `faro/<name>.v1` in `<name>.v1.json`; a document's `schema` member is `faro.<name>.v1` (API responses `faro.api.v1.<name>`); cross-file `$ref`s use the file name. Examples are `contracts/examples/<name>.json` as `{schema, valid, why?, instance}`, and every `*.invalid.json` must be rejected.

- **Two profiles.** The full profile uses draft 2020-12 with `if/then` per event, command and gate kind; unions are tagged nullable objects (`job.spec {type, agent, deliver}`, edge `to {stage, gate, end}`, `stage_run.ended {state, result, failure}`), never `oneOf`. The agent-facing profile (`x-faro-agent-facing: true`; Ф3 `result.research.v1`) is the intersection of the Claude and OpenAI structured-output subsets: root `type: object`, `additionalProperties: false`, every property required with `["T", "null"]` for optionals, no `oneOf`/`allOf`/`not`/`if`/`dependent*`, no length or numeric bounds, `minItems` only 0 or 1, local non-recursive `$ref`, scalar `enum` only, at most 16 union fields and nesting 10. Faro-produced results (`delivery.v1`) are never output schemas. Every result is revalidated with the full schema anyway.
- **One constraint table.** `internal/contractgen/agent_constraints.go` holds the bounds of agent-supplied fields of `result.research.v1` (question 1..4000 runes, option id 1..64, option label 1..200). The full schema's length keywords are cross-checked against it (unbacked length keywords are refused), and `make contracts` generates from it both `core/task/research_constraints_gen.go` (result and gate-question validation, option-id uniqueness, default membership) and the stripped `contracts/wire/result.research.v1.json` descriptions stating the same limits.
- **Codegen** (`internal/contractgen`, `go-jsonschema` v0.24.1 as a `tool` directive): parses schemas with `UseNumber()`, rejects duplicate members (Unicode escapes included), checks fixed gate option enum order against `x-faro-gate-kinds` document order, unwraps required-nullable `anyOf: [T, null]` into pointers, maps every `"type": "number"` to `contract.Decimal` and hostres `$id`s to `contractv1/types` (`LeaseRequest`, `UsageSummary`), and generates `contract/types_gen.go`, `contract/gate_kinds_gen.go`, `contract/resource_profiles_gen.go`, `contract/decode/registry_gen.go` (52-key kind-to-payload registry), `core/task/research_constraints_gen.go` and `contracts/wire/result.research.v1.json`. `make -s contracts` prints nothing and reproduces every output from tracked files.
- **Strict decode** (`contract/decode`): `jsonschema/v6` compiled once at `init()` from the schemas exactly as on disk (`decode.SchemaDocuments()`), with `AssertFormat()` and a refusing `UseRegexpEngine`; one validated `UseNumber` token tree; schema defaults applied before typed population; signed zero canonicalised to `0`; input excerpts capped at 64 bytes; and the lexicographically smallest `(instance path, keyword)` error reported, whatever the map order.
- **Formats, without regex:** `uuidv7` for identity ids (`uuid` only for the kernel `boot_id`, CLI session ids and hostres request ids), `date-time` with uppercase `T`, trailing `Z`, years `0001..9999` and 0..9 fractional digits, `hostname`, RFC 3986 `uri`, and `faro-endpoint` (`unix:///abs/path` or `http://host:port`, declared on disk in `common.v1`). Other syntactic rules (hex SHAs, absolute paths) are Go checks listed in `x-faro-semantic-rules`.
- **Versioning.** Within `v1` only additive changes: a new optional input field (its reader ships before any writer sends it), a new response field, a new `$def`. An unknown input field is an error. A new enum value lands in one commit with the generated types, the migration that widens its `CHECK`, and every switch. Removing, retyping or tightening is a new major served next to `v1`.
- **Hostres pin.** `contracts/hostres/v1/` is vendored byte for byte at tag `v0.6.0` = `397845db22b7d20b1702f0225838380ba3aa39a5` (`contracts/hostres/PIN.json`; `go.mod` requires the tag; re-vendoring is a copy plus a new pin in one commit). Sent: `common.v1` `hostres_lease_request` is the pinned `lease-request` narrowed to class `work`, GPU `none|exclusive` and a required explicit `wait_timeout_s: null`. Received: only the projections `hostres_lease` (a lease view: state, end reason, confirmed, waits, usage, and the broker `instance_id` read from `/v1/health` just before the view), `hostres_wait` (read live) and `hostres_event_ref`; unknown fields are dropped, unknown daemon-sent enum values become `unknown`, and unknown `wait_ms_by_reason` keys are summed into `unknown`. Release receipts are acted on, never stored. Offline tests check the pin's sha256 values and byte parity with the pinned module; `TestHostresCheckoutDrift` compares a local hostres checkout (pinned drift fails, unrelated HEAD drift skips with a printed `DRIFT` line).

### SQLite store and ownership
WAL mode, `STRICT` tables, foreign keys on; `faro serve` holds an exclusive lock file so a second writer fails to start. Schema `db/migrations/0001_init.sql`: 10 tables, one goose migration for Ф3. `store.MigrateUp` creates the schema only in an empty database and stamps `PRAGMA user_version` with a fingerprint of the embedded migrations (a hash of each migration's name and bytes); `store.MigrateUp` and `store.CheckStartup` refuse any other database before recovery writes (ADR 0009). Queries: `db/queries/queue.sql` (20), `db/queries/read_api.sql` (18), `db/queries/write.sql` (26), 64 in all, bound by sqlc into `store/internal/sqlcgen` and wrapped by `store`, which keeps the generated handle private.

Not tables: config (repos, accounts, roles) lives in memory and is recorded by `config.applied`; agent slots, account concurrency and the vault repo lease derive from active `stage_runs` (the repo lease is two columns plus partial unique index `stage_runs_repo_lease`); deadlines live on their owners; a workspace is `stage_runs.workspace_path`.

| Table | Column group | Owner | Changed by |
|---|---|---|---|
| `events` | all (`seq` AUTOINCREMENT) | engine | every input and derived event |
| `outbox` | row insert | `Apply` or `notify.For` | the causing input |
| `outbox` | `state`, `attempts`, `dispatched_at`, `done_at`, `result_event_id`, `cancelled_by_event` | engine | `RequeueDispatchedCommands` at startup, `ClaimCommandAttempt` before IO, `command.finished`, `CloseRunCommands` on `stage_run.ended` |
| `work_types` | all | engine on config load | `config.applied` |
| `tasks` | identity, `submit_sha256`, `spec_json`, `title`, class, tier, role, `primary_repo`, `created_at` | `core/task` | `task.submitted` |
| `tasks` | `state`, `pending_intent`, `outcome_*`, `current_stage`, `enqueued_at`, `enqueue_seq`, `updated_at`, `closed_at` | `core/task` | `task.claimed`, `task.cancelled`, `stage_run.ended`, `gate.answered` |
| `stage_runs` | identity (`task_id`, `stage`, `kind`, `attempt`, `created_seq`, `resumed_from`, `retry_after`) | `core/task` | inputs deriving `stage_run.created` (the ladder retry in the failure transaction) |
| `stage_runs` | routing (`resolved_*`, `account_id`, `route_source`, `role`, `repo_lease_*`) | `core/task` | `stage_run.admitted` (fencing token = envelope `seq`) |
| `stage_runs` | preparation (`unit`, `run_dir`, `workspace_path`, `temp_dir`, `pid`, `pid_start_time`, `boot_id`, `session_id`, `cli_version*`, `prompt_sha256`, `agent_skills_commit`, `started_at`) | `core/task` | `stage_run.started` (from `start_job` or `stop_job`) |
| `stage_runs` | submit intent (`hostres_session_id`, `hostres_request_id` while `hostres_lease_id IS NULL`) | engine, for `worker` and `leases`, outside the event log | persisted before the first `POST /v1/leases`, moved to a new session on a confirmed `404` start retry, cleared on a confirmed `404` stop or by a history reset |
| `stage_runs` | lease identity (`hostres_lease_id`, `hostres_lease_seq`, `hostres_slice`, final session and request ids) | `core/task` | `stage_run.started` records the full ref; an earlier `stage_run.lease_observed` may set `(hostres_lease_id, hostres_session_id)` first, and `hostres_lease_seq` stays NULL until `started`, which must then match |
| `stage_runs` | view projection (`lease_json`, `lease_gen`, `lease_rev`) | `core/task`, fenced by the engine against `hostres_cursor.history_gen` | `stage_run.lease_observed` through `UpdateStageRunLease` |
| `stage_runs` | end (`state`, `failure_*`, `stop_cause`, `ended_at`, `running_s`, `transcript_*`, `result_*`, `routing_key`, `tree_sha`) | `core/task` | `stage_run.ended`, `task.cancelled`, `stage_run.lease_observed` |
| `invocations` | all | `core/task` | `stage_run.ended` (`invocations[]`) |
| `gates` | all | `core/task` | `gate.opened`, `gate.answered`, `task.cancelled` |
| `switches` | all | `core/ops` | `switch.set` (operator, or `expired` naming `expires_set_seq`) |
| `alerts` | all | `core/ops` | `alert.raised`, `alert.cleared` (health checker; `leases` for the hostres kinds) |
| `hostres_cursor` | `instance_id`, `seq`, `history_gen`, `rescan_needed`, `updated_at` | engine | `InitHostresCursor`, fenced `RebindHostresInstance` + `AdvanceHostresCursor` (every advance runs both), fenced `ResetHostresHistory`, `MarkHostresRescanComplete` |

- Every `*_event_id` foreign key is `DEFERRABLE INITIALLY DEFERRED` to `events.id`. Every enum column has a `CHECK` with an `-- enum:` marker that Go tests compare with `contracts/`.
- **Timestamps:** all 22 timestamp columns check `length(c) = 30 AND substr(c, 11, 1) = 'T' AND substr(c, 20, 1) = '.' AND substr(c, 30, 1) = 'Z'`, because mixed-width RFC 3339 strings compare wrongly as text (`'.'` < `'Z'`: a deadline at `t + 1 ns` is missed and `.5Z` differs from `.50Z`). `store.CanonicalTS` is the only codec for stored values and query parameters, including the nine timestamp-comparing queries `SwitchRows`, `NextDeadline`, `DispatchableCommands`, `HealthCounts`, `LastMaintenance`, `InsightCost`, `InsightRunTimes`, `InsightWaits`, `InsightFailureRate`.
- **Costs:** `invocations.cost_usd` checks `cost_usd IS NULL OR (length(cost_usd) BETWEEN 1 AND 32 AND substr(cost_usd, 1, 1) <> '-')`. SQLite runs no `SUM(cost_usd)`: `TaskTotals` (`stage_runs LEFT JOIN invocations`, so a run without invocations keeps its `running_s`) and `InsightCost` return raw strings that Go sums exactly (`all NULL → null`).
- **Maintenance:** `outbox.not_before` applies to `run_maintenance` and `send_notification`. `core/ops` anchors `not_before = command.finished.ts + gc_every_s|backup_every_s` on every `command.finished` of a `trigger = 'schedule'` row, `ok` true or false; `operator` and `pre_migration` runs never seed the chain. `OpenMaintenance` filters `trigger = 'schedule'`, and partial unique index `outbox_open_scheduled_maint` allows one open scheduled row per kind.

### Write path and scheduler
- **One input, one transaction**, in this order: (1) syntax and schema validation (`422`, consumes no key); (2) inside `BEGIN IMMEDIATE`, `EventByIdempotencyKey(actor_kind, actor_id, idempotency_key)` (returning the event and, through a `LEFT JOIN`, any derived `event.rejected`) for all four write endpoints, before admission rules (`reject_if_paused`) or replay selection: another endpoint's key is `409 idempotency_conflict`, a matched request replays its original outcome; (3) a fresh intake checks aliases, declaration rules, roles and `reject_if_paused` in the transaction, and a failure stores nothing; a fresh non-intake domain rejection commits the input (keeping its key) and the derived `event.rejected` (`causation_id` = input id); an unknown input kind appends only `event.rejected {rejected_kind, schema_invalid}`; (4) append the input (the writer assigns `seq`), run `Apply`, write state rows, append derived events, insert the `Apply` and `notify.For` outbox rows, commit. One lookup serves all four because separate task and event lookups collided on the unique index `events_actor_idem` when a key was reused across endpoints.
- **Internal inputs:** `Submit` takes `stage_run.started`, `stage_run.ended` and `command.finished`; other kinds arrive with their owning steps. Original strings are checked for UTF-8 before the first marshal: a bad result body is emptied so the run ends `invalid_output` and the text is never stored; bad text elsewhere is `schema_invalid`. A successful maintenance report must name its command's maintenance kind. A rejected input counts in neither `LastMaintenance` nor the task timeline.
- **Scheduler:** the task aggregate sees one task, so global `pause`, `agent_slots` and account concurrency are decided by `Evaluate` in `core/queue`. Each iteration is one `BEGIN IMMEDIATE` transaction: sample `now`, read the snapshot, evaluate, apply one decision. The engine loops until `Evaluate` yields nothing, then reads `NextDeadline(now)` in that idle transaction and sleeps until the earliest deadline strictly after `now`; a commit of a new input wakes it at once. A decision the owning aggregate rejects rolls back and stops `Run` (no spin). The engine runs its own write transactions one at a time, so they never meet `SQLITE_BUSY`; the dispatch claim also samples its clock inside its transaction.
- **Startup**, after the lock and before dispatch or serving: `store.CheckStartup` inside one `store.ReadTx`, then one transaction running `RequeueDispatchedCommands`. `CheckStartup` refuses, naming every conflicting task and active run: a schema other than the embedded one; a non-terminal task whose `role` or any `repos[]` entry is not configured, or whose stored spec lacks a `repos` array; a queued task whose pinned declaration cannot resolve its execute role; an active execute run whose persisted role is missing or incompatible; a non-terminal route-pinned run whose account is missing or `enabled: false`; a non-waiting execute run without an account; a corrupt backoff retry. Delivery runs and unpinned post-gate or fresh retries are exempt from account rules. Config load also requires a bridge listing the work type for every stage-declared role and unique client token digests.
- **Dispatch:** `DispatchableCommands` and `ClaimCommandAttempt` select `state = 'pending'` only; per-run serialization still checks `p.state IN ('pending', 'dispatched')` with `stop_job` exempt. `ClaimCommandAttempt` re-checks `not_before <= now` (a clock rollback cannot claim early), the seen attempt count, and for `start_job` that the run is `starting`/`running` with no `stop_job`. A successful claim hands the command and its new attempt to the adapter. `HealthCounts` counts due `pending` rows only.
- **Waits:** `GET /v1/queue` and `GET /v1/tasks/{id}` read inside one `store.ReadTx` and call the same `Evaluate`. A live `hostres_wait` sample from `leases` is attached only while queued and matching the row's `(hostres_lease_id, history_gen)`, and `lease_gen` when non-null; otherwise `wait.hostres = null`, never built from `lease_json`. `task.claimed` and `stage_run.admitted` record `waited_s` split into `paused_s`, `retry_backoff_s` and `contention_s`, computed at decision time from durable rows (pause history, kept `retry_after`, waiter creation); broker wait per reason comes from the terminal lease view.
- **Deadlines** live on `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after` and `outbox.not_before`; there is no timer table (ADR 0005). An elapsed `retry_after` behind a busy account is never rewritten and never spins.
- **Switch expiry** carries `expires_set_seq` and applies only while that row is active and due; otherwise `event.rejected(invalid_transition)`. An operator replacement earlier than the active switch's creation is `invalid_transition`; one at the same timestamp succeeds.

### Hostres sessions, submit reconciliation and history reset
Faro is a mandatory `work` client on Linux; future macOS workers use Faro's own slots. The hostres requirements Faro relies on are mapped in the leases-and-hostres skill. Two of them shape Faro: the broker's mode comes only from its config, so it never falls back from cgroups to slots by itself (hostres FR-76) and Faro never assumes a mode; and a broker whose contract version has another major than the pin is a contract mismatch, which `/health` reports red.

- **Sessions file** (`sessions_file`, `{current, retiring[], history_gen}`, `0600`, temp + rename + fsync), serialized by one mutex. Faro opens tenant `faro` on the same-UID client socket with `bind_peer=false`, TTL 300 s, heartbeat every TTL/3 (retrying a transient failure with the same credentials), resuming with the stored pair and the returned TTL. On `session_ended`, `current` moves to `retiring[]` and a new `current` opens. A corrupt file fails closed.
- **Reference lifetime.** `Prepare` takes a reference on session `S` and commits `(hostres_session_id = S, hostres_request_id)` before the first `POST /v1/leases`. `stage_run.ended` alone never retires `S` (a `draining` lease may outlive its run). At startup Faro reads every unreconciled intent (`hostres_request_id IS NOT NULL AND hostres_lease_id IS NULL`) and `OpenLeases` before allowing retirement. A retiring `S` is dropped only when no active submit holds it and no `stage_runs` row references it with an unreconciled intent or an open lease. A history reset drops every session at once; the file's `history_gen` makes that survive a crash between the commit and the file write.
- **Confirmed answers (ADR 0007).** An unreadable reply, a missing secret, an alert write or a merely stored grant decides nothing; a refusal can reject a command but proves neither absence nor an ending. One in-process owner serializes `lease.json` writes, hostres alert raises and clears, and the reset; an outage raise whose evidence predates a newer answer about the run, or a reset, is dropped. A grant is handed off only when this process read it in the current history from the current session, with the run re-checked after its outage alert is cleared; the handoff (final check plus `lease.json` write) runs inside one engine writer transaction (`HandOffHostresGrant`), so no cancel, reset or observation commits between them.
- **`reconcileIntent`** (ADR 0006) handles every lost or ambiguous submit reply of one history on live `start_job`, `stop_job` and restart `Recover`, with capped backoff and no retry or time bound:
  1. While `S` is current: resend the stored `POST /v1/leases` with `request_id = start_job.id` and `wait_timeout_s: null` (hostres same-session replay). On `session_ended` or rotation, fall through.
  2. Once `S` ended or is retiring: `GET /v1/sessions/{S}/lease?request_id={K}` with `S`'s secret (hostres keeps terminal views 180 days). Never replay `K` in a newer session unless a confirmed `404 unknown_lease` arrived in the current `history_gen`.
  3. On a transport error, timeout, `5xx` or an error body that does not decode: stay in `starting`/`stopping` with wait `hostres_unavailable`; `hostres_unreachable` (subject = stage-run id) is raised after `alert_after_s` and cleared by the next definitive answer.
  4. A `200` view `L`: once the engine keeps it, `lease.json {S, request_id, L, seq, slice}` is created from it, whatever its state, if the file does not name `L` in `S` yet; only the grant handoff replaces it, from a confirmed grant, before any `StartTransientUnit`. On `start_job`: wait or spawn if `queued`/`granted`; if terminal or `draining`, record the view and take the `lease_lost` path without spawning (`started(L)` + `ended(failed: lease_lost)`, keeping `S` while `L` drains). On `stop_job`: `started(L)` if `started_at` is null, release `abandoned` if `S` is current, stop and reconcile the unit, `ended(stopped)`; a stop that finds its lease ending or ended, or its session no longer current, returns `terminal` without a release.
  5. A confirmed `404 unknown_lease`: on `start_job`, acquire `S2`, move the intent to `S2`, resubmit `K` there; on `stop_job`, clear the intent, emit `started(hostres_lease: null)` if prepared, then `ended(stopped)`.
  6. A definitive `4xx`: keep the intent, raise `hostres_contract`, fail `spawn_error`. The intent, and so the session secret, stays until its run has ended and a history reset clears it.
- **Watcher.** Only the watcher polls a recorded lease; a start waiting on a queued lease reads the stored view. `OpenLeases` and partial index `stage_runs_open_lease` share the predicate `hostres_lease_id IS NOT NULL AND (lease_json IS NULL OR json_extract(lease_json, '$.state') IN ('queued', 'granted', 'draining'))`: a lease lost to a reset (`unknown`) is never polled again, and ended runs with `draining` leases stay watched to terminal. A hostres lease event only triggers `GET /v1/leases/L`. The watcher submits `stage_run.lease_observed {lease, history_gen}` (key `lease:<gen>:<id>:<rev>` or `lease:<gen>:<id>:not_found`); the engine fences it against `hostres_cursor.history_gen` and commits through `UpdateStageRunLease`. A failed read of a recorded lease counts toward that run's `hostres_unreachable` and shows `hostres_unavailable`; an answered read clears it. One supervisor reads the cursor and `OpenLeases` after each local change and once a second; a new `history_gen` cancels the pollers and the subscriber of the old one.
- **Settle rule** (`core/task`): a view is stored iff none is stored or its `(history_gen, rev)` is higher than the stored `(lease_gen, rev)`, except that a terminal run keeps a terminal stored view. In `starting` or `running`, a stored view whose state is `unknown`, or outside `{queued, granted}` with `end_reason != client_release`, stops the run: `stopping(lease_lost)` + one `stop_job`. `client_release` is Faro's own release and settles only the projection.
- **History reset (ADR 0008).** Triggers: `410 cursor_unknown` on the event stream; a lower `rev` than stored when a `/v1/health` sample taken after that reply names another `instance_id` than the stored view (from the same instance a lower `rev` is a stale answer and is ignored). Two samples are involved: the one taken just before each read only labels the view it stores, and a view naming none uses the cursor's instance at startup; the one taken after the lower-`rev` reply decides, so the deciding instance is never earlier than the one that answered. A broker restart between a sample and the read it brackets can make a stale answer look like a rollback, never hide one (K-13); `404 unknown_lease` on reading or releasing a recorded lease; a recorded lease answered under another session or `request_id`; `404 unknown_session` on the current session's heartbeat. An instance change alone keeps same-history recovery. The session keeper alone performs the reset, with the generation it observed (stale signals are ignored): it withholds every secret and cancels every admitted request, then runs `ResetHostresHistory` in **one transaction**: cursor `seq = 0`, `history_gen + 1`, every `OpenLeases` run observed `unknown` (→ `stopping(lease_lost)` + `stop_job` where still starting or running; a recorded cancel still wins), every unrecorded intent cleared and its `starting` run ended `failed(lease_lost)` (it never had a grant, so no unit), their `hostres_unreachable` alerts cleared, and one `hostres_history_reset` alert (subject `<host_id>:<history_gen>`); `rescan_needed` is set and cleared in that same transaction. Then it drops all sessions and opens a fresh one. Affected runs retry through the normal ladder, unless a recorded cancel wins or the ladder opens a gate. A late reply, signal or event of the abandoned history changes nothing.
- **Event subscriber.** The cursor `(instance_id, seq)` advances through generation-fenced `AdvanceHostresCursor` for every event (info included); the same transaction first runs `RebindHostresInstance`, fenced on the `(instance_id, seq)` the subscriber observed, which also records a restarted daemon's new instance. Warning and alert events import once by `(host_id, event_id)` as `hostres.event_imported` plus a notification, never as an open alert.

### Worker, systemd and run files
- **Paths** derive from the stage-run id `<hex>` (32 hex digits): run dir `run_root/runs/<hex>/` (`0700`), workspace `workspace_root/<hex>/`, unit `faro-R<hex>.service`, `TMPDIR=<temp_root>/t<8 hex>` (first 8 hex digits of `sha256(stage_run_id || n)`, a short on-disk path so Unix sockets stay within 108 bytes, not tmpfs; `.faro-owner` holds the full run id, `0600`; inode-pressure fallback `<run_dir>/tmp`). `job.paths.temp_root` is always `config.server.temp_root`; the worker alone reads and validates `origin/main:faro-contract.toml` through `contract/decode` and applies a repo `temp_root` override (invalid → `protocol_error`).
- **Spawn fence.** `dispatch` cancels a running `start_job`'s local context as soon as `stop_job` dispatches. A bounded per-run mutex guards only the `lease.json` write and the `StartTransientUnit` check-and-submit (`ctx.Err() == nil && !stopped`). After a `StartTransientUnit` timeout or ambiguous D-Bus reply, neither start nor stop assumes absence or relies on exit 77: both reconcile the lease and any in-flight systemd job and unit (`ListJobs`, `CancelJob`, `StopUnit`, `GetUnit`) until no job is in flight and the unit is inactive, failed or absent, before `stage_run.ended`. Unavailable liveness queries keep the run alive and raise `liveness_query_failed`.
- **Unit:** `StartTransientUnit` with `Slice=<grant.slice>`, the grant environment (including `HOSTRES_MEM_MIB`), `TimeoutStopSec=stop_grace_s` and a `RuntimeMaxSec` backstop (→ `budget_exhausted`), running `ExecStart=hostres exec -- faro worker exec <run dir>`. `worker exec` spawns the CLI (`CLAUDE_CONFIG_DIR=<account_home>`, prompt on stdin, role skills in the workspace's `.claude/skills`, never in the account home), saves `inv-<n>.stdout`/`inv-<n>.stderr` byte for byte before decoding, and owns every watchdog (`stall_s`, `exit_grace_s`, wall budget over `running` time), so a Faro restart never kills an agent.
- **Run-dir files:** `job.json` (Prepare, the `job.v1` payload); `lease.json` (`leases`, `{session_id, request_id, lease_id, seq, slice}`: created from the first kept view of the lease, replaced only by the grant handoff, present before `StartTransientUnit`); `<run_dir>/prompt.md` (Prepare; `prompt_sha256` on the run); `exec.json` (`worker exec`, pid and start time before the first CLI launch); `inv-<n>.std{out,err}` (raw, `0600`, sha256 and size on `invocations`); `result.json` (validated result, temp + rename); `exit.json` (per-invocation exit code, terminal-event flag, timestamps, watchdog cause `stall|exit_grace|wall`); `manifest.json` (Collect; `faro.run-manifest.v1` = `stage-run.v1` + `faro_revision`, `written_at`, `cli_home`; no message text; never deleted).
- **Exit codes:** without `exec.json`, `ExecMainStatus` 77 → `lease_lost`; 69 (broker unreachable or `503` past 30 s) and 2 (argv or environment) → `spawn_error`, never `lost`, releasing `abandoned`; `Result=timeout` → `budget_exhausted`. Once `exec.json` exists the exit belongs to `faro worker exec`, and `exit.json` gives per-invocation evidence (`lost` = unit inactive, no terminal event in the last `inv-<n>.stdout` and no `exit.json` entry for it). A crash after `hostres exec` confirms and before `exec.json` means an absent `exec.json` alone does not prove the payload never entered; collector precedence (`confirmed_at` vs absent `exec.json`, `result.json` vs missing `exit.json`, `--collect` and `ResetFailedUnit`, repair-turn accounting) is specified in steps 8–9. A crash between committing a terminal or draining view and creating `lease.json` may leave a run that ends its start as `terminal` without the file, so a `terminal` start must accept an absent `lease.json` (X-22).
- **Structured output:** `claude -p --output-format stream-json --verbose --json-schema <wire> --session-id <uuid>` (fallback if the step-2 spike fails: `--output-format json` per invocation with a process and output-growth stall watchdog). Missing or invalid `structured_output` gets one `repair` invocation by `--resume` with typed errors, then `failed(invalid_output)`. Only typed terminal-event fields classify; without a terminal event, typed stream usage is summed with `partial: true`. The native transcript pointer (`<home>/projects/<mangled cwd>/<sid>.jsonl`) records `{path, sha256, bytes, offset_start, offset_end}`, `null` when not found, never a copy.
- **Permissions and sandbox:** `ro` = read and search tool allowlist plus `ReadOnlyPaths=` on the workspace and live checkouts, `ReadWritePaths=` on the run dir, account home and temp dir; `web` adds web search and fetch. Always `InaccessiblePaths=/run/docker.sock`, the hostres `admin.sock` and token dir, and a refusing `docker` shim on `PATH`. If the step-2 user-unit spike finds a property unsupported, the fallback is allowlist + shim + post-run checks with `/health` reporting `sandbox: degraded`. Live-checkout baseline persistence and human-edit attribution for FR-58 are decided in step 10.
- **GC:** raw CLI logs after `cli_log_retention_days` (≥ 30); run dirs and workspaces after retention, never a `run_dir` while SQLite shows an open lease or unreconciled intent; any temp or workspace dir whose `.faro-owner` names a terminal run (crashes before `job.json` included; `chmod -R u+w`, `git worktree remove --force` and prune); `deliveries/<hex>` only once its task is terminal. Manifests and CLI homes are never touched.

### Vault delivery
Under the `second-brain` repo lease, `deliver(vault)` runs as a `light` hostres unit with the execute stage's validated `research` result embedded in `job.v1`, so GC of the execute run dir never breaks a pending delivery.
1. **Preflight, no remote mutation:** read and validate `origin/main:faro-contract.toml` (invalid → `failed(protocol_error)`). If `<delivery_dir>/intent.json` exists, reuse its `path`; otherwise compute `<notes_dir>/<created date>-<slug(title)>-<task_seq>.md`. `slug` is a zero-regex rune function: lowercase, Russian `а–я`/`ё` transliterated to ASCII, keep `[a-z0-9]`, collapse other runs to `-`, trim `-`, cap at 64 ASCII characters, fallback `note`. Validate the candidate `ref` (≤ 471 UTF-8 characters so `path@sha` fits the 512-character `outcome.delivery_ref`; valid `rel_path` and agent text; invalid → `failed(invalid_output)`) and the front matter (invalid → `rejected(front_matter_invalid)`).
2. **Intent before push:** commit blob `B` onto tip `T0` as commit `C`, write and fsync `<delivery_dir>/intent.json {ref, expected_old: T0, commit: C, path: P, blob: B}`, then `git push --porcelain`.
3. **Probe after ambiguity:** fetch `origin/main`. If `git merge-base --is-ancestor C origin/main` succeeds or `P` already holds `B`, return `delivered {ref: P, commit: C, blob: B, recovered: true}` without pushing. If `P` holds another blob, `rejected(path_exists)`. If the remote is unreachable during the probe, `failed(unreconciled)` → `failure` gate.
4. **Non-fast-forward:** fetch, recommit onto the new tip, rewrite `intent.json`, up to 3 retries (4 push attempts), then `rejected(push_raced)`. A server refusal is `push_refused`.

`<delivery_dir>` is `deliveries/<32 hex of task id>`, shared by every deliver run of the task; the path and bytes are pure functions of the job (`research` result, `task_seq`, `title`, `created` = task creation time) and `notes_dir`, so a retry across midnight or a `notes_dir` change reuses the first path.

### Recovery summary
| Side effect | Durable intent | Probe after ambiguity | Single event |
|---|---|---|---|
| Hostres submit | SQLite `(hostres_session_id, hostres_request_id)`, then `lease.json` before spawn | `reconcileIntent` (same-session replay, then lookup by request) | `started(L)`, or `null` only on confirmed `404` |
| Unit start | `start_job` row, `job.json`, `exec.json` before the CLI | `ListJobs`/`GetUnit` + run dir: active → attach; exited → Collect; absent and unconfirmed → spawn or `spawn_error`; confirmed and vanished → `lost` | `started(recovered)` if needed, then one `ended` once inactive |
| Cancel in `starting` | `stop_job` row (blocks the `start_job` claim) | `reconcileIntent`, `started` if prepared, release `abandoned`, cancel or stop job and unit to inactive | `ended(stopped)` |
| Lease loss | `stopping(lease_lost)` + `stop_job` | `StopUnit` to inactive; a valid result in grace is still stored | `ended(failed: lease_lost)` or `ended(succeeded)` |
| Vault push | validated `ref` and front matter + `intent.json` | fetch + ancestor or blob probe | `ended(succeeded: delivery)` or `failed(unreconciled)` |
| Notification | `send_notification` outbox row | none (at least once) | `command.finished` |

### API
- **Reads (7):** `GET /v1/tasks`, `GET /v1/tasks/{id}` (timeline, stage runs, usage, lease, gates, live waits, totals), `GET /v1/stage-runs/{id}`, `GET /v1/queue` (queued tasks and every active run, `retry_backoff` included), `GET /v1/events?since=<seq>`, `GET /v1/insights/{cost|time|failure_rate}`, `GET /v1/health`. Keyset paging on writer `seq`, no `OFFSET`. Transcripts and raw CLI logs are never served.
- **Writes (4):** `POST /v1/tasks`, `POST /v1/tasks/{id}/cancel`, `POST /v1/gates/{id}/answer`, `POST /v1/switches` (`pause` 0/1, `agent_slots` 0..64 or null). Each needs its permission (`submit`, `answer_gates`, `control`). The CLI uses Unix-socket peer auth; HTTP uses per-client bearer tokens.
- **Rejection mapping** (`api-write.v1` `x-faro-http-status`): `unknown_entity` → `404 unknown_task` (cancel) or `404 not_found` (gate answer); `invalid_transition` → `409`; `not_allowed_actor` → `403`; `gate_closed` → `409`; `unknown_option` → `422`; `schema_invalid` → `422`; `paused` → `409`; `idempotency_conflict` → `409`. A replayed rejection is never `200`.

## Functional requirements

### Intake and write identity
- **FR-1** `faro task create` accepts a `task-spec.v1` JSON; a spec that fails schema validation or the declaration's intake rules is rejected with typed errors (`422`), storing nothing and consuming no key.
- **FR-2** HTTP intake `POST /v1/tasks` runs the same validation; the CLI writes only through this API on the Unix socket.
- **FR-3** Every write endpoint validates syntax and schema first, then runs the shared `EventByIdempotencyKey` lookup inside `BEGIN IMMEDIATE` before admission rules or replay selection. Intake replay compares `submit_sha256` (sha256 over the RFC 8785 form of the caller's request, before alias expansion and defaults): same hash returns the existing task (`200`, unaffected by a later pause), a different one is `409`. Non-intake replay compares the caller-supplied identity `(kind, target_id, caller_fields)`, ignoring server-generated fields such as `switch_id`: mismatch `409`, matched acceptance `200 {replayed: true}`, matched domain rejection the mapped error.

### Task lifecycle
A `running` task always has a current stage run (`waiting`, `starting`, `running` or `stopping`), retries included. There is no `triage` and no auto-reclaim.

| From | Input | Guard | To | Derived and commands |
|---|---|---|---|---|
| — | `task.submitted` | spec and intake rules valid | `queued` | `enqueue_seq` = input seq |
| `queued` | `task.claimed` | not paused, agent slot free, `stage` = `current_stage` (entry when unset) | `running` | `stage_run.created` at `current_stage` |
| `queued` | `task.cancelled` | — | `cancelled` | — |
| `running` | `stage_run.ended` (any state) | recorded cancel (`stop_cause = cancel` or `pending_intent = cancel`) | `cancelled` | result or failure stored first; no successor, retry or gate (checked before the rows below) |
| `running` | `stage_run.ended(succeeded)` | edge to stage, end or gate | `running` / `done` / `blocked` | `stage_run.created` / outcome / `gate.opened` |
| `running` | `stage_run.ended(failed)` | ladder retries, or exhausted or breaker | `running` / `blocked` | `stage_run.created` (attempt + 1, `retry_after` if waiting) in the same transaction / `gate.opened(failure)` |
| `running` | `task.cancelled` | run `waiting` (any kind) | `cancelled` | run → `stopped(cancel)` in the same transaction; no command |
| `running` | `task.cancelled` | run `starting`, or interruptible `running`/`stopping` | `running` | run → `stopping(cancel)` + `stop_job`; `cancelled` at `ended` |
| `running` | `task.cancelled` | run `running`/`stopping` and not interruptible (`deliver`) | `running` | `pending_intent = cancel`, applied and cleared when the run ends |
| `blocked` | `gate.answered` | option effect `resume` / `cancel` | `queued` / `cancelled` | `gate.closed(resolved)`; resume targets the gate's run stage and takes the answer's `seq` as `enqueue_seq` |
| `blocked` | `task.cancelled` | — | `cancelled` | `gate.closed(cancelled)` |
| `done`, `cancelled` | anything | — | unchanged | `event.rejected(invalid_transition)` |

A task already cancelling refuses another `task.cancelled` (`invalid_transition`); an interruptible run in `stopping(lease_lost)` takes `stop_cause = cancel` without a second `stop_job`.

### Gates and notifications
- **FR-66** A gate (`decision` or `failure`) has a kind, a question (1–4000 runes), options (ids 1–64 runes, labels 1–200 runes), a default option, allowed actors (`dima`, `randy`), context and an optional deadline. It opens only from a typed input. Under the shipped `agent_default: true` policy a `decision` gate may set `default_option = "cancel"` outside the agent's options only when the work type sets `decision_auto_default: true` (shipped `research` sets `false`). An agent option id follows the `common.v1` key rule and never equals a fixed option id of its kind. `extend_budget` needs `extend_budget_s` (60..86400) and no other option may carry it (`schema_invalid`, gate stays open). A deadline exists only for an applicable stopping default; at it a scheduler decision answers with the default as actor `system`.
- **FR-68** Gate openings, accepted alert changes, imported hostres warnings and switch expiry produce `send_notification` commands built by pure `notify.For`, with the input's timestamp and id and the shared id cursor; operator switch writes, rejected inputs and an empty target produce none. Each delivery attempt's result is a `command.finished` input. Gate answers arrive through the CLI and Discord via `POST /v1/gates/{id}/answer`.

### Work types, roles and `research`
- **FR-11** Declarations are validated against `work-type.v1` and the loader rules (unreachable stages, unknown outcomes, missing edges, terminal outcome mismatch, duplicate aliases across files, file name = name, keys following the `common.v1` key rule, a gate edge only from an outcome carrying its kind's context) at startup; any invalid declaration stops startup.
- **FR-12** A task pins its work type's name, version (`1..2^53-1`) and the SHA-256 of its RFC 8785 canonical JSON at intake; later declaration changes do not affect it.
- **FR-13** A new work type built from existing stage kinds needs a declaration file and no Go or intake-schema change.
- **FR-14** A new stage kind needs a `StageAdapter` in `worker`; an unhandled kind fails the `exhaustive` lint, which ignores `default` branches.
- **FR-15** Work type `research` (aliases `research.repo` [1 repo], `research.multi` [≥ 2 repos], `research.web` [0 repos, implies `web`]) runs `execute` (`ro` + `web`; `result.research.v1`: `done` → `deliver`, `blocked` → `decision` gate) then `deliver` (vault lane; `delivery.v1`: `delivered` → `done(delivered)`, `rejected` → `failure` gate).
- **FR-19** Role manifests (`roles/<id>/role.yaml` and its ordered instruction files at the pinned commit) plus the `[roles.<id>]` bridge are validated at load: in-repository relative instruction paths, regular files only, no `null` entries, `status: active`. A task naming an unknown or incompatible role is rejected at intake.
- **FR-20** A stage's effective permission is the work-type stage permission (`ro`, `web`) intersected with the role ceiling. No agent stage gets push, deploy, docker mutations, sudo or writes to a live checkout.
- **FR-21** The worker assembles the prompt in fixed order (stage preamble from the contract, role instructions, stage instructions, task brief and `AC-n` list, typed stage inputs); its SHA-256 and the agent-skills commit are stored on the run.
- **Workspaces** by repo count 0 / 1 / ≥ 2: `dir` (empty dir) / `ro-main` (read-only worktree at pinned `origin/main`) / `ro-main-set`; `worktree` is the vault lane's deliver checkout. Every workspace is `workspace_root/<32 hex>/`.
- **Resource profiles** (`work-type.v1` `x-faro-resource-profiles`, generated): `execute` uses `agent` (`work`, 1 CPU token, 3072 MiB, GPU `none`); vault `deliver` uses `light` (`work`, 1 CPU token, 512 MiB, GPU `none`). Every stage declares its whole need with `max_hold_s` = wall budget and `wait_timeout_s: null`.

### Scheduling, capacity, routing and retries
- **FR-22** Order is priority class (`p1`, `p2`, `p3`), then FIFO by `enqueue_seq`; aging raises a waiter one class per `aging_s`, never into `p1`. Queued tasks and waiting agent runs compete in one order.
- **FR-23** No claim or agent admission makes active agent runs exceed effective `agent_slots` (config `1..64`; switch override `0..64`, `null` = config). An override below current usage is accepted and blocks new claims and agent admissions (`agent_slots` wait) while active runs drain; at `0`, non-agent stages (`deliver`) continue and consume no slot.
- **FR-25** At most one run per repo holds the repo lease (Ф3: vault `deliver` on `second-brain`); its fencing token is the admitting `stage_run.admitted` envelope `seq`; a result for a non-holder or older attempt is rejected. A vault admit requires the `second-brain` repo lease and a null route.
- **FR-26** Every queued task and active run exposes typed waits (`paused`, `priority`, `agent_slots`, `account_busy`, `retry_backoff`, `repo_lease`, `hostres_unavailable`, `hostres_queued`) from one snapshot by the same `Evaluate` used for scheduling, each wait valid against `api-read.v1`.
- **FR-27** Scheduling is deterministic: the same snapshot gives the same decisions and waits, whatever map insertion order; derived ids follow INV-6.
- **FR-31** The routing table `(work_type × stage × tier) → ordered candidates` resolves by most specific match; it needs a `*/*/*` fallback and an enabled account for every candidate CLI; an unknown selector, a duplicate triple or a tie among the strongest matches (in any order) fails config load and evaluation. An unpinned execute run uses its role's default model when configured, else the first eligible candidate. Ф3 runs one Claude account and no quota pools.
- **FR-34** The resolved `(cli, model, effort, account_id)` is stored on the run; a full account blocks its own waiter (`account_busy`).
- **FR-39** Retries follow the ladder below; the same `(stage, failure_class, signature)` twice in a row opens a `failure` gate at once, except `limit` and `auth`. A streak counts consecutive failed runs of one stage ending with this one; a run that opened a gate ends it.
- **FR-105** Deadlines live on their owners; the writer drains due work to a fixed point, sampling `now` inside each decision's transaction, then wakes at the earliest deadline strictly after `now`; a missed wake-up only delays a level-triggered decision.
- **FR-106** A ladder retry creates attempt + 1 in the failure's transaction, with `retry_after` when it must wait; `/v1/queue` shows it (`retry_backoff`), and cancelling a waiting run of any kind ends it at once (`stopped(cancel)`, no command).

| `failure_class` | Ф3 action |
|---|---|
| `limit` | same route (pinned), `retry_after` = terminal event's `resets_at`, `resumed_from` = this run. Without `resets_at > ts` (missing, equal or past) it is stored as `protocol_error` with a null `failure_signature` and opens a `failure` gate at once, no retry |
| `auth` | `failure` gate at once |
| `transient` | same route (pinned), `retry_after` = ts + 60 s, then + 300 s, then `failure` gate |
| `stalled`, `lost`, `spawn_error`, `lease_lost` | execute: resume the session (`resumed_from`, pinned) up to `resume_attempts` (2) times, then one fresh session (not pinned) briefed from the last typed result, then gate; deliver: one new attempt (probe first), then gate |
| `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` | `failure` gate at once |

A pinned `limit` or `transient` retry inspects `attempt - 1` only; a session resume follows `resumed_from` (a corrupt pointer to an older attempt is accepted residual risk, X-12). Fresh session-loss retries and runs after a gate resume are not pinned. A waiting backoff retry with a missing predecessor or a null predecessor route fails closed.

### Hostres leases, cancellation and recovery
- **FR-40** Every stage run takes one whole-need lease in `Worker.Prepare` and starts its unit through `hostres exec`. Confirm is the entry fence: the payload enters only while hostres confirms the lease `granted` inside the verified slice. A lost lease's slice enters `draining` and stays charged while Faro stops the unit to inactivity.
- **FR-41** While hostres is unreachable no new run starts (`hostres_unavailable`), runs in `reconcileIntent` keep their state with that wait (and `hostres_unreachable` after a fixed time), running units continue, and the same session resumes afterwards.
- **FR-99** The submit intent is the hostres `request_id` (UUIDv7, the `start_job` id), persisted before the first send and reconciled by `reconcileIntent`. Later dispatch attempts recover before relaunching (attach a live unit, collect an exited run, spawn only when confirmed unstarted); an uncertain start ends in one execution or a `failure` gate.
- **FR-100** Cancelling a `starting` run ends its lease and emits `stopped(cancel)` even if no unit existed. No payload starts after cancel: the `start_job` claim re-checks run state and stop absence, a local per-run spawn mutex blocks in-process spawns after a stop, and the worker reconciles any timed-out `StartTransientUnit` job and unit to inactive before `stage_run.ended`. Prepared metadata (unit, run dir, temp dir, resolved lease) is recorded before the terminal event.
- **FR-101** In `starting` or `running`, a lost lease view (settle rule) triggers `stopping(lease_lost)` + `stop_job`; no new attempt starts until the old unit is inactive. On normal completion, release follows unit inactivity; on the cancellation race (G-2g) release may precede stopping a late unit, still requiring job reconciliation and inactivity before `stage_run.ended`.
- **FR-104** Outbound hostres requests validate against the vendored pinned schemas with an explicit `wait_timeout_s: null`; inbound data is stored only as explicit projections mapping unknown enum values to `unknown`.
- **FR-107** A run's `stage_run.ended` closes every open outbox command of that run in the same transaction: the reporting command `done`, the others `cancelled`.
- **FR-108** Within one history, Faro keeps each session reference until `reconcileIntent` returns a terminal state or a confirmed `404`, and while the lease is open in `OpenLeases`; a `draining` view is watched to terminal. Faro writes `lease.json` before unit start.
- **FR-109** `hostres exec` exit codes: 77 → `lease_lost`; 69 (broker unavailable) and 2 (bad argv or environment) → `spawn_error`, never `lost`, releasing the lease `abandoned`.
- **FR-42** [owner: hostres] Leases queue by class, then FIFO by lease seq; the broker publishes wait reasons and attribution, and Faro attaches matching live wait detail.
- **FR-43** [owner: hostres] CPU is shared by `cpu.weight` (idle CPU bursts).
- **FR-44** [owner: hostres] The GPU is an exclusive lease; no holder yields, freezes or is preempted.
- **FR-45** [owner: hostres] Leases belong to a heartbeated session; the lease `seq` is the fencing token; terminal views carry usage and waits.
- **FR-46** [owner: hostres] Without cgroups hostres serves the same API in slots mode.

### Worker execution and capture
- **FR-28** Agents run only through official CLIs on subscription credentials with the account's home (`claude` in Ф3). Automation Ansible pins CLI versions, never Faro; a runner CLI version that differs from the tested one raises `cli_untested_version` and the run records `cli_version_untested`.
- **FR-29** Agent output comes from the CLI's native schema flag (`--json-schema`) or a recorded fallback, is validated against the stage contract, gets one repair turn by resume, then fails `invalid_output`.
- **FR-30** `limit`, `auth` and `transient` are classified only from typed fields of the CLI terminal event; a missing or unknown terminal shape is `protocol_error`.
- **FR-36** The CLI session id is assigned before launch; an interrupted run resumes that session.
- **FR-37** The stall watchdog inside the unit stops a run with no CLI event for `stall_s` (`stalled`); a process outliving its terminal event by `exit_grace_s` is killed; both survive Faro restarts.
- **FR-38** The wall budget counts only `running` time and is configured per tier (`S`, `M`, `L` each at most 604800 s, the pinned `max_hold_s` maximum).
- **FR-58** After a read-only stage, the workspace tree and status and the live checkouts' HEAD and status are unchanged, else `permission_violation`.
- **FR-87** A stage run is a serialisable `job.v1` carrying every worker input (the worker reads no config and no DB), executed through the `Worker` interface (local worker only in Ф3).
- **FR-95** Every invocation's stdout and stderr are saved byte for byte in the run dir before decoding.
- **FR-96** Each run records a pointer to the CLI's native transcript (`path`, `sha256`, `bytes`, `offset_start`, `offset_end`), never a copy; not found is `null`.
- **FR-97** Each run writes `faro.run-manifest.v1` atomically at Collect and at its terminal state; manifests hold no message text.
- **FR-98** Usage is stored per invocation with the CLI's reported model.
- **FR-65** The vault lane delivers to `second-brain` under its repo lease and validates note front matter against `faro-contract.toml` before pushing.
- **FR-102** Delivery path and note bytes are pure functions of job inputs and `notes_dir`; the intent, probe and retry rules are those of "Vault delivery" above.

### Read API, observability and maintenance
- **FR-70** All state changes are events in `event.v1`; each input appends itself and its derived events in one transaction.
- **FR-71** The per-task stage timeline (states, run time, wait time per run) is computed from events only.
- **FR-72** Tokens and exact decimal `cost_usd` are stored per invocation and summed in Go per run, stage and task (`all NULL → null`); usage without a terminal event is summed from typed stream events and marked `partial: true`. The step-12 adder guards huge scientific exponents (X-18).
- **FR-73** Saved queries (`cost`, `time`, `failure_rate`) are served by `GET /v1/insights/{name}`; each decision's wait counts once.
- **FR-74** The read API is versioned (`/v1`, 7 reads and 4 writes), schema-pinned, and the event log is readable by seq (`since=`).
- **FR-75** Config with an unknown key, a type error, a duplicate identity, an invalid path, key or digest fails load and stops startup; omitted nullable settings are null; `hostres.session_ttl_s` defaults to 300.
- **FR-76** The global `pause` switch stops claims (not waiting runs' admission) with actor, reason and optional `expires_at`; queued tasks show `paused`; intake queues by default and `reject_if_paused` opts out on fresh keys only.
- **FR-80** `/health` reports DB, engine lag, due outbox rows, next deadline, hostres (reachability, contract, sessions, health), runner CLI versions, disk, last GC and backup, open alerts and `hostres_warnings_24h`.
- **FR-81** Health degradations raise and clear typed alerts through `notify`; open alerts are unique by `(kind, subject)` and clearing needs an open alert id. Hostres warning and alert events are imported once by `(host_id, event_id)`, notified, never left open; the cursor commits with each import and each info event; `410 cursor_unknown` triggers a history reset and a re-read from `since=0`.
- **FR-82** Online SQLite backup runs every `backup_every_s` (default daily) and before each migration; a restore check verifies integrity and the event count.
- **FR-83** GC runs inside Faro every `gc_every_s` with the rules of "Worker, systemd and run files"; each run emits `command.finished`.
- **FR-84** Every switch stores actor, reason and optional `expires_at`; expiry reverts to the default through `switch.set {cause: expired, expires_set_seq}` naming the row it expires (never a newer row) and notifies.
- **FR-90** Logs are one JSON object per line on stderr (journald) with `ts`, `level`, a fixed `msg` code and, where they apply, `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id`.
- **FR-91** Claim and admit decisions record wait splits computed from durable rows only; a claim counts the overlap of its wait with historical pause rows, a stage admission counts zero pause; hostres queue wait per reason comes from the terminal lease view.
- **FR-93** Each run stores the highest `(history_gen, rev)` view of its lease (fenced against `hostres_cursor.history_gen`, terminal views kept on terminal runs); `OpenLeases` watches only `lease_json IS NULL` or states `queued`, `granted`, `draining`; `/health` shows hostres health.

## Non-functional requirements
- **NFR-1** No decision from free text: no decision reads a prose field; tool output is parsed only from machine formats (JSON, `--porcelain`, `-z`, JUnit XML).
- **NFR-2** Contracts have one source; Go types, HQ TypeScript types and wire schemas are generated (INV-5).
- **NFR-3** The schema is relational with one goose migration per phase; no KV table; each column group has one writer. Migrations freeze at the first real deployment (Ф5): until then `0001` may change and only fresh databases start (INV-23); after it every schema change is a new numbered migration.
- **NFR-4** Fail closed (INV-3, INV-4).
- **NFR-5** Transitions are idempotent by event id, command id + attempt, `(history_gen, rev)`, SHA or boot id; never by time window or id order.
- **NFR-6** The pure core rule (INV-1), enforced by depguard, forbidigo and `go list -deps` tests.
- **NFR-7** `exhaustive` (`default-signifies-exhaustive: false`) passes on every state and kind switch.
- **NFR-8** Tests are deterministic (fake clock, id source, CLI, hostres, git remote); real workloads and real systemd (agent CLIs, transient units, a real broker) only under build tag `realproc`, while ordinary tests may run `git` and local tooling; every git-creating test isolates git (`GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, empty `core.hooksPath`).
- **NFR-9** Only the Faro daemon writes the DB; a second writer fails to start (exclusive lock file).
- **NFR-10** Size budget: at most 2000 lines per package and 80 lines per function; each feature brief names its kill metric and date.
- **NFR-11** `kill -9` of Faro at any point never duplicates a state-mutating side effect and never kills a running agent (intent → probe → one event); Discord notifications are the at-least-once exception.
- **NFR-12** Timestamps are UTC from the injected clock; order comes from writer `seq` (INV-6, INV-7).
- **NFR-13** Every file Faro writes that another process reads uses temp file + rename (+ fsync for intents and sessions).
- **NFR-14** Faro deletes files only inside Faro-owned roots, never paths read from tool output, and never touches CLI account homes.
- **NFR-15** Every subprocess and network call has an explicit timeout from config.
- **NFR-16** Faro code holds no repo-specific rule; per-repo behaviour comes from `faro-contract.toml` (`repo-contract.v1`, read from `origin/main`).
- **NFR-17** One static binary (`CGO_ENABLED=0`) for `linux/amd64` and `linux/arm64`.
- **NFR-18** Raw CLI streams form a replay corpus pinning classification (non-regression enforced from Ф4).
- **NFR-19** No regex anywhere (INV-2).
- **NFR-20** Identity ids are UUIDv7 generated outside the pure core; systemd unit names use 32 hex digits, never dashed UUIDs.
- **NFR-21** Native transcripts and raw CLI logs are `0600` in `0700` dirs and never served by the API, HQ or Discord.
- **NFR-22** Retention: events, stage runs, invocations and manifests forever (backed up); raw CLI logs at least 30 days; journald by host policy.
- **NFR-23** Contracts, declarations and DDL hold only the current phase; later phases design their schemas, enums and migrations when they start (ADR 0003).

## Acceptance scenarios
Each scenario has one owning step (see the delivery plan) and reruns integrated in step 14. Core-level variants are pinned earlier where noted.

### Uncertain start
- **G-1a** A fast unit exits before `started` commits: attempt 2 collects `exit.json` and `result.json` and emits `started(recovered, process: null)` + `ended(succeeded)`; CLI count 1.
- **G-1b** The unit is still running at restart: attach (`started(recovered, process)`), terminal event after inactivity; CLI count 1.
- **G-1c** Granted (`lease.json`), never started, unconfirmed: Recover starts the unit under the same name; CLI count 1.
- **G-1d** The payload began (`exec.json`) and vanished: `started(recovered)` + `ended(failed: lost)` + attempt 2 in one transaction; never two live units.
- **G-1e** A deliver push reply is lost and the remote is unreachable during the probe: `ended(failed: unreconciled)` → `failure` gate; no second push.
- **G-1f** A superseded attempt reports late: `event.rejected(stale_attempt)`, the run unchanged; the same report from the current attempt is applied.
- **G-1g** Restart while already `running` (`run_started_at` set): Recover skips `stage_run.started` and attaches; no `UNIQUE` violation; one terminal event.
- **G-1h** A lost submit reply and an expired session across restart: the lookup by request returns terminal `L` → `started(L)` + `ended(failed: lease_lost)` + terminal view stored + attempt 2 in `S2` (never replaying the request in `S2`); variant `404`: the intent moves to `(S2, C)` and submits once.
- **G-1i** A lost submit reply while Faro stays up: `reconcileIntent` spawns on the replayed answer, holds `starting` with `hostres_unavailable` and an alert while unreachable, yields to `stop_job` on cancel, or emits `started(L)` + `ended(failed: lease_lost)` if `S` expired.

### Cancel while queued or starting
- **G-2** Cancel while the lease is queued (`pause_work=1`): `stopping(cancel)` + `stop_job` at once; `started(recovered, process: null)`, release `abandoned`, `ended(stopped)`, both commands closed; resuming work spawns no unit. Core level: the stop handler's `started` records the prepared run with the resolved lease, or null when the request never landed, and `ended(stopped)` cancels the task and closes the run's commands.
- **G-2b** The stop reconciles `(S, C)` before `started(L)`, then releases `abandoned`; a late external or pre-mutex unit start exits 77, CLI count 0, `ended(stopped)` after inactivity, terminal view stored (never `started` with a null lease if the request landed). Fault variant: a crash after `lease.json` gains `L` and before `started` commits → the restart's `stop_job` attempt 2 reuses `L` from `lease.json`, emits `started(L)` once and does not replay the submit.
- **G-2c** A crash right after cancel commits: the restart runs `stop_job` and never dispatches `start_job`.
- **G-2d** Cancel when granted and confirmed: release answers `draining`, the unit stops, `ended(stopped)` (or `succeeded` with a valid result in grace) after inactivity; the watcher stores the terminal view.
- **G-2e** Faro down 400 s before `started` (session expired): the stop reads the terminal view with `S`'s secret, never replays in `S2`, drops `S` only after the terminal view is stored; variants `e2` (lost submit reply recovered by lookup), `e3` (lookup `404` → `started(null)` + `ended(stopped)`), `e4` (the retiring secret is kept across restarts until every intent resolves or confirms `404`).
- **G-2f** Cancel commits between dispatch selection and claim (pending, and crash-requeued `dispatched`): `ClaimCommandAttempt` affects 0 rows, the attempt count is unchanged, no IO for `start_job`, and the next pass dispatches the `stop_job` once.
- **G-2g** A `StartTransientUnit` D-Bus timeout while Faro stays up: the start path reconciles `ListJobs`/`GetUnit` (attach, collect, or release + `spawn_error` once confirmed absent); the stop path releases, cancels or reconciles the in-flight start job, stops the unit, and emits `ended(stopped)` only once no job is in flight and the unit is inactive.

### Vault push recovery
- **G-3** Commit `C` pushed, crash before `result.json`, another commit lands: Recover fetches, sees `C` an ancestor of `origin/main`, emits `delivered {ref: P, commit: C, blob: B, recovered: true}` without pushing again.
- **G-3b** No `intent.json` written: pushes once (`recovered: false`).
- **G-3c** Retry across UTC midnight: same path and bytes (from task `created`), no second push.
- **G-3d** The target path holds a different blob: `rejected(path_exists)` → `failure` gate.
- **G-3e** `main` moved before the push: fetch, recommit, rewrite `intent.json`, up to 3 non-fast-forward retries (4 push attempts), then `rejected(push_raced)`.
- **G-3f** The execute run dir is already collected: the deliver job carries the stored `research` result and reads nothing from it.
- **G-3g** `notes_dir` changes before a retry: the first path is read from `intent.json`, never re-derived.

### Lease loss and terminal views
- **L-1** Faro down longer than the TTL: `draining(session_expired)` → `stopping(lease_lost)` + `stop_job` → `ended(failed: lease_lost)` only after unit inactivity, then attempt 2 in `S2`.
- **L-2** Crash after SIGTERM: `stop_job` attempt 2 sees the unit inactive; one terminal event.
- **L-3** A valid result written in grace after `lease_lost`: `ended(succeeded)` keeps the result on the run, and in that transaction `deliver` attempt 1 is created and the task stays `running`. Core level (step 3): `CloseRun` names the reporting command (`done`; every other open command of the run `cancelled`). Engine level (step 8): `CloseRunCommands` persists that closure in the outbox, the `stop_job` `cancelled`.
- **L-3b** A recorded cancel wins even if a valid result arrives in grace: result stored on the run, task `cancelled`, no deliver, retry or gate; variants `b2` (failure in grace), `b3` (non-interruptible deliver with `pending_intent = cancel`), `b4` (cancel while already `stopping(lease_lost)`).
- **L-4** The stall watchdog fires while Faro is down: `exit.json {watchdog: stall}` → `ended(failed: stalled)`.
- **L-5** A stale grant at spawn: `hostres exec` exits 77, no `exec.json`, `failed(lease_lost)`, CLI count 0.
- **L-6** A terminal view arrives in `stopping` before `ended`: stored; `ended` does not overwrite it; a replay of the same rev or a lower rev changes nothing; the run shows the terminal view's usage and `waited_ms`.
- **L-7** The operator revokes the lease: `stopping(lease_lost)`, tombstone handled, terminal view stored.
- **L-8** A hostres lease event triggers `GET /v1/leases/L` even with a long poll outstanding; the event payload is never stored. The fetched `draining` view stops a `starting` run (`stopping(lease_lost)` + one `stop_job`, key `lease:<gen>:<id>:<rev>`); if the old poll survives that GET, its duplicate reply adds no second stop (a poll the watcher cancelled has no reply to check). Failed-GET variant: the projection stays untouched and a later long poll stores the view.

### Core, cursor and deadline cases
- **R-1** Cancel during `limit` backoff: attempt 2 exists waiting with `retry_after = resets_at`; the cancel stops it at once (`stopped(cancel)`, no command), the task is `cancelled`, and nothing is admitted at `retry_after`.
- **R-2** Cancel of a waiting `deliver`: `stopped(cancel)` at once, no `pending_intent`, no command, task `cancelled`; a later stale admit is refused, so no push.
- **R-3** `hostres exec` exit 69 → `failed(spawn_error)`, never `lost`; lease released `abandoned`.
- **R-4** Hostres DB restore (`410 cursor_unknown`): history reset (R-9), events re-read from `since=0`, deduplicated by `(host_id, event_id)`; `/health` stays yellow while the `hostres_history_reset` alert is open (any open alert is yellow); Faro is green once that alert is cleared (step 13) and no other check fails or alert is open. Ops rule: restore the broker DB only while Faro is stopped (K-10, K-11).
- **R-5** One-shot hostres warnings: one `hostres.event_imported` and one notification each, no open alert, `hostres_warnings_24h` incremented.
- **R-6** An unknown input kind: only `event.rejected {rejected_kind, schema_invalid}` is appended; no outbox row.
- **R-7** Crash after the temp dir and `.faro-owner`, before `job.json`: attempt 2 reuses the dir; GC reclaims it after the run is terminal.
- **R-8** A gate deadline passes while Faro is down: the first scheduling pass submits `gate.answered(cancel)` by `system`; the task is `cancelled` and the gate resolved; a second pass answers nothing more.
- **R-9** A hostres history rollback loses every lease (triggers and the one-transaction effects as in "History reset"): `history_gen` rises by one; every holding, queued-lease and intent-only run takes the `lease_lost` path (a holding run is `stopping` while its unit lives); one `hostres_history_reset` alert; a fresh session opens and the stream restarts from `since=0`; a late reply of the old history cannot hand off a grant or change a projection; subject to the ladder and a recorded cancel, each affected run gets one retry, and the step-7 fixture claims one `start_job` per affected run and submits one representative retry under the fresh session. Core level (settle rule): the first view of a lease in the new generation is stored whatever its rev, a late old-generation view and a replay are ignored, `unknown` stops a running run, and a terminal run keeps its terminal view.
- **R-10** An elapsed `retry_after` behind a busy account does not mask a later gate deadline: no decision at the retry deadline, `NextDeadline(now)` is the gate (strictly after `now`, no spin), the engine sleeps until it and closes the gate while the retry stays waiting with its `retry_after` kept (engine loop, step 6); a later admission carries the full backoff and contention split (pure evaluator, step 4).
- **R-11** A stale `switch.set {cause: expired, expires_set_seq}` after an operator replacement: `event.rejected(invalid_transition)`, the newer row stays (pinned at the `core/ops` boundary; prevented on the engine path by one transaction).

### Plan gates
- **P-1** A gated step starts only after the hostres steps it needs pass their S-16 list in the hostres spec at the pinned tag `v0.6.0`, the same list Faro's prerequisite check runs. H1 (hostres step 1): the contract test (schemas, every example, enums = DDL, no `pattern`). H3 (step 3): the slots daemon and Go client set (S-2e, S-5, S-6, S-7, S-10, S-11 without `draining`, S-12, S-13 steps 1–3, S-14). H4 (step 4): cgroup mode on fakes and `hostres exec` (S-1 step 3 through the client's `Inherited().Covers`, S-2a–d, S-3, S-4, S-8, S-9, S-11, S-13, S-15, unleased GPU scanning, throttle warnings, same-boot manager identity reset). H5 (step 5): `realproc` on the host (S-2a, S-2b and S-15 step 3 with real systemd; S-1 step 3 with `hostres run`, exit 65) and an installed `hostres.service` whose health reports `ok`. An upstream pass does not discharge Faro's own run against that broker: S-16 gives Faro step 7 fake and slots tests for H3.
- **P-2** Every scenario has one owning step and reruns integrated in step 14.

## Delivery plan
Each step is one implementation run preceded by a separate acceptance run (ADR 0013). Hostres gates: **H1** (Go module, `contractv1` codegen) gates step 1; **H3** (slots API, lookup by request, Go client) gates step 7; **H4** (cgroup confirm, `hostres exec`) gates step 8; **H5** (CLI, `realproc`, host install) gates steps 10 and 14, the only real-host steps. "Pass" means the S-16 list of P-1. Upstream, H1 and H3 have passed theirs; Faro's step 7 has landed against a fake broker transport, and its run against the H3 slots daemon is still outstanding (`docs/status.md`).

| Step | Needs (Faro / hostres) | Builds | Owns scenarios | State |
|---|---|---|---|---|
| 1 `0001-module-contracts` | — / H1 | module, lint, `make contracts`, strict decoder, pin, DDL and schema tests | — | landed |
| 2 `0002-spikes` | — | Claude CLI and v1 rate-limit fixtures; user-unit sandbox spike | — | open |
| 3 `0003-core-task` | 1 | `core/task`, `core/graph`, `worktype` | core-level R-1, R-2, L-3, L-3b, L-6, R-9, G-2 | landed |
| 4 `0004-core-queue-ops` | 3 | `core/queue`, `core/ops`, `notify`, derived ids | R-11 (core boundary) | landed |
| 5 `0005-store-config-roles` | 4 | goose, sqlc, `store.ReadTx`, `store.CanonicalTS`, TOML config, startup integrity, `roles` | — | landed |
| 6 `0006-engine-intake` | 5 | engine loop, startup requeue, dispatch, write API and auth | G-1f, G-2f, R-2, R-6, R-8, R-10 | landed |
| 7 `0007-leases` | 6 / H3 | `leases`: sessions file, `reconcileIntent`, watcher, history reset, SSE | L-8, R-9 | landed on fakes; slots-daemon run open |
| 8 `0008-worker` | 7 / H4 | `job.v1` worker, spawn mutex, D-Bus job reconciliation, `hostres exec`, workspaces, manifests | G-1a–d, G-1g–i, G-2, G-2b–e, G-2g, L-1–3b, L-5–7, R-3 | open |
| 9 `0009-claude-runner` | 2, 8 | `claude` adapter, repair turn, classification fixtures, unit watchdogs, transcript pointer, prompts | L-4 | open |
| 10 `0010-permissions-realproc` | 9 / H5 | permissions, sandbox or fallback, docker shim, FR-58 checks, every `realproc` check | — | open |
| 11 `0011-vault` | 8 | vault `deliver`, preflight, slug, `intent.json`, probes | G-1e, G-3, G-3b–g | open |
| 12 `0012-read-api-cli` | 6 | 7 read endpoints, matched `hostres_wait`, Go decimal sums, CLI | R-1 | open |
| 13 `0013-ops` | 7, 12 | `/health`, JSON logs, alerts, Discord, GC, backup and restore check | R-4, R-5, R-7 | open |
| 14 `0014-killmatrix` | 10, 11, 13 / H5 | integrated host kill matrix | P-2 | open |

## Later phases and reserved ids
Designed when each phase starts (NFR-23). Standing scope: Fabro is a source of ideas only, never forked; v2 is built directly, with no migration waves or shadow mode, while shuffler v1 stays parked and takes no work, so no capacity is reserved for external work. **Ф4:** `dev.repo`, `adr`, `report`; `codex` and `agy` runners (`agy` uses native `--json-schema` if its fixtures pass, else file mode); quota pools with `applies_to`, readings and cooldowns (a candidate needs every pool that applies to its model above reserve; `pool_id` is an opaque stable string from automation's usage collector; among eligible accounts the highest remaining weekly headroom wins, ties in config order); hold, drain, steer, typed comments, writable workspaces; deferred from Ф3: drafts and edits, dependencies, gate reminders, a Faro-facing SSE stream, `/v1/routing` and `/v1/gates`; the `dev.repo` pipeline enforces cross-family test author, implementer and reviewer, untouched `acceptance/` and a spec-and-tests gate, with tier presets (`mechanical`, `standard`, `critical`). Deploy keeps the three cases deferred from Ф3: a failed deploy retries, a newer deploy supersedes a stale one so it never downgrades production (`superseded`), and deploy plus verify run serially per target under the repo lease. Each repo's deploy entrypoint is idempotent per revision; self-deploy stops the daemon for a backup, migrate and verify window, starts only with zero active runs and is verified without a marker catch-22; a verified rollback ends `done(rolled_back)`. **Ф5:** `host.inspect`, `host.change`, `ops.deploy`; Hermes Kanban read-only import; HQ Agents tab moves wholly to `/v1`; Discord intake; migrations freeze. **Ф6:** `micro`, `dev.multi`, remote workers (Linux with hostres; macOS with Faro slots).


### Ф4 work types (proposed, from the manual Ф3 process)
Status per item: `implemented` / `planned` / `proposed` / `open`. Shared rules (proposed): roles bind to model families (test author ≠ code author ≠ reviewer family); executors never edit `acceptance/`; gate = `make check` ×N in a fresh worktree, all green; at most 2 review rounds, leftovers to Known defects; a finding class repeated in 2 consecutive rounds escalates to design review; non-blocking questions carry a default; briefs touching an external system name the port and the adapter.
- `feature` (proposed): plan → tests → code → gate ×N → verify; red gate → code; verify fix → round 2.
- `bugfix` (proposed): reproduce as a failing test → fix → gate → light verify; not reproducible → human gate.
- `flake` (proposed): measure on main vs last tag → bisect → root cause → fix → `-count=20` + gate.
- `design-review` (proposed): repeated findings → options, preferring removing a scenario to patching it → human decision → ADR + SPEC → `feature` with a fresh round budget.
- `docs-change` (proposed): tag → author → doccheck + gate → cross-family review against the tag → round 2.
- `research` (implemented, Ф3): result to the second brain and the research channel; human decision.
- `release` (proposed): green main + realproc → annotated tag → one-line version bump → human apply ×2 → pilot checks → 24 h observation → phase decision.
- `repo-bootstrap` (proposed): agent-docs layout, doccheck, archcheck and vocabulary test from day one.
- `human-local` (proposed): orchestrator writes a self-contained Next item; human runs it; orchestrator gates and verifies.
- `coupling-review` (proposed, periodic): dependency direction, vocabulary leaks, provider→client knowledge; findings become archcheck rules.

Decisions (proposed unless marked): the orchestrator picks `work_type` at intake and Faro never guesses; a research stage exists only in types with unknowns; a task never changes type: `escalate(<type>)` ends it `escalated` and creates a linked child (`parent_task_id`) (planned, boundary step); run dirs are GC'd and deliverables are committed or typed results (implemented); gate actors come from config (planned, boundary step); auto-routing, which classifies free text into a work type from "use when" lines, `AGENTS.md` and `status.md` with a confirmation gate when unsure, is planned at the lowest priority, after ≥ 5 work types are in real use.

Reserved requirement ids (not designed in Ф3):
- **FR-4** Ф4: task dependency DAG with cycle rejection.
- **FR-5** Ф4: `dependency_failed` gate on a failed or cancelled parent.
- **FR-6** Ф4: typed task comments.
- **FR-7** Ф4: `steer` comments (at most 3 per run, `dima`/`randy`).
- **FR-8** Ф4: `draft` state released by `faro task release`.
- **FR-9** Ф6: per-system API tokens mapped to `external:<system>`.
- **FR-10** Ф5: Discord adapter creating tasks and answering gates.
- **FR-16** Ф4: work types `dev.repo`, `adr`, `report`.
- **FR-17** Ф5: work types `host.inspect`, `host.change`, `ops.deploy`.
- **FR-18** Ф6: work types `micro`, `dev.multi`.
- **FR-24** Ф4: per-repo running-task limit and `exclusive` repo mode.
- **FR-32** Ф4: per-model quota pool eligibility.
- **FR-33** Ф4: `(account, pool)` cooldowns.
- **FR-35** Ф4: task CLI and model pins.
- **FR-47** Removed: GPU yield.
- **FR-48** Ф6 (owner: hostres): admission charging measured usage.
- **FR-49** Ф4: repo-contract checks.
- **FR-50** Ф4: JUnit-only test parsing.
- **FR-51** Ф4: red-tree memory with an audited rerun grant.
- **FR-52** Ф4: fresh `origin/main` merge.
- **FR-53** Ф4: in-diff failure attribution.
- **FR-54** Ф4: skipped tests count red.
- **FR-55** Ф4: `overrun` gate.
- **FR-56** Ф4: AC-numbered review.
- **FR-57** Ф4: two-loop review limit.
- **FR-59** Ф4: integrate checks whether a change already landed.
- **FR-60** Ф4: porcelain push classes.
- **FR-61** Ф4: conflict loop.
- **FR-62** Ф4: landed is final for agents.
- **FR-63** Ф4: policy-gated deploy and rollback with probes.
- **FR-64** Ф4: `superseded` deploys.
- **FR-67** Ф4: approval gates never auto-approve on timeout or error.
- **FR-69** Ф5: typed manual action for `host.change` apply.
- **FR-77** Ф4: `hold` (checkpoint stop).
- **FR-78** Ф4: `drain` (stop new runs until zero).
- **FR-79** Ф4: stopped-daemon self-deploy with verification.
- **FR-85** Ф5: import open Hermes Kanban cards.
- **FR-86** Ф5: move `kanban.db` consumers to the Faro API and a frozen archive.
- **FR-88** Ф6: remote `faro worker` on Linux (hostres) or macOS (Faro slots).
- **FR-89** Ф6: worker heartbeat TTL expiry → `lost`.
- **FR-92** Ф4: per-pool quota time series.
- **FR-94** Ф4: `GET /v1/routing`.
- **FR-103** Ф4: deploy intents before effects.
