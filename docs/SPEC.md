# Faro specification

Desired state for Ф3, the walking skeleton. Keep requirement, invariant and scenario ids stable and never reuse retired ids. See `docs/decisions/` for rationale and `.agents/skills/` for domain guidance. Later phases design their contracts and DDL when they start (NFR-23).

## Scope and terms

Faro executes typed tasks through declared stage graphs on subscription CLIs, keeps state in SQLite and takes capacity through its resource broker port.

- **Ф3 exit gate:** three real research tasks complete from execute through vault delivery, one of them with a Faro daemon restart mid-run, and the read-only UI shows their progress and outcomes (ADR 0022). Research has no Internet access. The restricted proxy carries model API and OAuth refresh traffic.
- **Threat model:** A single-user host. The host OS, operator, Faro daemon and model proxy are trusted. Agent processes and their subprocesses run inside the per-run container.
- **Non-goals:** multi-tenancy; cloud sandboxes; speculative merge pipelines; a workflow-engine UI or hand-moved board; free or OpenRouter models for real work; preemption and GPU yield; EASY backfill; weighted-random routing; a unified session format before the raw corpus exists; designing a phase's schemas before it starts.

Terms:
- **Task:** a durable work item (`tasks`), created from `task-spec.v1`. States `queued`, `running`, `blocked`, `done`, `cancelled`, `escalated`.
- **Work type:** a JSON declaration (`config/work-types/<name>.json`, schema `work-type.v1`) of stages, edges, workspaces, permissions, resource profiles, intake rules and aliases. Ф3 ships one: `research`.
- **Role:** an agent-skills manifest (`roles/<id>/role.yaml` at the commit recorded in `config.applied`) plus a `[roles.<id>]` config bridge that supplies the permission ceiling, default model and compatible work types.
- **Stage run:** one execution attempt of one stage (`stage_runs`). States `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed`, `stopped`. Task state and run state are separate; waits are typed reasons computed live, never states.
- **Invocation:** one CLI process inside a stage run (`invocations`), the only record of token usage and exact cost.
- **Capacity:** what a stage run holds from the resource broker, seen as an observation (`waiting`, `held`, `lost` or `ended`, a typed reason, a version, a settled flag) with the adapter's opaque reference `broker_ref`.
- **Event:** an append-only `event.v1` record: 15 **input** kinds and 5 **derived** kinds.
- **Gate:** a typed human-in-the-loop stop (`gates`, `gate.v1`: `decision` or `failure`), never inferred from prose.

## Invariants

- **INV-1** The core is pure. `core/` imports no IO, clock, randomness, network, filesystem, exec, DB, `reflect`, `fmt` or `encoding/json`; `contract` is a validator-free leaf with the same bans. Core uses `time` only through UTC-only symbols (`time.UTC`; `Date` and `ParseInLocation` only with `time.UTC`; no `Now`, timers, `Local`, `LoadLocation`, `Unix*` or `Parse`).
- **INV-2** No regular expressions: no `regexp` import in the module (tests and tools included), no `pattern` or `patternProperties` in any schema (vendored included), no regex-valued lint exclusion, no `LIKE`, `GLOB` or `REGEXP` in SQL. An exception needs Dima's approval in an ADR.
- **INV-3** Fail closed. An unknown enum value (nested ones included), config key, CLI shape or corrupt loaded state stops that decision with an error and never takes a default; a pure aggregate returns exactly `(Output{}, err)`.
- **INV-4** Inbound bytes are decoded strictly: exactly one JSON object, no unknown member at any depth (a stage result body is open in its envelope and is checked against the result schema it names; `roles` map keys are data), member names case-sensitive, no duplicate member, valid UTF-8 without lone surrogates, number literals of at most 32 bytes, at most 1 MiB (a limit can only be lowered; only a `/v1` read answer has its own, ADR 0021), and error messages of at most 256 bytes.
- **INV-5** Contracts have one source, the JSON Schemas in `contracts/`. Go models, the decoder registry, the gate-kind table, the resource profiles, the research constraints and the agent wire copy are generated and committed; a stale or untracked generated file fails `make check`.
- **INV-6** UUIDv7 identifies; it is generated outside the pure core and orders nothing. The writer's `seq` orders events, outbox rows, queues, cursors and fencing tokens. The k-th id derived while applying an input comes from the input's id and one cursor shared by every aggregate and `notify.For`, so a replay is byte-identical.
- **INV-7** All timestamps are UTC from the injected clock. SQLite stores and compares them only in the fixed 30-character form `2006-01-02T15:04:05.000000000Z`, through `store.CanonicalTS`.
- **INV-8** Every schema `number` is an exact `contract.Decimal`; `invocations.cost_usd` is nullable `TEXT`, never `REAL`, and is summed in Go.
- **INV-9** Only the engine writes the database. Each input, with its derived events, state rows and outbox rows, commits in one `BEGIN IMMEDIATE` transaction. Each scheduling decision samples `now`, reads a fresh snapshot, evaluates and applies inside its own transaction; nothing is carried across transactions.
- **INV-10** A read that decides or reports (startup checks, `/v1` reads, waits) runs on one `store.ReadTx` snapshot.
- **INV-11** One `(actor, idempotency_key)` namespace spans the four write endpoints. A replay is resolved before current admission rules; it returns the original outcome (success or mapped error) and a different request under the same key is `409 idempotency_conflict`. A fresh intake rejected before persisting stores nothing and leaves its key unused.
- **INV-12** A recorded cancel wins at the task boundary: when a run with `stop_cause = cancel` or `pending_intent = cancel` ends, its result or failure is stored and the task becomes `cancelled` with no successor, retry or gate.
- **INV-13** A stage's attempts are contiguous `1..N`. A ladder retry is created in the transaction of the failure. A `limit` or `transient` retry, and any run with `resumed_from`, keeps its predecessor's route `(cli, model, effort, account_id)`.
- **INV-14** Nothing is preempted. `pause` level 1 blocks new claims only; a waiting run of a running task is still admitted (FR-76). Level 2 (`drain`, FR-78) also blocks stage admission; it stops no active run. An `agent_slots` limit at or below current use blocks new agent claims and admissions while holders drain. Non-agent delivery can proceed (FR-23).
- **INV-15** At most one gate is open per task. Option semantics come only from the generated `x-faro-gate-kinds` table. Only a stopping (`cancel`) default that needs no human-supplied field applies by itself at a deadline.
- **INV-16** Side effects follow intent, probe, one event: the durable intent precedes the act, an ambiguous outcome is probed, and one event records the result. Discord notifications are the only exception: at least once, no probe, each attempt recorded by `command.finished`.
- **INV-17** Outbox commands run only after a claim through the writer. Startup requeues `dispatched` rows to `pending` keeping `attempts`; dispatch selects and claims `pending` rows only; a `start_job` claim re-checks that its run is `starting` or `running` and has no `stop_job`; `stop_job` never waits behind its run's `start_job` and from its commit alone completes its run; `stage_run.ended` closes every open command of its run.
- **INV-18** A report from a superseded attempt is `event.rejected(stale_attempt)` and changes no state row (the report and its rejection are appended to the event log); a report that does not match its command, or names an unclaimed attempt, writes nothing.
- **INV-19** The intent to request capacity is durable before the first send: the engine marks a port request pending and repeats it under the same `(run, request id)`; an adapter commits its own submit intent in `broker_ref` before its first submit, resolves an ambiguous reply by replay or lookup, and submits anew only after a confirmed answer that the broker never received it.
- **INV-20** Only a confirmed, current answer decides: a reply with the status the broker's contract gives it and a decoded body, asked in the current history generation, and still valid when applied. The port returns anything else as an error.
- **INV-21** A broker history rollback settles every open reservation and abandons every unresolved request of the old history in one transaction; no credential or identifier of that history is used again, and the adapter cancels every admitted request carrying an old credential before it commits.
- **INV-22** Capacity observations are ordered by `(generation, version)`, and a terminal run keeps its settled one. A broker event only triggers a read of the reservation. The event cursor is `(instance_id, seq)` and imports are deduplicated by `(host_id, event_id)`.
- **INV-23** Only a database whose schema matches the embedded migrations starts: a missing or different schema fingerprint, or an inconsistent migration ledger, is refused before any recovery write.

## Design

### Components and boundaries
One Go module and one static binary (`faro serve`, the client commands and `faro worker exec`) over SQLite WAL (`modernc.org/sqlite`), sqlc, goose, generated contract types, `godbus/dbus/v5`, `log/slog` and `testing/synctest`. depguard and forbidigo enforce INV-1 and INV-2.

- `contract` is a leaf that imports no other package. `broker` is the port (`Broker`, its observation types and the `Journal` an adapter writes through) and imports only `contract` from the module. Adapters live under `adapters/`; each is the only importer of its external system's modules.
- Pure packages: `core/task` (task, runs, gates), `core/ops` (switches, alerts, maintenance), `core/queue` (`Evaluate`), `core/graph` (stage graphs), `notify` (`For`). They import `contract`, `broker` and lower `core/*` only.
- Only `engine` writes through `store`, including intents on behalf of `worker` and adapters. An adapter reaches the database only through `broker.Journal`, which `engine` implements; `engine` never imports an adapter, and only `cmd/faro` composes them.
- `api` imports `engine` (submit and reads), `worktype` and `contract/decode` (validation and intake hash). `dispatch` imports `contract` and `store` (outbox API), hands claimed job commands to the worker through an interface, and submits results through an engine callback.
- `worker` imports only `broker`, `contract`, `contract/decode` and `gitx` (the hardened git runner, stdlib only); it reaches the engine, the service manager, the agent runtime, checkouts, role instructions and delivery through its own ports. `adapters/vault` is the Deliverer port's first adapter, built behind `worker.Deliverer` over `gitx`. Nothing imports `cmd/faro`, which alone composes adapters.
- External systems sit behind a Faro-owned port. `go-arch-lint`, `tools/archcheck` and the vocabulary test in `acceptance/boundary/` enforce it and the package edges in `make check`: core, engine, store, DB, API and schemas speak port words only.

### Ports and adapters
Faro owns one port per replaceable dependency, in its own words; only the adapter names the tool, and product names appear only under Adapters (ADR 0030).
- **Broker** (`broker`): capacity for a run and how the run starts inside its hold. Adapters: `none`, `fake`, `adapters/hostres`.
- **Runner**: one agent CLI turn: argv, authentication, stream, usage and transcript. Today the worker's `Process` and `AgentRuntime` ports over `internal/claudecli`.
- **Deliverer**: the destination effect and its receipt, named by the work-type declaration. Vault delivery is its first adapter.
- **ExecutionHost**: where a unit or container runs. Today the worker's `Systemd` port on this host.
- Each port has one conformance suite that every adapter passes and a second adapter (a fake is enough) in `make check`. A real second adapter is built when a real need exists. Notifier and tracker intake follow the same rule when built.

### Events and the pure core
The pure entry points are `task.Apply` (`core/task`), `ops.Apply` (`core/ops`), `queue.Evaluate` (`core/queue`) and `notify.For`; their signatures are in the work-types-and-tasks skill.
`Output` carries the new state, the derived events, the commands and (in `core/task`) `CloseRun`, the directive that the run's open outbox commands close, which the engine persists through `CloseRunCommands`; a refused input returns the state unchanged with one `event.rejected`, an error returns exactly `Output{}`.
- **Input kinds (15), by origin:** API writes `task.submitted`, `task.cancelled`, `gate.answered`, `switch.set`; scheduler decisions `task.claimed`, `stage_run.admitted`, and deadline `gate.answered`/`switch.set` by `system`; worker and dispatch `stage_run.started`, `stage_run.unit_quiesced`, `stage_run.ended`, `command.finished`; broker adapters `stage_run.capacity_observed`; engine `config.applied`, `alert.raised`, `alert.cleared`, `broker.event_imported`. **Derived kinds (5)**, produced only by `Apply`: `task.state_changed`, `stage_run.created`, `gate.opened`, `gate.closed`, `event.rejected`. `x-faro-origin` marks each.
- **Derived ids:** the engine gives each input a fresh UUIDv7; the k-th derived id is a UUIDv7 with the input's `ts` in Unix milliseconds and the first 74 bits of `sha256(input_id_bytes || uint64_be(k))`, with one cursor `k` shared by every aggregate that applies the input and then `notify.For`.
- **Fencing:** a repo-lease fencing token is the admitting event's envelope `seq`, never a payload field.

### Contracts, codegen and strict decoding
JSON Schema draft 2020-12, Ф3 only: the faro schema files, `contracts/api.v1.yaml`, and what an adapter vendors (Adapters). No `next/` directory or other later-phase overlay exists. `$id` is `faro/<name>.v1` in `<name>.v1.json`; a document's `schema` member is `faro.<name>.v1` (API responses `faro.api.v1.<name>`); cross-file `$ref`s use the file name. Examples are `contracts/examples/<name>.json` as `{schema, valid, why?, instance}`, and every `*.invalid.json` must be rejected.

- **Two profiles.** The full profile uses draft 2020-12 with `if/then` per event, command and gate kind; unions are tagged nullable objects (`job.spec {type, agent, deliver}`, edge `to {stage, gate, end}`, `stage_run.ended {state, result, failure}`), never `oneOf`. The agent-facing profile (`x-faro-agent-facing: true`; Ф3 `result.research.v1`) is the intersection of the Claude and OpenAI structured-output subsets: root `type: object`, `additionalProperties: false`, every property required with `["T", "null"]` for optionals, no `oneOf`/`allOf`/`not`/`if`/`dependent*`, no length or numeric bounds, `minItems` only 0 or 1, local non-recursive `$ref`, scalar `enum` only, at most 16 union fields and nesting 10. Faro-produced results (`delivery.v1`) are never output schemas. Every result is revalidated with the full schema anyway.
- **One constraint table.** `internal/contractgen/agent_constraints.go` holds the bounds of agent-supplied fields of `result.research.v1` (question 1..4000 runes, option id 1..64, option label 1..200). The full schema's length keywords are cross-checked against it (unbacked length keywords are refused), and `make contracts` generates from it both `core/task/research_constraints_gen.go` (result and gate-question validation, option-id uniqueness, default membership) and the stripped `contracts/wire/result.research.v1.json` descriptions stating the same limits.
- **Codegen** (`internal/contractgen`, `go-jsonschema` as a `tool` directive): parses schemas with `UseNumber()`, rejects duplicate members (Unicode escapes included), checks fixed gate option enum order against `x-faro-gate-kinds` document order, unwraps required-nullable `anyOf: [T, null]` into pointers, and maps every `"type": "number"` to `contract.Decimal` and `broker_ref` to opaque bytes. `make -s contracts` prints nothing and reproduces every generated output (listed in the contracts-and-codegen skill) from tracked files.
- **Strict decode** (`contract/decode`): `jsonschema/v6` compiled once at `init()` from the schemas exactly as on disk (`decode.SchemaDocuments()`), with `AssertFormat()` and a refusing `UseRegexpEngine`; one validated `UseNumber` token tree; schema defaults applied before typed population; signed zero canonicalised to `0`; input excerpts capped at 64 bytes; and the lexicographically smallest `(instance path, keyword)` error reported, whatever the map order.
- **Formats, without regex:** `uuidv7` for identity ids (`uuid` only for the kernel `boot_id` and CLI session ids), `date-time` with uppercase `T`, trailing `Z`, years `0001..9999` and 0..9 fractional digits, `hostname`, RFC 3986 `uri`, `actor-name` (1..64 characters, at most 255 bytes, no slash, backslash, dot or NUL), and `faro-endpoint` (`unix:///abs/path` or `http://host:port`, declared on disk in `common.v1`). Other syntactic rules (hex SHAs, absolute paths) are Go checks listed in `x-faro-semantic-rules`.
- **Versioning.** Within `v1` only additive changes: a new optional input field (its reader ships before any writer sends it), a new response field, a new `$def`. An unknown input field is an error. A new enum value lands in one commit with the generated types, the migration that widens its `CHECK`, and every switch. Removing, retyping or tightening is a breaking change under "Upgrades".

### SQLite store and ownership
WAL mode, `STRICT` tables, foreign keys on; `faro serve` holds the data-directory lock, so a second writer fails to start. The schema is the goose migrations under `db/migrations/`. `store.MigrateUp` creates the schema only in an empty database and stamps `PRAGMA user_version` with a fingerprint of the embedded migrations (a hash of each migration's name and bytes); `store.MigrateUp` and `store.CheckStartup` refuse any other database before recovery writes (INV-23). The queries in `db/queries/` are bound by sqlc into `store/internal/sqlcgen` and wrapped by `store`, which keeps the generated handle private.

Not tables: config (repos, accounts, roles) lives in memory and is recorded by `config.applied`; agent slots, account concurrency and the vault repo lease derive from active `stage_runs` (the repo lease is two columns plus partial unique index `stage_runs_repo_lease`); deadlines live on their owners; a workspace is `stage_runs.workspace_path`.

Each column group has exactly one writer (NFR-3); the table of tables, column groups, owners and the inputs that change them is in the store-and-migrations skill.

- Every `*_event_id` foreign key is `DEFERRABLE INITIALLY DEFERRED` to `events.id`. Every enum column has a `CHECK` with an `-- enum:` marker that Go tests compare with `contracts/`.
- **Timestamps:** all 22 timestamp columns check `length(c) = 30 AND substr(c, 11, 1) = 'T' AND substr(c, 20, 1) = '.' AND substr(c, 30, 1) = 'Z'`, because mixed-width RFC 3339 strings compare wrongly as text. `store.CanonicalTS` is the only codec for stored values and query parameters, including the nine timestamp-comparing queries `SwitchRows`, `NextDeadline`, `DispatchableCommands`, `HealthCounts`, `LastMaintenance`, `InsightCost`, `InsightRunTimes`, `InsightWaits`, `InsightFailureRate`.
- **Costs:** `invocations.cost_usd` checks `cost_usd IS NULL OR (length(cost_usd) BETWEEN 1 AND 32 AND substr(cost_usd, 1, 1) <> '-')`. SQLite runs no `SUM(cost_usd)`: `TaskTotals` (`stage_runs LEFT JOIN invocations`, so a run without invocations keeps its `running_s`) and `InsightCost` return raw strings that Go sums exactly (`all NULL → null`).
- **Maintenance:** `outbox.not_before` applies to `run_maintenance` and `send_notification`. `core/ops` anchors `not_before = command.finished.ts + gc_every_s|backup_every_s` on every `command.finished` of a `trigger = 'schedule'` row, `ok` true or false; `operator` and `pre_migration` runs never seed the chain. `OpenMaintenance` filters `trigger = 'schedule'`, and partial unique index `outbox_open_scheduled_maint` allows one open scheduled row per kind. An operator-owned timer outside Faro replaces this chain (FR-82).

### Upgrades
Not built yet: `drain`, `superseded` with `faro task resubmit`, and forward migrations at startup (`docs/status.md`, Known defects).

- Drain before replacing the daemon: `pause` level 2 (`drain`) also blocks stage admission of running tasks; a deploy sets it with `expires_at`, waits until no run is `starting` or `running` (at most 30 min), restarts anyway (a run still active ends `lost` and retries) and clears it (ADR 0028).
- A queued task whose pinned work-type version the binary no longer has closes `superseded`; `faro task resubmit <id>` creates the same task on the current version. No code continues an old version's run.
- Finished history is read-only; a reader shows an unknown result shape as raw JSON.
- Applied migration bytes never change. An additive schema change is one numbered forward migration. A breaking change needs the owner's approval each time: a breaking migration, or an epoch reset that drains, keeps the old database read-only beside a fresh one and resubmits the queue.
- A broker contract major is rolled out by draining Faro and upgrading both.

### Write path and scheduler
- **One input, one transaction**, in this order: (1) syntax and schema validation (`422`, consumes no key); (2) inside `BEGIN IMMEDIATE`, `EventByIdempotencyKey(actor_kind, actor_id, idempotency_key)` (returning the event and, through a `LEFT JOIN`, any derived `event.rejected`) for all four write endpoints, before admission rules (`reject_if_paused`) or replay selection: another endpoint's key is `409 idempotency_conflict`, a matched request replays its original outcome; (3) a fresh intake checks aliases, declaration rules, roles and `reject_if_paused` in the transaction, and a failure stores nothing; a fresh non-intake domain rejection commits the input (keeping its key) and the derived `event.rejected` (`causation_id` = input id); an unknown input kind appends only `event.rejected {rejected_kind, schema_invalid}`; (4) append the input (the writer assigns `seq`), run `Apply`, write state rows, append derived events, insert the `Apply` and `notify.For` outbox rows, commit.
- **Internal inputs:** `Submit` takes `stage_run.started`, `stage_run.unit_quiesced`, `stage_run.ended` and `command.finished`, and `SubmitCompletion` an end with the start it owes in one transaction; capacity observations arrive through the capacity pass or the broker journal, and an escalation submits its child in the report's transaction. Original strings are checked for UTF-8 before the first marshal: a bad result body is emptied so the run ends `invalid_output` and the text is never stored; bad text elsewhere is `schema_invalid`. A successful maintenance report must name its command's maintenance kind. A `stage_run.started` reference is matched as a JSON value against the run's current reference and those of adopted observations and resolves to the current one; while the run has a reference, any other is refused; outside a stop, none is taken while a request is out with no reference bound. A rejected input counts in neither `LastMaintenance` nor the task timeline.
- **Run reports** are judged by the writer on current facts, writing nothing for one they no longer allow; a result unfit for its stage counts for nothing under a stop or restart. Only an applied report proves its transition (ADR 0018).
- **Scheduler:** the task aggregate sees one task, so global `pause`, `agent_slots` and account concurrency are decided by `Evaluate` in `core/queue`. Each iteration is one `BEGIN IMMEDIATE` transaction: sample `now`, read the snapshot, evaluate, apply one decision. The engine loops until `Evaluate` yields nothing, then reads `NextDeadline(now)` in that idle transaction and sleeps until the earliest deadline strictly after `now`; a commit of a new input wakes it at once. A decision the owning aggregate rejects rolls back and stops `Run` (no spin). The engine runs its own write transactions one at a time, so they never meet `SQLITE_BUSY`; the dispatch claim also samples its clock inside its transaction.
- **Startup**, after the lock and before dispatch or serving: `store.CheckStartup` inside one `store.ReadTx`, then one transaction running `RequeueDispatchedCommands`. `CheckStartup` refuses, naming every conflicting task and active run: a schema other than the embedded one; a non-terminal task whose `role` or any `repos[]` entry is not configured, or whose stored spec lacks a `repos` array; a queued task whose pinned declaration cannot resolve its execute role; an active execute run whose persisted role is missing or incompatible; a non-terminal route-pinned run whose account is missing or `enabled: false`; a non-waiting execute run without an account; a corrupt backoff retry. Delivery runs and unpinned post-gate or fresh retries are exempt from account rules. Config load also requires a bridge listing the work type for every stage-declared role and unique client token digests.
- **Dispatch:** `DispatchableCommands` and `ClaimCommandAttempt` select `state = 'pending'` only; per-run serialization still checks `p.state IN ('pending', 'dispatched')` with `stop_job` exempt. `ClaimCommandAttempt` re-checks `not_before <= now` (a clock rollback cannot claim early), the seen attempt count, and for `start_job` that the run is `starting`/`running` with no `stop_job`. A successful claim hands the command and its new attempt to the adapter. `HealthCounts` counts due `pending` rows only.
- **Waits:** `GET /v1/queue` and `GET /v1/tasks/{id}` read inside one `store.ReadTx` and call the same `Evaluate`. A live adapter wait sample is attached to `broker_waiting` only while it matches the run's reservation, and is otherwise null, never built from stored columns; it is opaque to Faro. `task.claimed` and `stage_run.admitted` record `waited_s` split into `paused_s`, `retry_backoff_s` and `contention_s`, computed at decision time from durable rows (pause history, kept `retry_after`, waiter creation). An admitted run shows `broker_unavailable` while its request is unanswered, and in `starting` `broker_waiting` while its reservation waits.
- **Deadlines** live on `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after` and `outbox.not_before`; there is no timer table (ADR 0005). An elapsed `retry_after` behind a busy account is never rewritten and never spins.
- **Switch expiry** carries `expires_set_seq` and applies only while that row is active and due; otherwise `event.rejected(invalid_transition)`. An operator replacement earlier than the active switch's creation is `invalid_transition`; one at the same timestamp succeeds.

### Resource broker (port)
Faro asks a broker for the capacity of each stage run and knows it only through `broker`. The config key `broker` selects the implementation: `none` (unlimited, every request held at once) or `fake` (a second in-process one for tests), both wired by the engine, or an adapter (Adapters), wired by the composition root. Changing brokers requires a drain with every reservation settled; Faro hands no reference from one broker to another (X-28).

- **Calls.** `Request {run, request id = start command id, profile}`, `Observe(run, ref)` and `Release(run, ref)` return a confirmed, current observation carrying the reference to use from then on, or an error (`ErrUnavailable` when nothing was decided). A repeated request returns the same reservation; one under which nothing was ever held, with no reference kept, is answered `ended`, settled, without a reference, and only the pending mark is cleared. `Version` grows with every change of one reservation. `ErrRefused` says a request never reported can never succeed: its `starting` run ends `failed(spawn_error)`, the reference kept and marked settled.
- **Launcher.** `Launch(run, argv)` gives the unit of a held run its command line, environment, resource group and what its exit statuses mean before the payload (ADR 0018).
- **Reference.** `broker_ref` is a JSON object the adapter alone writes and reads; Faro stores and returns the adapter's bytes. An adapter may rewrite it with an observation.
- **Engine pass.** `Engine.ReconcileCapacity` requests capacity for a claimed start (`broker_pending` committed first, repeated even after the run stopped wanting it; no first request once `started`), observes open reservations, and releases one (a late grant its run cannot carry included) only once its run is over, or a `stopping` run is recorded quiet. `Run` repeats the pass beside scheduling, every second and on freed capacity. An answer is applied only if the run's reference is still the one asked about and the version is higher.
- **Journal.** An adapter that follows its broker itself writes through `broker.Journal`; every write compares what the caller observed (history generation, reference, cursor) inside one `BEGIN IMMEDIATE` transaction and changes nothing when it moved (ADR 0001). `ConfirmCapacity` publishes a grant while no cancel, reset or observation can commit.
- **Settle rule** (`core/task`): an observation is stored iff none is stored or its `(generation, version)` is higher, except that a terminal run keeps a settled one. In `starting` or `running`, `lost` for any reason but `released` stops the run: `stopping(capacity_lost)` + one `stop_job`. Before its first observation a run accepts one only while its start is unresolved; afterwards only for the same reference.
- **History reset (ADR 0008)** in one transaction: `history_gen + 1`, cursor `seq = 0`, every open reservation observed lost and settled (a recorded cancel still wins), every unanswered request cleared and its `starting` run ended `failed(capacity_lost)`, their `broker_unreachable` alerts cleared, one `broker_history_reset` alert (subject `<host_id>:<history_gen>`). A late reply, event or signal of the old history changes nothing.
- **Events.** The first cursor starts at the broker's head and advances, fenced, for every frame. Only warnings and alerts about Faro's own reservations or host-wide conditions relevant to admission import, once, with a notification. The native kind stays in `broker_ref` (ADR 0031).

### Worker, systemd and run files
- **Paths** derive from the stage-run id `<hex>` (32 hex digits): run dir `run_root/runs/<hex>/` (`0700`), workspace `workspace_root/<hex>/`, unit `faro-R<hex>.service`, `TMPDIR=<temp_root>/t<8 hex>` (first 8 digits of `sha256(stage_run_id || n)`, the supervisor’s short on-disk path for Unix sockets; `.faro-owner` holds the full run id, `0600`; inode-pressure fallback `<run_dir>/tmp`). Agents use bounded container tmpfs. Prepare refuses links except directly under `/` and claims a workspace without replacing another run’s marker. `job.paths.temp_root` is `config.server.temp_root`; only the worker reads `faro-contract.toml` at the run's pin and applies the primary repo's validated `temp_root` (invalid → `protocol_error`).
- **Repo checkout** (ADR 0020, ADR 0031): Prepare clones a missing source at its configured path, fetches the declared remote and branch into a run-private pin ref (over `git_fetch_s` → `git_fetch_timeout`) and gives each attempt a fresh checkout at that pin, independent of the clone's worktree administration. Git ignores user and system config and disables hooks and prompts; only clone and fetch receive the configured trusted credential helper. Pin cleanup is best effort, and startup sweeps leftover pins.
- **Spawn fence.** `dispatch` cancels a running `start_job`'s local context as soon as `stop_job` dispatches. A per-run mutex guards only the `StartTransientUnit` check-and-submit (`ctx.Err() == nil && !stopped`); the adapter writes its grant file in a writer transaction that re-checks the run. After an ambiguous `StartTransientUnit`, nothing assumes absence or relies on exit 77: start and stop reconcile job and unit (`ListJobs`, `CancelJob`, `StopUnit`, `GetUnit`). Unavailable liveness queries keep the run alive and raise `liveness_query_failed`.
- **Unit:** `StartTransientUnit` uses the adapter grant’s placement and environment, `TimeoutStopSec=stop_grace_s` and `RuntimeMaxSec` (→ `budget_exhausted`). The broker launcher confirms the lease before the trusted supervisor starts the attached container inside the unit. The supervisor, Git fetch and delivery, broker calls and result validation stay on the host. The supervisor owns the stall, exit-grace and wall watchdogs. The CLI takes its prompt on stdin and role skills from `<run dir>/cli/skills` (ADR 0029), never the checkout. Every executable the daemon hands to the service manager is an absolute path resolved and checked at startup (ADR 0031).
- **Run-dir files:** `job.json` (Prepare, the `job.v1` payload); the adapter's grant file (written by the adapter, present before `StartTransientUnit`); `<run_dir>/prompt.md` (Prepare; `prompt_sha256` on the run); `temp.json` (repo temp root); `closed.json`; `exec.json` (`worker exec`, pid and start time before the first CLI launch); `inv-<n>.std{out,err}` (raw, `0600`, sha256 and size on `invocations`); `launch.json` (the launcher's exit meanings); `result.json` (validated result, temp + rename); `exit.json` (invocation records and typed failure; watchdog cause `stall|exit_grace|wall`); `manifest.json` (Collect; `faro.run-manifest.v1` = `stage-run.v1` + `faro_revision`, `written_at`, `cli_home`). Startup rewrites a missing or differing manifest.
- **Collection,** first match: a `result.json` fitting its stage; a capacity-loss stop → `capacity_lost`; the payload's typed failure; a cancel stop → `stopped`; the runtime backstop → `budget_exhausted`. With `exec.json` the exit belongs to `faro worker exec`: no `exit.json` or an interrupted one → `lost`, else `protocol_error`. Without it: the launcher's refusal of a lost reservation → `capacity_lost` (once the loss is observed, 30 s at most); its unavailable broker or bad invocation → `spawn_error` (FR-109); a recorded start whose unit is gone → `lost`; else `spawn_error`. A start that ends on a lost reservation accepts an absent grant file (X-22). A failed unit stays loaded (`CollectMode=inactive`) so `GetUnit` still answers with its exit evidence.
- **Daemon start is crash-only**: a later `start_job` attempt closes the run dir and, before stopping anything, looks for a complete valid result, including one written while Faro was down. One beside an inactive unit is collected normally (unreadable: stop first and disregard the result). Otherwise it calls `StopUnit`, awaits an inactive or absent unit, records a due `started` and `unit_quiesced`, and ends with that earlier result, else `failed(lost)`, `error_code` `daemon_restart`; the retry gets a fresh workspace. A `stopping` run stays its stop's. Only the stop of a unit this process submitted uses `ListJobs`; any other, a stop first claimed after a restart included, uses `StopUnit` and `GetUnit` alone.
- **Planned restarts** drain first ("Upgrades").
- **Structured output:** The runner uses native `stream-json` structured output. Faro validates against the stage schema and semantics, may repair once by resuming the confirmed session with typed errors, and ends a second refusal as `invalid_output`. Only typed terminal-event fields classify; without a terminal event, typed stream usage is summed with `partial: true`. The native transcript pointer (`<run dir>/cli/projects/<mangled cwd>/<sid>.jsonl`) records `{path, sha256, bytes, offset_start, offset_end}`, `null` when not found, never a copy. Same-run repair is not cross-run resume.
- **Agent isolation:** Every agent stage run and its repair use one fresh rootless Podman container, started attached inside the lease unit so it inherits the unit's cgroup. Retries get new containers. Fail launch if isolation or lease placement cannot be verified. Run non-root, with capabilities dropped, no new privileges, a read-only digest-pinned image and bounded tmpfs. Mount the independent checkout according to stage permissions, the private `<run dir>/cli` read-write with its selected skills read-only, and the restricted model proxy socket; other run files stay with the supervisor, carried over the `podman exec` streams. Disable networking; the trusted proxy carries model API and OAuth refresh traffic only (ADR 0026). The account token reaches only the turn's `podman exec` environment (ADR 0029). The CLI's web tools are denied on every turn until research gets a controlled fetch tool. Containers are named by run id and removed before start and on recovery.
- **GC:** raw CLI logs after `cli_log_retention_days` (≥ 30); run dirs and workspaces after retention, never a `run_dir` while SQLite shows an open reservation or unanswered request; any temp or workspace dir whose `.faro-owner` names a terminal run (crashes before `job.json` included; remove linked registrations for legacy checkouts); `deliveries/<hex>` only once its task is terminal. Manifests are never touched.

### Vault delivery (the first Deliverer adapter)
Under the lease of the stage's `deliver_repo`, `deliver(vault)` runs as a unit of the `light` profile with the latest succeeded non-deliver result copied verbatim into `job.v1`, so GC of that run's dir never breaks a pending delivery.
1. **Preflight, no remote mutation:** read and validate `origin/main:faro-contract.toml` (invalid → `failed(protocol_error)`). If `<delivery_dir>/intent.json` exists, reuse its `path`; otherwise compute `<notes_dir>/<created date>-<slug(title)>-<task_seq>.md`. `slug` is a zero-regex rune function: lowercase, Russian `а–я`/`ё` transliterated to ASCII, keep `[a-z0-9]`, collapse other runs to `-`, trim `-`, cap at 64 ASCII characters, fallback `note`. Validate the candidate `ref` (≤ 471 UTF-8 characters so `path@sha` fits the 512-character `outcome.delivery_ref`; valid `rel_path` and agent text; invalid → `failed(invalid_output)`) and the front matter (invalid → `rejected(front_matter_invalid)`).
2. **Intent before push:** commit blob `B` onto tip `T0` as commit `C`, write and fsync `<delivery_dir>/intent.json {ref, expected_old: T0, commit: C, path: P, blob: B}`, then `git push --porcelain`.
3. **Probe after ambiguity:** fetch `origin/main`. If `git merge-base --is-ancestor C origin/main` succeeds or `P` already holds `B`, return `delivered {ref: P, commit: C, blob: B, recovered: true}` without pushing. If `P` holds another blob, `rejected(path_exists)`. If the remote is unreachable during the probe, `failed(unreconciled)` → `failure` gate.
4. **Non-fast-forward:** fetch, recommit onto the new tip, rewrite `intent.json`, up to 3 retries (4 push attempts), then `rejected(push_raced)`. A server refusal is `push_refused`.

`<delivery_dir>` is `deliveries/<32 hex of task id>`, shared by every deliver run of the task; the path and bytes are pure functions of the job (`research` result, `task_seq`, `title`, `created` = task creation time) and `notes_dir`, so a retry across midnight or a `notes_dir` change reuses the first path.

### Recovery summary
| Side effect | Durable intent | Probe after ambiguity | Single event |
|---|---|---|---|
| Capacity request | `broker_pending`, or the adapter's intent in `broker_ref` | replay or lookup under the same identity | `started(broker_ref)`, or null only on a confirmed never-received |
| Unit start | `start_job` row, `job.json`, `exec.json` before the CLI | `ListJobs`/`GetUnit` + run dir; after a restart the run dir, else stop | `started` if prepared, one `ended` once inactive |
| Cancel in `starting` | `stop_job` row (blocks the `start_job` claim) | resolve the request, `started` if prepared, job and unit to inactive, `unit_quiesced`, release | `ended(stopped)` |
| Capacity loss | `stopping(capacity_lost)` + `stop_job` | `StopUnit` to inactive; a valid result in grace is still stored | the stop's `ended(failed: capacity_lost)` or `ended(succeeded)` |
| Vault push | validated `ref` and front matter + `intent.json` | fetch + ancestor or blob probe | `ended(succeeded: delivery)` or `failed(unreconciled)` |
| Notification | `send_notification` outbox row | none (at least once) | `command.finished` |

### API

- **Reads (7 route patterns):** `GET /v1/tasks`, `GET /v1/tasks/{id}` (timeline, stage runs, usage, capacity, gates, live waits, totals, `parent_task_id`, `rerun_of_task_id`), `GET /v1/stage-runs/{id}`, `GET /v1/queue` (queued tasks and every active run, `retry_backoff` included), `GET /v1/events?since=<seq>`, `GET /v1/insights/{cost|time|failure_rate}`, `GET /v1/health`. Keyset paging on writer `seq`, no `OFFSET`. Transcripts and raw CLI logs are never served.
- **Read budget** (ADR 0021): a read answer is at most 64 MiB (`decode.MaxReadAnswerBytes`), one constant for server and client. An events page ends early where the next event would not fit and the reader continues from `last_seq`; any other answer over the budget is `internal`. The read client follows no redirect.
- **Writes (4):** `POST /v1/tasks`, `POST /v1/tasks/{id}/cancel`, `POST /v1/gates/{id}/answer`, `POST /v1/switches` (`pause` 0/1/2, where 2 is `drain` per FR-78; `agent_slots` 0..64 or null). Each needs its permission (`submit`, `answer_gates`, `control`).
- **Callers** (ADR 0024): a same-UID Unix peer without an `Authorization` header acts as the configured owner actor with every permission; a presented header must be exactly one valid bearer; another UID gets 403. The server sets the peer marker from the connection and drops any client copy. The socket is `0600` (0177 umask) in a directory only the daemon user can write, held by a lock file beside it. TCP, only on loopback when `server.http_listen` is set, takes bearer clients alone. `GET /v1/health` takes no credential.
- **CLI:** one command table drives dispatch and help; bare `faro` prints help and only `faro serve` starts the daemon. `task submit`, `task create` and `gate answer` always use the Unix socket; reads go to `FARO_URL` with `FARO_TOKEN` when set, else to the socket.
- **Rejection mapping** (`api-write.v1` `x-faro-http-status`): `unknown_entity` → `404 unknown_task` (cancel) or `404 not_found` (gate answer); `invalid_transition` → `409`; `not_allowed_actor` → `403`; `gate_closed` → `409`; `unknown_option` → `422`; `schema_invalid` → `422`; `paused` → `409`; `idempotency_conflict` → `409`. A replayed rejection is never `200`.

## Adapters

### hostres
`adapters/hostres` implements the port for `hostres`, the broker of Linux hosts (config `broker: hostres` with a `[hostres]` table); no other package imports its modules. Faro is a `work` client of tenant `faro`. The working map and the requirements Faro relies on are in the hostres-adapter skill.

- **Pin.** `contracts/hostres/v1/` is vendored byte for byte at tag `v0.9.0` = `cb1d39798c0ba615d9f4ac192df618a90ca47d06` (contract content 2.0.1, wire 1.0; `contracts/hostres/PIN.json`; `go.mod` requires the tag; re-vendoring is a copy plus a new pin in one commit). Statuses per error code, versions, exit codes and limits come from the module's exports, never from copies. Another contract major than the pin (wire header or health's content version) is incompatible: health red and no new request. The broker's mode comes only from its config; Faro never assumes one.
- **Reference.** `broker_ref` is `{request_id, session_id, request, lease_id, seq, slice, view}`: the submit intent, then the lease and its latest view. The stored request is replayed unchanged. Profiles: `agent` = 1 CPU token, 3072 MiB; `light` = 1, 512; class `work`, GPU `none`, `wait_timeout_s: null`, `max_hold_s` = wall budget.
- **Status mapping**, only here: `queued` → `waiting`; `granted` → `held`; draining or terminal → `lost` with the end reason as port reason, `client_release` → `ended(released)`; an unknown state on an otherwise valid view → `lost(unknown)`, unsettled. Settled = terminal.
- **Sessions file** (`sessions_file`, `{current, retiring[], history_gen}`, `0600`, temp + rename + fsync), one mutex. Same-UID client socket, `bind_peer=false`, TTL `session_ttl_s` (default 300), heartbeat every TTL/3, resume with the stored pair. On `session_ended`, `current` moves to `retiring[]`. A retiring session is dropped only when no submit holds it and no run's reference needs it (unresolved intent or unsettled lease). A corrupt file fails closed.
- **Confirmed answers (ADR 0006).** An unreadable reply, a missing secret, an alert write or a merely stored grant decides nothing; a refusal can reject a command but proves neither absence nor an ending. A grant is handed off (`lease.json {session_id, request_id, lease_id, seq, slice}` replaced inside `ConfirmCapacity`) only when this process read it in the current history from the current session.
- **`reconcileIntent`** (ADR 0006), on `start_job`, `stop_job`, `Recover` and port calls, capped backoff, no retry or time bound:
  1. While session `S` is current: replay the stored submit (`request_id` = the `start_job` id).
  2. Once `S` ended or is retiring: look up by request with `S`'s secret.
  3. Transport error, timeout, `5xx` or undecodable error: keep the state (`broker_unavailable`), raise `broker_unreachable` (subject = run) after `alert_after_s`.
  4. A view: record it, then create `lease.json` if it does not name this lease. A draining or terminal lease takes the loss path without spawning; a stop releases `abandoned` while `S` is current.
  5. A confirmed `404 unknown_lease`: on start move the intent to a new session and resubmit; on stop clear it.
  6. A definitive `4xx` (a code under a status the contract gives it): keep the intent and raise `broker_contract`. A refused submit fails `spawn_error` (through the port: `ErrRefused`). A refused lookup proves nothing about the request: it settles nothing, and the port answers `ErrUnavailable` and looks it up again.
- **Watcher and events.** Only the watcher long-polls a recorded lease; an event only triggers `GET /v1/leases/L`. Observations are keyed `capacity:<generation>:<lease>:<rev>`. An answered read clears the run's outage alert.
- **History reset** triggers: `410 cursor_unknown`; a lower `rev` followed by a health instance differing from the previous accepted view’s label or, if unlabeled, the startup instance; `404 unknown_lease` for a recorded lease; a lease answered under another session or request; `404 unknown_session` on heartbeat. The session keeper alone resets: withhold secrets, cancel admitted requests, reset through the journal, drop every session.
- **Launcher and worker.** Units run `hostres exec`, through the absolute executable resolved at startup, in the grant's slice with its environment, from a grant `Launch` reads anew. Exit `ExitLeaseLost` (77) → `capacity_lost`; `ExitUnavailable` (69) and `ExitUsage` (2) → `spawn_error`, release `abandoned`.
- **Gates of P-1** (hostres acceptance lists at the pinned tag): H1, step 1 contract test; H3, step 3 slots daemon and Go client (S-2e, S-5 to S-7, S-10, S-11 without `draining`, S-12, S-13 steps 1–3, S-14); H4, step 4 cgroup mode on fakes and `hostres exec` (S-1 step 3, S-2a–d, S-3, S-4, S-8, S-9, S-11, S-13, S-15, unleased GPU scanning, throttle warnings, same-boot manager reset); H5, step 5 `realproc` on the host (S-2a, S-2b, S-15 step 3, S-1 step 3 with `hostres run`) and an installed service whose health is `ok`. H5 gates Faro's host runs and the kill matrix. An upstream pass does not discharge Faro's own run against that broker.

### Claude CLI, Podman and systemd
- **Runner.** `internal/claudecli` holds the Claude CLI protocol, shared by `adapters/claude` (a host process) and `adapters/podman` (a container turn) (ADR 0025). The account is an owner-only `token_file`: the runner validates it when `faro serve` starts and again before each turn, while `config` checks only that the path is absolute; its value goes only to the turn's environment. The model proxy's allowlist (`api.anthropic.com`, `platform.claude.com`) is a code constant.
- **systemd.** `adapters/systemd` speaks the user D-Bus session bus, dialled lazily and redialled when found closed; every call, the handshake included, is bounded by `timeouts.systemd_s` under the caller's deadline. The daemon passes its isolation settings (image, proxy socket, instance and deployment ids) in each unit's environment; a per-data-directory `deployment-id` file keeps the deployment id stable across daemons. The payload re-derives its placement from `/proc/self/cgroup` and checks the grant's slice and its own unit name before any Podman command.
- **Composition.** On Linux with broker `hostres`, `faro serve` composes these adapters and schedules runs. With broker `none`, or on another platform, it serves intake and reads and schedules nothing.

### Read-only UI
The UI (ADR 0022) is served by `faro serve` under `/ui/` over the `/v1` reads only and embedded by HQ behind its own login; HQ never decodes Faro's payloads itself. Its look follows HQ's design tokens, copied rather than shared. Not built yet.

## Functional requirements

### Intake and write identity
- **FR-1** `faro task create` accepts a `task-spec.v1` JSON; a spec that fails schema validation or the declaration's intake rules is rejected with typed errors (`422`), storing nothing and consuming no key.
- **FR-2** HTTP intake `POST /v1/tasks` runs the same validation; the CLI writes only through this API on the Unix socket.
- **FR-3** Every write endpoint validates syntax and schema first, then runs the shared `EventByIdempotencyKey` lookup inside `BEGIN IMMEDIATE` before admission rules or replay selection. Intake replay compares `submit_sha256` (sha256 over the RFC 8785 form of the caller's request, before alias expansion and defaults): same hash returns the existing task (`200`, unaffected by a later pause), a different one is `409`. Non-intake replay compares the caller-supplied identity `(kind, target_id, caller_fields)`, ignoring server-generated fields such as `switch_id`: mismatch `409`, matched acceptance `200 {replayed: true}`, matched domain rejection the mapped error.
- **FR-110** An edge may end a task by `escalate {work_type, reason}`: the parent becomes `escalated` and, in the same transaction, one child is submitted (key `escalation:<parent>`) with the target's current declaration, `parent_task_id` and `spec.escalation {reason, last_result}` (the full typed result), copying the request without role override or `reject_if_paused`. The parent stays terminal; a task never changes work type; an explicit rerun is a new intake naming `rerun_of_task_id` and, for an escalated one, its child as `parent_task_id` (else `schema_invalid`; unknown id → `unknown_task`; a client-supplied `escalation` is `schema_invalid`). A declaration is refused when the target is unknown, cannot take everything the source takes (workspace slots, options, acceptance minimum) or the escalations form a cycle. A target that cannot take the child at run time fails the whole report, writing nothing.

### Task lifecycle
A `running` task always has a current stage run (`waiting`, `starting`, `running` or `stopping`), retries included. There is no `triage` and no auto-reclaim.

| From | Input | Guard | To | Derived and commands |
|---|---|---|---|---|
| — | `task.submitted` | spec and intake rules valid | `queued` | `enqueue_seq` = input seq |
| `queued` | `task.claimed` | not paused, agent slot free, `stage` = `current_stage` (entry when unset) | `running` | `stage_run.created` at `current_stage` |
| `queued` | `task.cancelled` | — | `cancelled` | — |
| `running` | `stage_run.ended` (any state) | recorded cancel (`stop_cause = cancel` or `pending_intent = cancel`) | `cancelled` | result or failure stored first; no successor, retry or gate (checked before the rows below) |
| `running` | `stage_run.ended(succeeded)` | edge to stage, end or gate | `running` / `done` / `blocked` | `stage_run.created` / outcome / `gate.opened` |
| `running` | `stage_run.ended(succeeded)` | edge to `escalate` | `escalated` | child `task.submitted` in the same transaction (FR-110) |
| `running` | `stage_run.ended(failed)` | ladder retries, or exhausted or breaker | `running` / `blocked` | `stage_run.created` (attempt + 1, `retry_after` if waiting) in the same transaction / `gate.opened(failure)` |
| `running` | `task.cancelled` | run `waiting` (any kind) | `cancelled` | run → `stopped(cancel)` in the same transaction; no command |
| `running` | `task.cancelled` | run `starting`, or interruptible `running`/`stopping` | `running` | run → `stopping(cancel)` + `stop_job`; `cancelled` at `ended` |
| `running` | `task.cancelled` | run `running`/`stopping` and not interruptible (`deliver`) | `running` | `pending_intent = cancel`, applied and cleared when the run ends |
| `blocked` | `gate.answered` | option effect `resume` / `cancel` | `queued` / `cancelled` | `gate.closed(resolved)`; resume targets the gate's run stage and takes the answer's `seq` as `enqueue_seq` |
| `blocked` | `task.cancelled` | — | `cancelled` | `gate.closed(cancelled)` |
| `done`, `cancelled`, `escalated` | anything | — | unchanged | `event.rejected(invalid_transition)` |

A task already cancelling refuses another `task.cancelled` (`invalid_transition`); an interruptible run in `stopping(capacity_lost)` takes `stop_cause = cancel` without a second `stop_job`.

### Gates and notifications
- **FR-66** A gate (`decision` or `failure`) has a kind, a question (1–4000 runes), options (ids 1–64 runes, labels 1–200 runes), a default option, allowed actors, context and an optional deadline. It opens only from a typed input. The actors come from config `gates.allowed_actors.{decision,failure}` (free names under the `actor-name` rule), are stored on the gate at opening, and a human answer from anyone else is `not_allowed_actor`. Under the shipped `agent_default: true` policy a `decision` gate may set `default_option = "cancel"` outside the agent's options only when the work type sets `decision_auto_default: true` (shipped `research` sets `false`). An agent option id follows the `common.v1` key rule and never equals a fixed option id of its kind. `extend_budget` needs `extend_budget_s` (60..86400) and no other option may carry it (`schema_invalid`, gate stays open). A deadline exists only for an applicable stopping default; at it a scheduler decision answers with the default as actor `system`.
- **FR-68** Gate openings, accepted alert changes, imported broker warnings and switch expiry produce `send_notification` commands built by pure `notify.For`, with the input's timestamp and id and the shared id cursor; operator switch writes, rejected inputs and an empty target produce none. Each delivery attempt's result is a `command.finished` input. Gate answers arrive through the CLI and Discord via `POST /v1/gates/{id}/answer`.

### Work types, roles and `research`
- **FR-11** Declarations are validated against `work-type.v1` and the loader rules (unreachable stages, unknown outcomes, missing edges, terminal outcome mismatch, duplicate aliases across files, file name = name, keys following the `common.v1` key rule, a gate edge only from an outcome carrying its kind's context, the escalation rules of FR-110) at startup; any invalid declaration stops startup.
- **FR-12** A task pins its work type's name, version (`1..2^53-1`) and the SHA-256 of its RFC 8785 canonical JSON at intake; later declaration changes do not affect it.
- **FR-13** A new work type SHALL need only a declaration, a result schema, a role and tests. The declaration pins its stage guidance and delivery target; contract generation supplies the result validator, and decoding validates a result once. Core and DDL name neither individual work types nor their result schemas.
- **FR-14** A genuinely new execution primitive (a stage kind) needs an enum value and a `StageAdapter` in `worker` (prompt, output contract, invocation kind), and an external tool behind it needs a port adapter; an unhandled kind fails the `exhaustive` lint, which ignores `default` branches.
- **FR-15** `research.execute` uses the read-only `research` role. Work type `research` (aliases `research.repo` [1 repo], `research.multi` [≥ 2 repos]) runs `execute` (`ro`; `result.research.v1`: `done` → `deliver`, `blocked` → `decision` gate) then `deliver` (vault lane; `delivery.v1`: `delivered` → `done(delivered)`, `rejected` → `failure` gate).
- **FR-19** Role manifests (`roles/<id>/role.yaml` and its ordered instruction files at the pinned commit) plus the `[roles.<id>]` bridge are validated at load: in-repository relative instruction paths, regular files only, no `null` entries, `status: active`. A task naming an unknown or incompatible role is rejected at intake.
- **FR-20** A stage's effective permission is the work-type stage permission (`ro`, `web`) intersected with the role ceiling. No agent stage gets push, deploy, docker mutations, sudo or writes to a live checkout.
- **FR-21** The worker assembles the prompt in fixed order (stage preamble from the contract, role instructions, stage instructions, task brief and `AC-n` list, typed stage inputs, the pinned revision of each source checkout); its SHA-256 and the agent-skills commit are stored on the run. Role and stage text resolve at the job's own pinned agent-skills commit and `(work_type, version, stage)`, failing closed on a tuple without guidance.
- **Workspaces** for 0 / 1 / ≥ 2 repos: `dir` (empty) / `ro-main` / `ro-main-set`. Repo checkouts are independent, pinned and mounted read-only for read-only stages. A deliver stage's workspace is `dir`: its Deliverer fetches, commits and pushes directly in the target repo's clone, with no checkout of its own (ADR 0032).
- **Resource profiles** (`work-type.v1` `x-faro-resource-profiles`, generated): `execute` uses `agent`, vault `deliver` uses `light`. A profile names a stage's whole need, with the wall budget as the longest hold; the adapter maps it to resources, and a start job carries it.

### Scheduling, capacity, routing and retries
- **FR-22** Order is priority class (`p1`, `p2`, `p3`), then FIFO by `enqueue_seq`; aging raises a waiter one class per `aging_s`, never into `p1`. Queued tasks and waiting agent runs compete in one order.
- **FR-23** No claim or agent admission makes active agent runs exceed effective `agent_slots` (config `1..64`; switch override `0..64`, `null` = config). An override below current usage is accepted and blocks new claims and agent admissions (`agent_slots` wait) while active runs drain; at `0`, non-agent stages (`deliver`) continue and consume no slot.
- **FR-25** At most one run per repo holds the repo lease (Ф3: `deliver` on its declaration's `deliver_repo`, `second-brain` for `research`); its fencing token is the admitting `stage_run.admitted` envelope `seq`; a result for a non-holder or older attempt is rejected. A deliver admit requires its `deliver_repo`'s repo lease and a null route.
- **FR-26** Every queued task and active run exposes typed waits (`paused`, `priority`, `agent_slots`, `account_busy`, `retry_backoff`, `repo_lease`, `broker_unavailable`, `broker_waiting`) from one snapshot by the same `Evaluate` used for scheduling, each wait valid against `api-read.v1`.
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
| `stalled`, `lost`, `spawn_error`, `git_fetch_timeout`, `capacity_lost` | execute: resume the session (`resumed_from`, pinned) up to `resume_attempts` (2) times, then one fresh session (not pinned) briefed from the last typed result, then gate; deliver: one new attempt (probe first), then gate |
| `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` | `failure` gate at once |

A pinned `limit` or `transient` retry inspects `attempt - 1` only; a session resume follows `resumed_from` (a corrupt pointer to an older attempt is accepted residual risk, X-12). Fresh session-loss retries and runs after a gate resume are not pinned. A waiting backoff retry with a missing predecessor or a null predecessor route fails closed.

### Capacity, cancellation and recovery
- **FR-40** Every stage run takes its whole need from the broker through the port and starts its unit only while the broker confirms the reservation held; for agent stages, the supervisor starts the container inside the confirmed lease unit. A lost reservation stays charged as the broker defines while Faro stops the unit to inactivity.
- **FR-41** While the broker is unavailable no new run starts (`broker_unavailable`), runs with an unanswered request keep their state with that wait (and `broker_unreachable` after a fixed time), running units continue, and following resumes afterwards.
- **FR-99** The request is identified by the run and its `start_job` id, durable before the first send (INV-19) and reconciled until answered. A run executes at most once.
- **FR-100** Cancelling a `starting` run ends its reservation and emits `stopped(cancel)` even if no unit existed. After cancel nothing claims `start_job` or submits a unit; one submitted earlier may run until the stop drains it. Prepared metadata (unit, run dir, temp dir, `broker_ref`) precedes `unit_quiesced`. Proposed (later): one-shot payload admission asked by the wrapper; deferred (Pareto): a new authenticated wrapper→daemon channel.
- **FR-101** In `starting` or `running`, a lost observation (settle rule) triggers `stopping(capacity_lost)` + `stop_job`; no new attempt starts until the old unit is inactive. Release follows quiescence: a normal completion's end (at a daemon start too) proves it; a `stopping` run is released only after `unit_quiesced` (closed run dir, no submission or job, unit not active) and then ends once it neither holds nor awaits capacity.
- **FR-104** An adapter validates what it sends against its broker's pinned contract; inbound data reaches Faro only as the port's typed observation, event reference and opaque wait sample, unknown values becoming `unknown`.
- **FR-107** A run's `stage_run.ended` closes every open outbox command of that run in the same transaction: the reporting command `done`, the others `cancelled`.
- **FR-108** Within one history an adapter keeps what it needs to reach a reservation until it is settled or confirmed never received; a lost but unsettled one is watched until settled. The grant file is written before unit start.
- **FR-109** The launcher's exits map to `capacity_lost` for a refused reservation and `spawn_error` for an unavailable broker or a bad invocation, never `lost`, releasing the reservation.
- **FR-42** [owner: broker] Reservations queue by class, then FIFO; the broker publishes wait reasons and attribution, and Faro attaches matching live wait detail.
- **FR-43** [owner: broker] CPU is shared by `cpu.weight` (idle CPU bursts).
- **FR-44** [owner: broker] The GPU is an exclusive grant; no holder yields, freezes or is preempted.
- **FR-45** [owner: broker] Reservations are kept alive by a heartbeat and fenced by a token; settled ones carry usage and waits.
- **FR-46** [owner: broker] Without cgroups the broker serves the same API in slots mode.

### Worker execution and capture
- **FR-28** Agents run only through official CLIs on subscription credentials supplied by the runner from its token file (`claude` in Ф3). Automation Ansible pins CLI versions, never Faro; a runner CLI version that differs from the tested one raises `cli_untested_version` and the run records `cli_version_untested`.
- **FR-29** The CLI uses its native schema flag (`--json-schema`). Faro validates against the stage contract and allows one repair by resume before `invalid_output`.
- **FR-30** `auth` and `limit` use typed terminal-event fields. `transient` awaits a fixture. A typed outcome takes precedence over watchdog failure, then `protocol_error`.
- **FR-36** A fresh launch gets a candidate session id. Resume requires a runner-confirmed, durably recorded session id.
- **FR-37** The stall watchdog inside the unit stops a run with no CLI event for `stall_s` (`stalled`); a process outliving its terminal event by `exit_grace_s` is killed; both survive Faro restarts.
- **FR-38** The wall budget counts only `running` time and is configured per tier (`S`, `M`, `L` each at most 604800 s, the longest hold a broker is asked for).
- **FR-58** Mount run checkouts read-only for read-only stages. Exclude live checkouts from the container. A detected write to the read-only run checkout ends the run as `permission_violation`.
- **FR-87** A stage run is a serialisable `job.v1` carrying every worker input (the worker reads no config and no DB), executed through the `Worker` interface (local worker only in Ф3).
- **FR-95** Every invocation's stdout and stderr are saved byte for byte in the run dir before decoding.
- **FR-96** Each run records a pointer to the CLI's native transcript (`path`, `sha256`, `bytes`, `offset_start`, `offset_end`), never a copy; not found is `null`.
- **FR-97** Each run writes `faro.run-manifest.v1` atomically at Collect and at its terminal state; manifests hold no message text.
- **FR-98** Usage is stored per invocation with the CLI's reported model.
- **FR-65** A deliver stage's Deliverer puts the stage result at its `deliver_repo`'s lease; the vault adapter validates note front matter against `faro-contract.toml` before pushing.
- **FR-102** Delivery path and note bytes are pure functions of job inputs and `notes_dir`; the intent, probe and retry rules are those of "Vault delivery" above.

### Read API, observability and maintenance
- **FR-70** All state changes are events in `event.v1`; each input appends itself and its derived events in one transaction.
- **FR-71** The per-task stage timeline (states, run time, wait time per run) is computed from events only.
- **FR-72** Tokens and exact decimal `cost_usd` are stored per invocation and summed in Go per run, stage and task (`all NULL → null`); usage without a terminal event is summed from typed stream events and marked `partial: true`. The adder guards huge scientific exponents (X-18).
- **FR-73** Saved queries (`cost`, `time`, `failure_rate`) are served by `GET /v1/insights/{name}`; each decision's wait counts once.
- **FR-74** The read API is versioned (`/v1`, 7 reads and 4 writes), schema-pinned, and the event log is readable by seq (`since=`).
- **FR-75** Config with an unknown key, a type error, a duplicate identity, an invalid path, key or digest fails load and stops startup; omitted nullable settings are null; `broker` is required, an adapter's settings are required exactly when it is selected, and `gates.allowed_actors` is required.
- **FR-76** The global `pause` switch at level 1 stops claims (not waiting runs' admission) and at level 2 (`drain`, FR-78) admission too, with actor, reason and optional `expires_at`; queued tasks show `paused`; intake queues by default and `reject_if_paused` opts out on fresh keys only.
- **FR-80** `/v1/health` reports DB, engine lag, due outbox rows, next deadline, broker (reachable, compatible, health, since, opaque detail), runner CLI versions, disk, last GC and backup, open alerts and `broker_warnings_24h`.
- **FR-81** Health degradations raise and clear typed alerts through `notify`; open alerts are unique by `(kind, subject)` and clearing needs an open alert id. Broker warning and alert events about Faro's own reservations or admission-relevant host conditions are imported once by `(host_id, event_id)`, notified, never left open; the first cursor starts at the broker's head and commits with each frame; an unknown cursor triggers a history reset and a re-read from the start.
- **FR-82** Online SQLite backup runs daily by default and before each migration, scheduled by an operator-owned timer outside Faro; a restore check verifies integrity and the event count.
- **FR-83** GC applies the rules of "Worker, systemd and run files" on the same external schedule; each run is recorded.
- **FR-84** Every switch stores actor, reason and optional `expires_at`; expiry reverts to the default through `switch.set {cause: expired, expires_set_seq}` naming the row it expires (never a newer row) and notifies.
- **FR-90** Logs are one JSON object per line on stderr (journald) with `ts`, `level`, a fixed `msg` code and, where they apply, `seq`, `task_id`, `stage_run_id`, `command_id`.
- **FR-91** Claim and admit decisions record wait splits computed from durable rows only; a claim counts the overlap of its wait with historical pause rows, a stage admission counts zero pause; broker queue wait comes from the run's settled observation; detail per reason stays in the adapter's reference.
- **FR-93** Each run stores the latest accepted capacity observation, ordered by `(generation, version)` and fenced against `broker_cursor.history_gen`, keeping a settled one on a terminal run; only runs with a reference and an unsettled observation are watched; `/v1/health` shows broker health.

## Non-functional requirements
- **NFR-1** No decision from free text: no decision reads a prose field; tool output is parsed only from machine formats (JSON, `--porcelain`, `-z`, JUnit XML).
- **NFR-2** Contracts have one source; Go types, UI TypeScript types and wire schemas are generated (INV-5).
- **NFR-3** The schema is relational; no KV table; each column group has one writer. Every schema change is a new numbered forward migration and applied migration bytes never change (INV-23, "Upgrades").
- **NFR-4** Fail closed (INV-3, INV-4).
- **NFR-5** Transitions are idempotent by event id, command id + attempt, `(generation, version)`, SHA or boot id; never by time window or id order.
- **NFR-6** The pure core rule (INV-1), enforced by depguard, forbidigo and `go list -deps` tests.
- **NFR-7** `exhaustive` (`default-signifies-exhaustive: false`) passes on every state and kind switch.
- **NFR-8** Tests are deterministic (fake clock, ids, CLI, broker, git remote). A fake of an external protocol replays a capture recorded from the real producer; wall time is only a liveness bound. Ordinary Linux tests can launch a private slots broker. Agent CLIs, transient units and real cgroups require `realproc`. Git-creating tests isolate git (`GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, empty `core.hooksPath`).
- **NFR-9** Only the Faro daemon writes the DB; a second writer fails to start (the data-directory lock).
- **NFR-10** Size budget: at most 2000 lines per package and 80 lines per function; phase 4+ feature briefs name a kill metric and date (a checkpoint to discuss, not a removal rule).
- **NFR-11** `kill -9` of Faro at any point never duplicates a state-mutating side effect (intent → probe → one event); Discord notifications are the at-least-once exception. A restart retries what it cannot collect.
- **NFR-12** Timestamps are UTC from the injected clock; order comes from writer `seq` (INV-6, INV-7).
- **NFR-13** Every file Faro writes that another process reads uses temp file + rename (+ fsync for intents and adapter credentials).
- **NFR-14** Faro deletes files only inside Faro-owned roots, never paths read from tool output, and never mounts or writes a host CLI account home.
- **NFR-15** Every subprocess and network call has an explicit timeout from config.
- **NFR-16** Faro code holds no repo-specific rule; per-repo behaviour comes from `faro-contract.toml` (`repo-contract.v1`, read from `origin/main`).
- **NFR-17** One static binary (`CGO_ENABLED=0`) for `linux/amd64` and `linux/arm64`.
- **NFR-18** Raw CLI streams form a replay corpus pinning classification (non-regression enforced from Ф4).
- **NFR-19** No regex anywhere (INV-2).
- **NFR-20** Identity ids are UUIDv7 generated outside the pure core; systemd unit names use 32 hex digits, never dashed UUIDs.
- **NFR-21** Native transcripts and raw CLI logs are `0600` in `0700` dirs and never served by the API, UI or Discord.
- **NFR-22** Retention: events, stage runs, invocations and manifests forever (backed up); raw CLI logs at least 30 days; journald by host policy.
- **NFR-23** Contracts, declarations and DDL hold only the current phase; later phases design their schemas, enums and migrations when they start, so no change is repeated for machinery that has no caller.

## Delivery rules
- **Real runs first.** A capability counts as delivered once a real task exercises it on the host and its evidence is in `docs/status.md`; the integrated kill matrix follows.
- **Review bar.** Every finding names the reachable actor or input under the single-user threat model and whether it blocks the phase exit; other findings are dropped. Reachable silent corruption is always fixed. A class that recurs across two consecutive reviews or fix chains stops patching for a design review (ADR 0011).
- **Recorded fakes.** A fake of an external protocol replays a capture from the real producer, recorded by a command the brief names (NFR-8).
- **Test budget.** Test code stays proportionate to the code it covers; tests are named by observable behaviour and never assert documentation text; a structural test is added only for a recurring class.
- **Authorship.** Acceptance tests come first from a separate run, and tests, code and review come from different model families (ADR 0013).

## Acceptance scenarios
Each scenario is pinned by an acceptance suite and reruns integrated on the host (P-2). Core-level variants are pinned where noted.

### Uncertain start
- **G-1a** A fast unit exits before `started` commits, then a restart: `started(recovered, process: null)` + `ended(succeeded)`; CLI count 1.
- **G-1b** Restart with a live unit and no result: stop, `unit_quiesced`, `ended(failed: lost, daemon_restart)`, release, attempt 2.
- **G-1c** Restart with a grant file and no submission: never submitted; as G-1b.
- **G-1d** The payload began (`exec.json`) and vanished across a restart: `ended(failed: lost)` + attempt 2 in one transaction; never two live units.
- **G-1e** A deliver push reply is lost and the remote is unreachable during the probe: `ended(failed: unreconciled)` → `failure` gate; no second push.
- **G-1f** A superseded attempt reports late: `event.rejected(stale_attempt)`, the run unchanged; the same report from the current attempt is applied.
- **G-1g** Restart before or after `started`: a complete result fitting its stage is collected, else as G-1b; one `started`, one terminal event.
- **G-1h** A lost submit reply and expired adapter credentials across restart: the lookup returns the ended reservation → the stop's `started` + `ended(failed: capacity_lost)` + settled observation + attempt 2 (never replaying the request under new credentials); variant never-received: the intent moves and submits once.
- **G-1i** A lost submit reply while Faro stays up: the adapter spawns on the replayed answer, holds `starting` with `broker_unavailable` and an alert while unreachable, yields to `stop_job` on cancel, or the stop emits `started` + `ended(failed: capacity_lost)` if its credentials expired.

### Cancel while queued or starting
- **G-2** Cancel while the request waits: `stopping(cancel)` + `stop_job` at once; `started(recovered, process: null)`, `unit_quiesced`, release, `ended(stopped)`, both commands closed; capacity freed later spawns no unit. Core level: the stop handler's `started` records the prepared run with the resolved reference, or null when the request never landed, and `ended(stopped)` cancels the task and closes the run's commands.
- **G-2b** The stop resolves the request before `started`, releasing after quiescence (never `started` with a null reference if the request landed). A late unit is refused by the closed run dir or launcher; one that entered earlier is drained. Fault variant: a crash after the grant file and before `started` → the restart's `stop_job` reuses it, emits `started` once and does not replay the submit.
- **G-2c** A crash right after cancel commits: the restart runs `stop_job` and never dispatches `start_job`.
- **G-2d** Cancel when held and confirmed: the unit stops, the release follows quiescence, `ended(stopped)` (or `succeeded` with a valid result in grace); the settled observation is stored.
- **G-2e** Faro down past the broker's expiry before `started`: the stop reads the ended reservation with the old credentials, never replays under new ones, drops them only after the settled observation is stored; variants `e2` (lost submit reply recovered by lookup), `e3` (never received → `started(null)` + `ended(stopped)`), `e4` (old credentials are kept across restarts until every request resolves).
- **G-2f** Cancel commits between dispatch selection and claim (pending, and crash-requeued `dispatched`): `ClaimCommandAttempt` affects 0 rows, the attempt count is unchanged, no IO for `start_job`, and the next pass dispatches the `stop_job` once.
- **G-2g** A `StartTransientUnit` D-Bus timeout while Faro stays up: the start path reconciles `ListJobs`/`GetUnit` (follow, collect, or `spawn_error` once confirmed absent); the stop path cancels or reconciles the in-flight job and stops the unit, and `unit_quiesced`, release and `ended(stopped)` wait until no job is in flight and the unit is inactive.

### Vault push recovery
- **G-3** Commit `C` pushed, crash before `result.json`, another commit lands: the run ends `lost`; the next attempt fetches, sees `C` an ancestor of `origin/main`, and reports `delivered {ref: P, commit: C, blob: B, recovered: true}` without pushing again.
- **G-3b** No `intent.json` written: pushes once (`recovered: false`).
- **G-3c** Retry across UTC midnight: same path and bytes (from task `created`), no second push.
- **G-3d** The target path holds a different blob: `rejected(path_exists)` → `failure` gate.
- **G-3e** `main` moved before the push: fetch, recommit, rewrite `intent.json`, up to 3 non-fast-forward retries (4 push attempts), then `rejected(push_raced)`.
- **G-3f** The execute run dir is already collected: the deliver job carries the stored `research` result and reads nothing from it.
- **G-3g** `notes_dir` changes before a retry: the first path is read from `intent.json`, never re-derived.

### Capacity loss and settled observations
- **L-1** The broker expires a running reservation : `lost(expired)` → `stopping(capacity_lost)` + `stop_job` → `ended(failed: capacity_lost)` only after unit inactivity, then attempt 2, unless a restart ended the run first (G-1g).
- **L-2** Crash after SIGTERM: `stop_job` attempt 2 sees the unit inactive; one terminal event.
- **L-3** A valid result written in grace after `capacity_lost`: the claimed stop's `ended(succeeded)` keeps the result on the run, and in that transaction `deliver` attempt 1 is created and the task stays `running`. Core level: `CloseRun` names the reporting command (`done`; every other open command of the run `cancelled`). Engine level: `CloseRunCommands` persists that closure, the `start_job` `cancelled`.
- **L-3b** A recorded cancel wins even if a valid result arrives in grace: result stored on the run, task `cancelled`, no deliver, retry or gate; variants `b2` (failure in grace), `b3` (non-interruptible deliver with `pending_intent = cancel`), `b4` (cancel while already `stopping(capacity_lost)`).
- **L-4** The stall watchdog fires: `exit.json {watchdog: stall}` → `ended(failed: stalled)`; across a restart `lost`.
- **L-5** A stale grant at spawn: the launcher refuses, no `exec.json`, `failed(capacity_lost)`, CLI count 0.
- **L-6** A settled observation arrives in `stopping` before `ended`: stored; `ended` does not overwrite it; a replay of the same version or a lower one changes nothing; the run shows its usage and `waited_ms`.
- **L-7** The operator revokes the reservation: `stopping(capacity_lost)`, the refusal handled, settled observation stored.
- **L-8** A broker event about a run's reservation triggers a read even with a long poll outstanding; the event payload is never stored. The read lost observation stops a `starting` run (`stopping(capacity_lost)` + one `stop_job`); a duplicate reply of a surviving older poll adds no second stop. Failed-read variant: the stored observation stays untouched and a later poll stores it.

### Core, cursor and deadline cases
- **R-1** Cancel during `limit` backoff: attempt 2 exists waiting with `retry_after = resets_at`; the cancel stops it at once (`stopped(cancel)`, no command), the task is `cancelled`, and nothing is admitted at `retry_after`.
- **R-2** Cancel of a waiting `deliver`: `stopped(cancel)` at once, no `pending_intent`, no command, task `cancelled`; a later stale admit is refused, so no push.
- **R-3** The launcher reports an unavailable broker → `failed(spawn_error)`, never `lost`, unless a restart ends the run first; the reservation is released.
- **R-4** A broker database restore (unknown cursor): history reset (R-9), events re-read from the start, deduplicated by `(host_id, event_id)`; `/v1/health` stays yellow while the `broker_history_reset` alert is open (any open alert is yellow); Faro is green once that alert is cleared and no other check fails or alert is open. Ops rule: restore the broker DB only while Faro is stopped.
- **R-5** Relevant one-shot broker warnings: one `broker.event_imported` and one notification each, no open alert, `broker_warnings_24h` incremented.
- **R-6** An unknown input kind: only `event.rejected {rejected_kind, schema_invalid}` is appended; no outbox row.
- **R-7** Crash after the temp dir and `.faro-owner`, before `job.json`: attempt 2 reuses the dir; GC reclaims it after the run is terminal.
- **R-8** A gate deadline passes while Faro is down: the first scheduling pass submits `gate.answered(cancel)` by `system`; the task is `cancelled` and the gate resolved; a second pass answers nothing more.
- **R-9** A broker history rollback loses every reservation (the one-transaction effects of "History reset"): `history_gen` rises by one; every holding, waiting and unanswered run takes the `capacity_lost` path (a holding run is `stopping` while its unit lives); one `broker_history_reset` alert; the adapter starts over and re-reads events from the start; a late reply of the old history cannot hand off a grant or change an observation; subject to the ladder and a recorded cancel, each affected run gets one retry. Core level (settle rule): the first observation in the new generation is stored whatever its version, a late old-generation one and a replay are ignored, a lost one stops a running run, and a terminal run keeps its settled one.
- **R-10** An elapsed `retry_after` behind a busy account does not mask a later gate deadline: no decision at the retry deadline, `NextDeadline(now)` is the gate (strictly after `now`, no spin), the engine sleeps until it and closes the gate while the retry stays waiting with its `retry_after` kept (engine loop); a later admission carries the full backoff and contention split (pure evaluator).
- **R-11** A stale `switch.set {cause: expired, expires_set_seq}` after an operator replacement: `event.rejected(invalid_transition)`, the newer row stays (pinned at the `core/ops` boundary; prevented on the engine path by one transaction).

### Plan gates
- **P-1** Faro's host runs against a broker start only after that broker passes its acceptance gates at the pinned version (Adapters), the same list Faro's prerequisite check runs.
- **P-2** Every scenario reruns integrated on the host in the kill matrix.

## Later phases and reserved ids
Designed when each phase starts (NFR-23); v2 is built directly, without migration waves or shadow mode. **Ф4:** `dev.repo-lite` (branch, `make check`, human merge), then `dev.repo` with cross-family test author, implementer and reviewer, untouched `acceptance/` and a spec-and-tests gate; more runners through the Runner port; quota pools; hold, steer, typed comments and writable workspaces. **Ф5:** shuffler v1 and Hermes Kanban retire, the HQ Agents tab moves to `/v1`, Discord intake. **Ф6:** `micro`, `dev.multi`, remote workers.

Reserved requirement ids (not designed in Ф3):
- **FR-4** Ф4: task dependency DAG with cycle rejection.
- **FR-5** Ф4: `dependency_failed` gate on a failed or cancelled parent.
- **FR-6** Ф4: typed task comments.
- **FR-7** Ф4: `steer` comments (at most 3 per run, from allowed human actors).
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
- **FR-48** Ф6 (owner: broker): admission charging measured usage.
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
- **FR-78** Next: `drain` (pause level 2) for planned restarts, as in "Upgrades".
- **FR-79** Ф4: stopped-daemon self-deploy with verification.
- **FR-85** Retired: no bulk import of Kanban cards; open cards are closed or moved one by one before Kanban retires.
- **FR-86** Ф5: move `kanban.db` consumers to the Faro API before Kanban retires.
- **FR-88** Ф6: remote `faro worker` on Linux (a broker) or macOS (Faro slots).
- **FR-89** Ф6: worker heartbeat TTL expiry → `lost`.
- **FR-111** Ф6 (proposed): trackers such as Jira are I/O adapters behind a port (issue → task; status, PR link back); Faro owns state.
- **FR-112** (proposed): `server.auth = "none"`, only on a loopback or Unix listener; a foreign `Host` or cross-origin write still fails.
- **FR-92** Ф4: per-pool quota time series.
- **FR-94** Ф4: `GET /v1/routing`.
- **FR-103** Ф4: deploy intents before effects.
