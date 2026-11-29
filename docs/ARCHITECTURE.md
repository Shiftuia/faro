# Faro architecture

Self-sufficient architecture of Faro (**Ф3** walking skeleton, post-H2e hardening). Built as one Go module and one static binary (`CGO_ENABLED=0`, `faro serve|task|worker|admin`) over SQLite WAL (`modernc.org/sqlite`), `sqlc`, `goose`, generated contract types, `go-systemd` D-Bus, `log/slog`, and `testing/synctest`.

---

## 1. Components, lifecycle ownership, and dependency boundaries

Ports-and-adapters layout with a pure core. `go-arch-lint` enforces package edges; `depguard` and `forbidigo` ban `regexp` across the entire module (tests included, NFR-19) and ban `os`, `os/exec`, `net`, `io/fs`, `database/*`, `reflect`, `fmt`, `encoding/json`, `time.Now`, `math/rand`, and `crypto/rand` in `core/*` and `contract` (NFR-6, D-079). Core `time` usage is restricted symbol by symbol to UTC-only operations (`time.UTC`; no `Local`, `LoadLocation`, `Unix*`, or `Parse`, D-086).

| Package | Owns | May import (besides allowed stdlib) |
|---|---|---|
| `contract` | Validator-free Go models, typed enums, `Decimal`, generated gate/profile tables | `github.com/Shiftuia/hostres/contractv1/types` only (closure: `{contractv1/enum, contractv1/types, contract}`, zero stdlib) |
| `contract/decode` | Strict draft 2020-12 decoder, 52-key registry, embedded compiled schemas | `contract`, `github.com/Shiftuia/hostres/contractv1`, `jsonschema/v6` |
| `core/task`, `core/ops`, `core/queue`, `core/graph` | Pure aggregate `Apply` (task/runs/gates; switches/alerts/maintenance), unified `Evaluate`, stage-graph evaluation | `contract`, lower `core/*` |
| `worktype` | Byte-only declaration loader, cross-file alias checks, RFC 8785 canonical JSON SHA-256 | `contract`, `contract/decode`, `core/graph` |
| `engine` | Single write loop, `IDSource`, injected clock, deadline wake-up, generation fencing | `core/*`, `store`, `notify`, `contract`, `contract/decode`, `clock` |
| `store` | DDL (`goose`), `sqlc` queries, `store.ReadTx`, `store.CanonicalTS`, outbox | `contract` |
| `dispatch` | Executes outbox commands, manages per-run cancel contexts, submits result inputs | `contract`, `store` (outbox API), `worker`, `notifyout` |
| `api` | CLI verbs, HTTP `/v1` handlers (Unix socket peer + token auth) | `contract`, `contract/decode`, `worktype` (canonical intake hash), `engine` (submit), `store` (read), `core/queue` (read waits) |
| `notify` | Pure `For(input, derived) []Command` | `contract` |
| `worker` | Executes one `job.v1`: `Recover`, `Prepare`, `Run`, `Attach`, `Stop`, `Collect`, `StageAdapter` | `runner`, `workspace`, `roles`, `leases`, `vault`, `contract` |
| `runner` | `claude` adapter: argv, stream decode, repair turn, terminal classification | `contract`, `clock`, `sysexec` |
| `roles` | `role.yaml` at `config.applied` commit + `[roles.<id>]` bridge → prompt bytes | `contract` |
| `workspace`, `vault` | Read-only worktrees (`dir`, `ro-main`, `ro-main-set`); vault `deliver` lane (`worktree`) | `contract`, `gitx`, `clock` |
| `leases` | `hostres.v1` client over pinned contract: `sessions_file`, `reconcileIntent`, watcher, history reset, SSE subscriber; its durable reads and fenced writes are the `leases.State` port, satisfied by `engine` (D-128) | `contract`, `clock`, `github.com/Shiftuia/hostres/contractv1` |
| `health` | Health checks | `contract`, `store` (read), `leases` |
| `notifyout` | Discord adapter | `contract` |
| `gitx`, `sysexec`, `clock` | Subprocess/time primitives, every call with explicit config timeout | stdlib only |

Nothing imports `cmd/faro`. Only `engine` writes through `store` (including persisting submit intents on `stage_runs` for `worker`/`leases` via the single-writer loop). Edge packages obey the table strictly: `api` imports `engine` (write submit), `worktype` and `contract/decode` (request validation and hashing), `store` (read), and pure `core/queue` (read-side waits); `dispatch` imports `store` (outbox API), `worker`, and `notifyout` (submitting results via an engine callback). Worker and external adapters (`runner`, `roles`, `workspace`, `vault`, `leases`, `notifyout`) never import `core/*`, `engine`, or one another—`worker` alone composes its adapters, and `health` reads `store` and `leases`.

### Pure core interface and event separation
```go
func Apply(s State, in contract.Event, ids IDSource) (State, []contract.Event, []contract.Command, error)
func Evaluate(snap Snapshot) (*Decision, WaitMap)
```
- **Disjoint origins (`x-faro-origin`):** 14 **input** event kinds arrive from outside core (API writes: `task.submitted`, `task.cancelled`, `gate.answered`, `switch.set`; scheduler decisions: `task.claimed`, `stage_run.admitted`, plus deadline `gate.answered`/`switch.set` by `system`; worker/dispatch: `stage_run.started`, `stage_run.ended`, `command.finished`; leases: `stage_run.lease_observed`; engine: `config.applied`, `alert.raised`, `alert.cleared`, `hostres.event_imported`). 5 **derived** kinds are produced only by `Apply`: `task.state_changed`, `stage_run.created`, `gate.opened`, `gate.closed`, `event.rejected`.
- **Deterministic IDs & fencing:** the engine assigns each input a fresh UUIDv7; the `k`-th ID created while applying that input is derived from it (UUIDv7 using input `ts` and the first 74 bits of `sha256(input_id || k)`), with one cursor `k` shared across every aggregate that applies the input and then `notify.For`. Writer `seq` orders events, outbox rows, queues (`enqueue_seq`), cursors, and repo-lease fencing tokens (taken from the admitting event's envelope `seq`, never carried in a payload).

### `StageAdapter` boundary
Adding a declaration built from existing stage kinds requires only `config/work-types/<name>.json`. Adding a new stage kind adds an enum value (`exhaustive` checks every switch) and an adapter in `worker`:
```go
type StageAdapter interface {
    Kind() contract.StageKind
    ValidateDecl(contract.StageDecl) error
    Prepare(ctx context.Context, j contract.Job) (Prepared, error)
    Collect(ctx context.Context, p Prepared) (contract.StageResult, error)
}
```

---

## 2. Schemas, strict decode, codegen, and pinned broker types

JSON Schema draft 2020-12 in `contracts/` is the single source of truth (15 Ф3 schema files + `api.v1.yaml` + vendored `hostres.v1`, 21 files). No `contracts/next/`, `db/queries/next/`, `config/work-types/next/`, or second migration may exist before its phase starts (NFR-23, G-16).

### Two profiles and tagged payloads
- **Full profile:** full draft 2020-12 (`if/then` for per-kind event/command payloads and gate options). Unions use tagged nullable objects (`job.spec {type, agent, deliver}`, edge `to {stage, gate, end}`, `stage_run.ended {state, result, failure}`) rather than `oneOf`, which avoids generator and CLI limitations.
- **Agent-facing wire profile (`x-faro-agent-facing: true`; Ф3: `result.research.v1`):** intersection of Claude and OpenAI Structured Outputs subsets (`type: object` root, `additionalProperties: false`, every property required with `["T", "null"]` for optionals, no `oneOf`/`allOf`/`not`/`if/then`, no length/numeric bounds, `minItems` only 0 or 1, local non-recursive `$ref`, scalar `enum`, ≤ 16 union fields, nesting ≤ 10).
- **Single-table parity (`internal/contractgen/agent_constraints.go`, D-111, H2c/H2e):** full `contracts/result.research.v1.json` enforces Unicode rune length keywords (`1..4000` question, `1..64` option ID, `1..200` option label) cross-checked against `researchAgentFieldConstraints` (while verifying unbacked fields carry no length keywords). From that single table, `make contracts` generates both `core/task/research_constraints_gen.go` (used exclusively by result and gate-question validation, including option-ID uniqueness and default membership) and the stripped `contracts/wire/result.research.v1.json` descriptions stating the same limits.

### Codegen, strict decoding, and exact decimals
- **Tooling:** `github.com/atombender/go-jsonschema` (`v0.24.1`, Go `tool` directive, `--only-models --tags json --disable-omitempty`), `github.com/santhosh-tekuri/jsonschema/v6` (`v6.0.3`, compiled once at `init()` from `contracts/embed.go` with `AssertFormat()` and a refusing `UseRegexpEngine`), HQ TypeScript via `json-schema-to-typescript` 16.x.
- **`internal/contractgen`:** parses schemas with `UseNumber()` (exact 64-bit bounds, `version` max `9007199254740991`), rejects duplicate JSON member names (including Unicode escapes), verifies fixed gate option enum order against `x-faro-gate-kinds` document order, stages normalized schemas into `$TMPDIR`, unwraps required-nullable `anyOf: [T, null]` into typed pointers, maps every `"type": "number"` by AST type to `contract.Decimal`, maps hostres `$id`s to `github.com/Shiftuia/hostres/contractv1/types` (`LeaseRequest`, `UsageSummary`), and generates:
  - `contract/types_gen.go` (zero stdlib),
  - `contract/gate_kinds_gen.go` (from `gate.v1` `x-faro-gate-kinds`; no hand-written gate option literals in `core/`),
  - `contract/resource_profiles_gen.go` (from `work-type.v1` `x-faro-resource-profiles`: `agent` = `work`/1 CPU/3,072 MiB/GPU `none`; `light` = `work`/1 CPU/512 MiB/GPU `none`),
  - `contract/decode/registry_gen.go` (52-key kind→payload registry, failing on mismatch),
  - `core/task/research_constraints_gen.go`,
  - `contracts/wire/result.research.v1.json`.
- **Strict single-pass decode (`contract/decode`):** `readBounded` enforces a lowerable **1 MiB** cap; `parseStrictObject` builds one validated `UseNumber` token tree rejecting duplicate keys, invalid UTF-8, lone surrogates, trailing RFC 8259 bytes, and number literals over **32 bytes**; applies schema defaults before typed population; canonicalises signed zero (`-0`, `-0.000e+2` → `0`); caps escaped input excerpts at **64 bytes** and total errors at **256 bytes**; reports the lexicographically smallest `(instance path, keyword)` error deterministically (D-105).
- **On-disk formats (zero regex):** `format: uuidv7` for identity IDs (`format: uuid` only for kernel `boot_id`), `date-time` requiring uppercase `T`, trailing `Z`, and years `0001..9999` (0..9 fractional digits on wire), `hostname`, RFC 3986 `uri`, and `faro-endpoint` (`unix:///abs/path` or `http://host:port`, declared on disk in `common.v1` with no in-memory schema rewrite; `decode.SchemaDocuments()` exposes compiled schemas).
- **Exact `contract.Decimal`:** validator-free named string preserving validated JSON numbers verbatim (`2^53+1`, `1e400`, exact fractions) with zero-import `MarshalJSON`/`UnmarshalJSON`.
- **Hostres pin & projections:** `contracts/hostres/v1/` is vendored byte for byte at tag **`v0.6.0`** = **`397845db22b7d20b1702f0225838380ba3aa39a5`** (D-130) (`contracts/hostres/PIN.json`), where `hostrestypes.LeaseRequest` marshals `wait_timeout_s: null` explicitly (`common.v1#/$defs/hostres_lease_request` keeps `required: ["wait_timeout_s"]`). Outbound requests validate against the pinned schema; inbound data is stored only via Faro projections (`hostres_lease`, `hostres_wait`, `hostres_event_ref`) dropping unknown fields and mapping unknown enum values (and unknown `wait_ms_by_reason` keys) to `unknown`. Offline pin tests verify SHA-256 and module byte parity; `TestHostresCheckoutDrift` checks `~/dev/hostres` when present (pinned drift fails; unrelated HEAD drift skips).
- **Regeneration gate (`scripts/check.sh`, H2c):** runs `make -s contracts`, requires empty output, compares `git diff` on tracked generated paths before vs. after (accepting fresh matching unstaged outputs while failing on any regeneration diff), and fails on untracked generated outputs (`*_test.go` exempt).

---

## 3. SQLite ownership, transactions, exact values, event log, and outbox

SQLite runs in WAL mode with `STRICT` tables; `faro serve` holds an exclusive lock file so only `engine` writes (NFR-9). Schema: `db/migrations/0001_init.sql` (10 tables, one `goose` migration for Ф3). Until the first deployment there is no upgrade path (D-133): `store.MigrateUp` creates the schema only in an empty database and stamps `PRAGMA user_version` with a fingerprint of the embedded migrations; it and `store.CheckStartup` refuse any other database before recovery writes. Queries: `db/queries/queue.sql` (20 queries), `db/queries/read_api.sql` (18 queries) and the writer queries of steps 6 and 7 in `db/queries/write.sql` (26) — **64** `sqlc` queries total.

### Tables (10) and single-owner column groups
Not tables: config (repos, accounts, roles) lives in memory recorded via `config.applied`; agent slots, account concurrency, and the vault repo lease are derived from active `stage_runs` (repo lease = two columns + partial unique index `stage_runs_repo_lease`); deadlines live on owners; workspaces are `stage_runs.workspace_path`.

| Table | Column group | Owner | Mutating inputs |
|---|---|---|---|
| `events` | all (`seq` AUTOINCREMENT) | engine | every input and derived event |
| `outbox` | row insert | aggregate `Apply` or `notify.For` | causing input |
| `outbox` | `state`, `attempts`, `dispatched_at`, `done_at`, `result_event_id`, `cancelled_by_event` | engine | `RequeueDispatchedCommands` at startup; `ClaimCommandAttempt` before IO; `command.finished`; `CloseRunCommands` on `stage_run.ended` |
| `work_types` | all | engine on config load | `config.applied` |
| `tasks` | identity, `submit_sha256`, `spec_json`, `title`, class, tier, role, `primary_repo`, `created_at` | `core/task` | `task.submitted` |
| `tasks` | `state`, `pending_intent`, `outcome_*`, `current_stage`, `enqueued_at`, `enqueue_seq`, `updated_at`, `closed_at` | `core/task` | `task.claimed`, `task.cancelled`, `stage_run.ended`, `gate.answered` |
| `stage_runs` | identity (`task_id`, `stage`, `kind`, `attempt`, `created_seq`, `resumed_from`, `retry_after`) | `core/task` | inputs deriving `stage_run.created` (incl. ladder retry in failure tx) |
| `stage_runs` | routing (`resolved_*`, `account_id`, `route_source`, `role`, `repo_lease_*`) | `core/task` | `stage_run.admitted` (fencing token = envelope `seq`) |
| `stage_runs` | preparation (non-hostres: `unit`, `run_dir`, `workspace_path`, `temp_dir`, `pid`, `pid_start_time`, `boot_id`, `session_id`, `cli_version*`, `prompt_sha256`, `agent_skills_commit`, `started_at`) | `core/task` | `stage_run.started` (from `start_job` or `stop_job`) |
| `stage_runs` | hostres submit intent (`hostres_session_id`, `hostres_request_id` while `hostres_lease_id IS NULL`) | `engine` (single writer on behalf of `worker`/`leases`, outside event log; D-123) | persisted before first `POST /v1/leases`, updated to `S2` on confirmed `404` start retry, or cleared on confirmed `404` stop |
| `stage_runs` | hostres lease identity (`hostres_lease_id`, `hostres_lease_seq`, `hostres_slice`, final `hostres_session_id`/`hostres_request_id`) | `core/task` | `stage_run.started` records full ref; a pre-`started` `stage_run.lease_observed` may populate `(hostres_lease_id, hostres_session_id)` first (`hostres_lease_seq` stays NULL until `started`, which must then match per D-101/D-108) |
| `stage_runs` | hostres view projection (`lease_json`, `lease_gen`, `lease_rev`) | `core/task` (fenced by `engine` against `hostres_cursor.history_gen` → `UpdateStageRunLease`) | `stage_run.lease_observed` (highest `(history_gen, rev)`, preserving terminal views on terminal runs) |
| `stage_runs` | end (`state`, `failure_*`, `stop_cause`, `ended_at`, `running_s`, `transcript_*`, `result_*`, `routing_key`, `tree_sha`) | `core/task` | `stage_run.ended`, `task.cancelled`, `stage_run.lease_observed` |
| `invocations` | all (`cost_usd` exact `TEXT` decimal) | `core/task` | `stage_run.ended` (`invocations[]`) |
| `gates` | all | `core/task` | `gate.opened`, `gate.answered`, `task.cancelled` |
| `switches` | all | `core/ops` | `switch.set` (operator or `expired` naming `expires_set_seq`) |
| `alerts` | all | `core/ops` | `alert.raised`, `alert.cleared` (health checker; `leases` for the two hostres kinds, D-129) |
| `hostres_cursor` | `instance_id`, `seq`, `history_gen`, `rescan_needed`, `updated_at` | engine | `InitHostresCursor`, fenced `RebindHostresInstance` + `AdvanceHostresCursor` (every advance runs both), fenced `ResetHostresHistory`, `MarkHostresRescanComplete` |

All `*_event_id` foreign keys are `DEFERRABLE INITIALLY DEFERRED` referencing `events.id` (`UNIQUE`), keeping state rows, events, and outbox rows replayable and atomic within one transaction. Every enum column carries a `CHECK` with an `-- enum:` marker checked against `contracts/` by Go tests (no `LIKE`, `GLOB`, or regex in DDL).

### Canonical 30-char UTC timestamps and exact `TEXT` costs (H-1, H-2, SQL-7, SQL-8)
- **Why fixed 30-char UTC:** mixed-width RFC 3339 strings fail lexical SQLite comparisons because ASCII `'.'` (`0x2E`) < `'Z'` (`0x5A`), causing `NextDeadline(wholeSec)` to miss a deadline at **`t + 1 ns`** and breaking `.5Z` vs `.50Z` equality.
- **Enforcement:** all 22 timestamp columns in `0001_init.sql` enforce `length(c) = 30 AND substr(c, 11, 1) = 'T' AND substr(c, 20, 1) = '.' AND substr(c, 30, 1) = 'Z'`. `core/task` canonicalises every emitted timestamp to `2006-01-02T15:04:05.000000000Z`. Step 5's `store.CanonicalTS` is the sole codec for stored timestamps and query parameters across all **nine** timestamp-comparing queries: `SwitchRows`, `NextDeadline`, `DispatchableCommands`, `HealthCounts`, `LastMaintenance`, `InsightCost`, `InsightRunTimes`, `InsightWaits`, `InsightFailureRate`.
- **Exact decimal `cost_usd`:** `invocations.cost_usd` is nullable `TEXT` (`CHECK (cost_usd IS NULL OR (length(cost_usd) BETWEEN 1 AND 32 AND substr(cost_usd, 1, 1) <> '-'))`), preserving `0.000000001`, `2^53+1`, and `1e400` verbatim. SQLite runs no `SUM(cost_usd)`: `TaskTotals` (using `stage_runs LEFT JOIN invocations` so 0-invocation runs keep `running_s`, with step 12 reading the task-wide `running_s` once) and `InsightCost` return raw strings summed in Go with exact decimal arithmetic (`all NULL → null`; step 12 must guard huge scientific-notation exponents per `X-18`).

### Transactional write path, outbox, and maintenance cadence (H-5, H-6, H-7, SQL-6, SQL-9, SQL-10)
- **One input = one `BEGIN IMMEDIATE` tx:**
  1. Syntax/schema validation (`422`, consumes no key).
  2. Unified `EventByIdempotencyKey(actor_kind, actor_id, idempotency_key)` (returning `e.id, e.seq, e.kind, e.task_id, e.payload_json, r.payload_json AS rejected_payload_json` via `LEFT JOIN` on derived `event.rejected`) across **all 4 write endpoints** before admission rules (`reject_if_paused`) or replay selection (D-121). Cross-endpoint reuse → `409 idempotency_conflict`; matched accepted/rejected replays return original outcome (`200` or mapped `api-write.v1` HTTP error, never `200`).
  3. Fresh intake checks aliases, declaration rules, roles, and `reject_if_paused` atomically in the transaction (pre-persist failures store nothing). Fresh non-intake domain rejections commit both the input (retaining `idempotency_key`) and derived `event.rejected` (`causation_id = input.id`). Unknown input kinds (R-6) append only `event.rejected {rejected_kind, schema_invalid}`.
  4. Append input (writer assigns `seq`), run `Apply`, write state rows, append derived events, insert `Apply` + `notify.For` outbox rows, commit.
- **Startup requeue & pending-only dispatch:** at startup (after `lock_file`, before `dispatch`), one transaction executes `RequeueDispatchedCommands` (`dispatched → pending`, preserving `attempts >= 1` so crashed starts run `Recover`). `DispatchableCommands` and `ClaimCommandAttempt` operate on `state = 'pending'` only, preventing live `dispatched` rows from starving `LIMIT` or being re-claimed; per-run serialization (`NOT EXISTS`) still checks `p.state IN ('pending', 'dispatched')`, with `stop_job` exempt (X-2). `ClaimCommandAttempt` atomically re-checks `not_before <= now`, so a clock rollback cannot claim early, and on `start_job` verifies the run is `starting`/`running` and has no `stop_job` (V-10). `stage_run.ended` closes every open command of its run (`CloseRunCommands`: reporter `done`, others `cancelled`). `HealthCounts` counts due `pending` rows only.
- **Maintenance cadence:** `outbox.not_before` and `command.v1` allow `not_before` on `run_maintenance` and `send_notification`. `core/ops` anchors `not_before = command.finished.ts + gc_every_s|backup_every_s` on **every** `command.finished` of a `trigger = 'schedule'` row (both `ok: true` and `ok: false`); `operator` and `pre_migration` runs never seed the scheduled chain. `OpenMaintenance` filters `trigger = 'schedule'`, and partial unique index `outbox_open_scheduled_maint` enforces at most one open scheduled row per maintenance kind (`gc`, `backup`).

---

## 4. Scheduler, read snapshots, route/config checks, and deadline computation

- **One snapshot and one decision per writer turn (D-114):** because `core/task.Apply` sees only one task aggregate and cannot enforce global `pause`, `agent_slots`, or `account.max_concurrent`, each scheduling iteration runs inside one `BEGIN IMMEDIATE` transaction: `readSnapshot(now) → core/queue.Evaluate(snap) → apply decision` (no buffering of multiple decisions across transactions). `now` is sampled inside each transaction and never carried to the next (D-127). The engine loops until `Evaluate` yields no decision and calls `NextDeadline(now)` in that idle transaction. Its own write transactions run one at a time, and the dispatch claim also samples its clock inside its transaction.
- **Unified read snapshots (D-114, D-121):** `GET /v1/queue` and `GET /v1/tasks/{id}` execute all SQLite reads inside one `store.ReadTx` (`BEGIN DEFERRED`) snapshot and call the same pure `core/queue.Evaluate(snap)` to produce typed waits (`paused`, `priority`, `agent_slots`, `account_busy`, `retry_backoff`, `repo_lease`, `hostres_unavailable`, `hostres_queued`). Live `hostres_wait` samples from `leases` carry `(lease_id, history_gen)` and are attached (`wait.hostres = sample`) only when queued and matching the snapshot row's `(hostres_lease_id, history_gen)` (and `lease_gen` when non-null); otherwise `wait.hostres = null` (never fabricated from `lease_json`).
- **Wait attribution without pass state:** `task.claimed` and `stage_run.admitted` record `waited_s` split into three durable buckets (`paused_s`, `retry_backoff_s`, `contention_s`) computed at decision time from `switches` pause history, kept `retry_after`, and waiter creation time. Broker queue wait per reason comes from the lease's terminal projection.
- **Deadlines on owners (V-6, R-10):** `NextDeadline(now)` returns the earliest deadline **strictly after** `now` across `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after`, and `outbox.not_before`. An elapsed `retry_after` behind a busy account is never rewritten and never spins; the next commit level-triggers admission.
- **Switch expiry fencing (V-7, R-11):** expiry decisions carry `expires_set_seq` and apply only while that row is active and due (`core/ops` rejects stale `expires_set_seq` with `event.rejected(invalid_transition)`).
- **Startup config & route integrity (D-123):** `config.v1` `x-faro-loader-rules` stays unchanged (every candidate CLI requires at least one enabled account). Before serving or scheduling, startup verifies that every non-terminal task's `role` and `repos[]` exist in config and every non-terminal route-pinned stage run's `account_id` exists and has `enabled: true`, failing closed naming the conflicting tasks/runs if missing or disabled. Stored specs must carry a `repos` array; each active execute run's persisted role must be configured for its work type; account rules apply to execute runs only, and only a waiting one may lack its own account. Config load also requires a bridge listing the work type for every stage-declared role, and unique client token digests (D-125).

---

## 5. Hostres sessions, submit reconciliation, view projection, and history reset

Faro is a mandatory `work` client on Linux (`hostres.v1` at `v0.6.0`, no off mode; future macOS workers in Ф6 use Faro slots per D-089).

### Sessions file and reference lifetime
- `leases` serializes `sessions_file` (`{current, retiring[]}`, `0600`, temp + rename + fsync) with a plain mutex (no coordinator ownership transfer).
- Opens tenant `faro` on same-UID client socket with `bind_peer=false`, TTL **300 s**, heartbeat every **TTL/3**, resuming with stored pair and returned TTL. On `session_ended`, `current` moves to `retiring[]` and a new `current` opens.
- **Reference lifetime:** `Prepare` acquires a reference on `S` and persists `(hostres_session_id = S, hostres_request_id = request_id)` in SQLite `stage_runs` before the first `POST /v1/leases`. `stage_run.ended` alone never retires `S` (an ended run may still have a `draining` lease). Startup queries SQLite for all persisted unreconciled intents (`hostres_request_id IS NOT NULL AND hostres_lease_id IS NULL`) and `OpenLeases` before allowing retirement. A retiring session `S` is dropped only when no active submit holds `S` and no `stage_runs` row references `S` with an unreconciled intent or an open lease (`OpenLeases`). A history reset drops every session at once; the file's `history_gen` makes that survive a crash between the commit and the file write. A submit, lookup, release or lease read is sent under a context that the reset cancels before it commits, and a request cut off that way says nothing about the broker (D-134); the keeper's heartbeat cannot overlap its own reset.

### Confirmed, current answers only (D-131, D-132)
`leases` acts on a reply only when it carries the contract's status and a decoded body, in the history generation it was asked in, and only if the decision still holds when applied. An unreadable reply, a missing secret, an alert write or a merely stored grant decides nothing; a refusal can reject a command but proves neither absence nor an ending.
- **One owner:** a single in-process token serializes `lease.json` writes, hostres alert raises and clears, and the history reset. An outage raise whose evidence predates a newer answer about the run, or a reset, is dropped.
- **Handoff:** the final check and the `lease.json` write run inside one engine writer transaction (`HandOffHostresGrant`), so no cancel, reset or lease observation commits between them.

### Unbounded `reconcileIntent` (FR-10 / FR-27, D-123)
One function handles every lost or ambiguous submit reply of one history on live `start_job`, `stop_job` and restart `Recover`, looping with capped backoff **without a retry or time bound**:
1. While `S` is current: resend stored `POST /v1/leases` with `request_id = start_job.id` and `wait_timeout_s: null` (hostres FR-10). If `session_ended` or rotated, fall through to ended lookup.
2. Once `S` ended / is `retiring`: call `GET /v1/sessions/{S}/lease?request_id={K}` with `S`'s secret (hostres FR-27, 180-day terminal retention). Never replay `K` in a newer session `S2` unless confirmed `404 unknown_lease` in the current `history_gen`.
3. On transport error, timeout, `5xx`, or an error body that does not decode: remain in `starting`/`stopping` (read API shows `hostres_unavailable`; `hostres_unreachable` alert fires after a fixed time; no `failed(unreconciled)` bound).
4. **Definitive outcomes:**
   - `200` view `L`: once the engine keeps it, `lease.json {S, request_id, L, seq, slice}` exists before any `StartTransientUnit` (G-2), and a grant is handed off only when confirmed (D-131), rewriting the file from that view; on `start_job`, wait/spawn if open (`queued`/`granted`), or if already terminal or `draining`, record its view (`stage_run.lease_observed(L)`) and take the `lease_lost` path without spawning (`started(L)` + `ended(failed: lease_lost)`, retaining session `S` while `L` drains); on `stop_job`, emit `started(L)` (if `started_at` null) → release `abandoned` (if `S` current) → stop/reconcile unit → `ended(stopped)`.
   - Confirmed `404 unknown_lease`: on `start_job`, acquire `S2`, update SQLite `hostres_session_id = S2`, resubmit `K` in `S2`; on `stop_job`, clear intent, emit `started(hostres_lease: null)` if prepared, emit `ended(stopped)`.
   - Definitive `4xx`: keep the intent, raise `hostres_contract`, fail `spawn_error`. The intent (and so the session secret) stays until a history reset clears it.

### Lease watcher, `OpenLeases`, and crash-final history reset (SQL-1..SQL-5)
- **OpenLeases & index parity:** `OpenLeases` and partial index `stage_runs_open_lease` share the exact predicate `WHERE hostres_lease_id IS NOT NULL AND (lease_json IS NULL OR json_extract(lease_json, '$.state') IN ('queued', 'granted', 'draining'))`, excluding `'unknown'` (a lease lost to a history reset is never polled again) and terminal states while retaining ended runs with `draining` leases.
- **Projection & trigger rule:** SSE lease events only trigger `GET /v1/leases/L` (never stored directly, L-8). The watcher submits `stage_run.lease_observed {lease, history_gen}` (idempotency key `lease:<gen>:<id>:<rev>` or `lease:<gen>:<id>:not_found`). Engine fences against `hostres_cursor.history_gen`; `core/task.Apply` accepts highest `(gen, rev)` (working pre-`started` because `0001_init.sql` allows `hostres_lease_seq IS NULL`, preserving terminal views on terminal runs, and triggering `stopping(lease_lost)` + `stop_job` in `starting`/`running` on `unknown` or non-`{queued, granted}` unless `end_reason == client_release`, D-103); engine commits via `UpdateStageRunLease`.
- **Crash-final history reset (D-132):** a rollback loses everything; nothing of the old history is reconciled. Triggers: `410 cursor_unknown`; a lower `rev` than stored from a broker whose `/v1/health` `instance_id` differs from the stored view's `instance_id` — asked just before that view was read, not the cursor's latest; a view naming none uses the cursor's instance at start-up (D-134; from the same instance it is a stale answer and is ignored); `404 unknown_lease` on reading or releasing a recorded lease; a recorded lease answered under another session or `request_id`; `404 unknown_session` on the current session's heartbeat. The session keeper alone performs it, with the observed generation (stale ones ignored): it withholds every secret and cancels every admitted request, runs `ResetHostresHistory` — **one transaction**: `seq = 0`, `history_gen + 1`, each `OpenLeases` run observed `unknown` (→ `stopping(lease_lost)` where still starting or running), each unrecorded intent cleared and its `starting` run ended `failed(lease_lost)` (it never had a grant, hence no unit), their `hostres_unreachable` alerts cleared, one `hostres_history_reset` alert (subject `<host_id>:<history_gen>`) — then drops all sessions and opens a fresh one. Retries follow the normal ladder. `rescan_needed` is 0 after every commit.
- **Event subscriber:** cursor `(instance_id, seq)` advances via generation-fenced `AdvanceHostresCursor` for every event (info included); the same transaction first runs `RebindHostresInstance`, fenced on the `(instance_id, seq)` pair the subscriber observed, which also stores a restarted daemon's new instance. Warning/alert events import once keyed by `(host_id, event_id)` as `hostres.event_imported` + notification (never leaving an open `alerts` row).

---

## 6. Worker/systemd lifecycle, collector, sandbox, and owned files

### Paths, transient units, and local spawn fence
- Deterministic paths from stage-run ID (`<32 hex>`): run dir `run_root/runs/<hex>/` (`0700`), workspace `workspace_root/<hex>/`, unit `faro-R<hex>.service`, `TMPDIR=<temp_root>/t<8 hex>` (where `<8 hex>` is `sha256(stage_run_id || n)` on a short on-disk path so Unix sockets stay **≤ 108 bytes**, not tmpfs; `.faro-owner` holds full stage-run ID, `0600`; inode-pressure fallback `run_dir/tmp`).
- `job.paths.temp_root` is always `config.server.temp_root`; the worker alone reads and validates `origin/main:faro-contract.toml` via `contract/decode` to apply any repo `temp_root` override (failing `protocol_error` if invalid).
- **Local spawn mutex & D-Bus job reconciliation (X-2, X-3, G-2g):** `dispatch` cancels a running `start_job`'s local `ctx` immediately when `stop_job` dispatches. A bounded local per-run mutex guards only `lease.json` write and `StartTransientUnit` check-and-submission (`ctx.Err() == nil && !stopped`). On a `StartTransientUnit` timeout or ambiguous D-Bus reply while Faro stays up, neither `start_job` nor `stop_job` assumes absence or relies on exit `77` alone: step 8 reconciles both the lease and any in-flight systemd job/unit (`ListJobs`/`CancelJob`/`StopUnit`/`GetUnit`) until no job is in flight and the unit is `inactive`/`failed`/not-found before emitting `stage_run.ended`. Unavailable systemd liveness queries keep the run alive and raise `liveness_query_failed`.
- **Unit & watchdogs:** `StartTransientUnit` (`Slice=<grant.slice>`, grant env incl. `HOSTRES_MEM_MIB`, `TimeoutStopSec=stop_grace_s`, `RuntimeMaxSec` backstop → `budget_exhausted`) runs `ExecStart=hostres exec -- faro worker exec <run dir>`. `worker exec` spawns the CLI (`CLAUDE_CONFIG_DIR=<account_home>`, prompt on stdin, role skills in workspace `.claude/skills`, never in account home), writes `inv-<n>.stdout`/`inv-<n>.stderr` byte for byte before decoding (NFR-18 corpus), and owns all watchdogs (`stall_s`, `exit_grace_s`, wall budget over `running` time) so Faro restarts never kill agents.

### Run-dir files, exit codes, and capture
| File | Writer | Purpose |
|---|---|---|
| `job.json` | `Prepare` | `job.v1` payload |
| `lease.json` | `Prepare` / `reconcileIntent` | `{session_id, request_id, lease_id, seq, slice}` written before `StartTransientUnit` |
| `prompt.md` | `Prepare` | Assembled prompt (`prompt_sha256` on run) |
| `exec.json` | `worker exec` | PID and start time written before first CLI launch |
| `inv-<n>.std{out,err}` | `worker exec` | Raw byte streams (`0600`), SHA-256 + byte count on `invocations` |
| `result.json` | `worker exec` | Validated stage result (temp + rename) |
| `exit.json` | `worker exec` | Per-invocation exit code, terminal event flag, timestamps, watchdog cause (`stall\|exit_grace\|wall`) |
| `manifest.json` | `Collect` | `faro.run-manifest.v1` (~**1 KiB**, embeds `stage-run.v1` + `faro_revision`, `written_at`, `cli_home`; no message text; never deleted) |

- **Exit codes & post-confirm crash window (G-6, ADR-0006 §1.4):** without `exec.json`, `ExecMainStatus` `77` → `lease_lost`; `69` (broker unreachable/`503` > 30 s) or `2` (argv/env bug) → `spawn_error` (never `lost`, release `abandoned`); `Result=timeout` → `budget_exhausted`. Once `exec.json` exists, the exit belongs to `faro worker exec` and `exit.json` supplies per-invocation exit evidence (`lost` = unit inactive with no terminal event in the last `inv-<n>.stdout` and no `exit.json` entry for it). Because a crash can occur after `hostres exec` confirms (`confirmed_at != null`) and before `exec.json` is written, absent `exec.json` alone does not prove payload non-entry; exact collector precedence (`confirmed_at` vs absent `exec.json`, `result.json` vs missing `exit.json`, `--collect` omission / `ResetFailedUnit`, multi-invocation repair accounting) is specified in **steps 8–9**.
- **Structured output, repair & usage:** `claude -p --output-format stream-json --verbose --json-schema <wire> --session-id <uuid>` (fallback if step-2 spike fails: `--output-format json` per invocation with process/output-growth stall watchdog). Missing/invalid `structured_output` gets one `repair` invocation via `--resume` with typed errors, then `failed(invalid_output)`. Only typed terminal-event fields drive classification; missing terminal event sums typed stream usage with `partial: true`. Native transcript pointer (`<home>/projects/<mangled cwd>/<sid>.jsonl`) records `{path, sha256, bytes, offset_start, offset_end}` (not found → `null`, never copied).

### Permissions, sandbox, and GC
- `ro`: read/search tool allowlist + `ReadOnlyPaths=` workspace/live checkouts, `ReadWritePaths=` run dir, account home, temp dir. `web`: adds web search/fetch tools. Always: `InaccessiblePaths=/run/docker.sock`, hostres `admin.sock`/token dir, plus a refusing `docker` PATH shim. If step-2 user-unit sandbox spike finds unsupported properties, fallback uses allowlist + docker shim + post-run checks and `/health` reports `sandbox: degraded`.
- Post-run `FR-58` check verifies workspace and live checkouts unchanged (`permission_violation` otherwise); live-checkout baseline persistence across restarts and human-edit attribution are decided in **step 10** (any change to `FR-58` requires an explicit spec/decision amendment).
- **Owned-file GC (FR-83, G-9):** deletes raw CLI logs ≥ `cli_log_retention_days` (≥ 30 days), run dirs/workspaces past retention (never deleting a `run_dir` while SQLite shows an open lease or unreconciled submit intent), any temp/workspace dir whose `.faro-owner` names a terminal stage run (reclaiming crashes before `job.json`, running `chmod -R u+w` and `git worktree remove --force` + prune), and `deliveries/<hex>` only once its task is terminal. Manifests are never deleted; CLI homes are never touched.

---

## 7. Vault delivery protocol, probes, and recovery examples

Under the `second-brain` repo lease (fencing token = `stage_run.admitted` envelope `seq`), `deliver(vault)` runs as a `light` hostres unit with the execute stage's validated `research` result embedded directly in `job.v1` (so GC of the execute run dir never breaks pending delivery, V-9):

1. **Preflight (zero remote mutation, H-8):** read and validate `origin/main:faro-contract.toml` (invalid → `failed(protocol_error)`). If `delivery_dir/intent.json` exists, reuse its recorded `path` (never re-deriving across midnight or `notes_dir` changes, V-14); otherwise compute `<notes_dir>/<task.created_date>-<slug(title)>-<task_seq>.md` (64-char Cyrillic-aware zero-regex slug). Validate candidate `ref` (≤ 471 UTF-8 chars, valid `rel_path`/`AgentText`; invalid → `failed(invalid_output)`) and front-matter (invalid → `delivery.v1 rejected(front_matter_invalid)`).
2. **Intent before push:** commit note blob `B` onto tip `T0` producing commit `C`, write and fsync `delivery_dir/intent.json {ref, expected_old: T0, commit: C, path: P, blob: B}`, push via `git push --porcelain`.
3. **Probe after ambiguity (`G-3`):** fetch `origin/main`. If `git merge-base --is-ancestor C origin/main` succeeds or path `P` already holds blob `B`, return `delivered {ref: P, commit: C, blob: B, recovered: true}` without pushing. If `P` holds another blob, return `rejected(path_exists)`. If remote is unreachable during probe, return `failed(unreconciled)` → `failure` gate (`G-1e`).
4. **Non-fast-forward race (`G-3e`):** fetch, rebase/recommit onto new tip, rewrite `intent.json`, retry up to **3 times** inside the stage (**4 push attempts total**: 1 initial + 3 retries), then `rejected(push_raced)`.

### Recovery summary across all side effects
| Side effect | Durable intent (before) | Probe (after ambiguity) | Single event |
|---|---|---|---|
| Hostres submit | SQLite `(hostres_session_id, hostres_request_id)`, then `lease.json` before spawn | Unbounded `reconcileIntent` (FR-10 in current `S`, FR-27 in ended `S`) | `started(L)` (or `null` only on confirmed `404`) |
| Unit start | `start_job` row, `job.json`, `exec.json` before CLI | `ListJobs`/`GetUnit` + run dir: active → attach; exited → Collect; absent & unconfirmed → spawn/fail `spawn_error`; confirmed & vanished → `lost` | `started(recovered)` if needed, then one `ended` once inactive |
| Cancel in `starting` | `stop_job` row (blocks `start_job` claim, V-10) | `reconcileIntent`, `started` if prepared, release `abandoned`, cancel/stop job+unit to inactive | `ended(stopped)` |
| Lease loss | `stopping(lease_lost)` + `stop_job` | `StopUnit` to inactive; valid result in grace still stored | `ended(failed: lease_lost)` or `ended(succeeded)` |
| Vault push | Validated `ref`/front-matter + `delivery_dir/intent.json` | Fetch + ancestor/blob probe | `ended(succeeded: delivery)` or `failed(unreconciled)` |
| Notification | `send_notification` outbox row | None (at-least-once) | `command.finished` |

---

## 8. Operations, test seams, and release gates

### Read/write API (11 operations, `/v1`)
- **Reads (7):** `GET /v1/tasks`, `GET /v1/tasks/{id}` (timeline, stage runs, usage, lease, gates, live waits, totals), `GET /v1/stage-runs/{id}`, `GET /v1/queue` (queued tasks + all active runs incl. `retry_backoff`), `GET /v1/events?since=<seq>`, `GET /v1/insights/{cost|time|failure_rate}`, `GET /v1/health`. Keyset paging on writer `seq` (no `OFFSET`).
- **Writes (4):** `POST /v1/tasks`, `POST /v1/tasks/{id}/cancel`, `POST /v1/gates/{id}/answer`, `POST /v1/switches` (`pause` 0/1, `agent_slots` 0..64/null). CLI uses Unix socket peer auth; HTTP uses per-client tokens.
- **Observability & backups:** `log/slog` JSON on stderr (journald); stateful health alerts (`alert.raised`/`alert.cleared` for the 10 alert kinds); online SQLite backup every `backup_every_s` and pre-migration with restore integrity + event-count verification; Discord notifications via `send_notification`.

### Test seams (NFR-8, D-093)
- Hermetic fakes: fake clock (`testing/synctest`), fake `IDSource`, fake systemd (unit state + pending D-Bus jobs), fake hostres (H3 slots daemon + fault-injecting fake), fake CLI (execution counter + step-2 fixtures), disposable bare git remote (isolated via `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, empty `core.hooksPath`, D-093).
- Real processes run only under build tag `realproc` (steps 10 and 14).

### Ф3 implementation steps, hostres gates, and scenario ownership
Steps 1, 3 (incl. 3i–3l), and pre-step-4 hardening H2/H2e (`H2-AC-1`–`H2-AC-10`, `SQL-1`–`SQL-10`) are **landed on `main`**. Remaining steps wire runtime components:

| Step | Spec-lite | Needs (Faro / hostres) | Builds | Owns scenarios |
|---|---|---|---|---|
| 1 | `0001-module-contracts` | — / H1 | **Landed.** Module, lint, `make contracts`, strict decoder, pin/DDL/schema tests | — |
| 2 | `0002-spikes` | — (parallel) | Claude CLI + v1 log rate-limit fixtures; user-unit sandbox spike | — |
| 3 | `0003-core-task` | 1 | **Landed (+ H2e).** `core/task`, `core/graph`, `worktype`, contract/DDL/query hardening | — (core-level R-1/2, L-3/3b/6, R-9) |
| 4 | `0004-core-queue-ops` | 3 | `core/queue.Evaluate`, `core/ops` (switches, alerts, maintenance), `notify.For`, derived IDs | `R-11` (core boundary) |
| 5 | `0005-store-config-roles` | 4 | `goose`, `sqlc`, `store.ReadTx`, `store.CanonicalTS`, TOML config, startup integrity, `roles` | — |
| 6 | `0006-engine-intake` | 5 | Engine single-tx loop, startup requeue, pending-only dispatch, unified write API + auth | `G-1f`, `G-2f`, `R-2`, `R-6`, `R-8`, `R-10` |
| 7 | `0007-leases` | 6 / H3 | **Landed.** `leases`: `sessions_file`, unbounded `reconcileIntent`, watcher, crash-final reset, SSE | `L-8`, `R-9` |
| 8 | `0008-worker` | 7 / H4 | `job.v1` worker, spawn mutex, D-Bus job reconciliation, `hostres exec`, workspaces, manifests | `G-1a–d`, `G-1g–i`, `G-2`, `G-2b–e`, `G-2g`, `L-1–3b`, `L-5–7`, `R-3` |
| 9 | `0009-claude-runner` | 2, 8 | `claude` adapter, repair turn, fixtures classification, unit watchdogs, transcript pointer, prompts | `L-4` |
| 10 | `0010-permissions-realproc` | 9 / H5 | Permissions, sandbox/fallback, docker shim, FR-58 checks, all `realproc` checks on host | — |
| 11 | `0011-vault` | 8 | Vault `deliver` lane, preflight validation, Cyrillic slug, `delivery_dir/intent.json`, probes | `G-1e`, `G-3`, `G-3b–g` |
| 12 | `0012-read-api-cli` | 6 | 7 read endpoints (`store.ReadTx` + `Evaluate`, matched `hostres_wait`, Go decimal sums), CLI | `R-1` |
| 13 | `0013-ops` | 7, 12 | Complete `/health`, JSON logs, alerts, Discord notify, GC, online backup + restore check | `R-4`, `R-5`, `R-7` |
| 14 | `0014-killmatrix` | 10, 11, 13 / H5 | Integrated host kill-matrix rerunning every scenario | `P-2` (all scenarios integrated) |

### Later phases (prose only, designed when each starts per NFR-23)
- **Ф4:** `dev.repo`, `adr`, `report`; `codex` and `agy` runners; quota pools with `applies_to`, readings, cooldowns, `/v1/routing`; hold, drain, steer, drafts, dependencies (`dependency_failed`), typed comments, writable `workspaces`, SSE stream, typed review findings & tier presets (D-097). **Deploy constraints to solve in Ф4 (D-063, cases `D-1`–`D-3`: deploy retry, newer deploy, serial-per-target execution):** prevent stale deploys from downgrading production (`superseded`; repo lease covers deploy **and** verify) and verify stopped-daemon self-deploy without a marker Catch-22.
- **Ф5:** `host.inspect`, `host.change`, `ops.deploy`; Hermes Kanban read-only import & FTS; port the 18 `kanban.db` consumer sites; Discord intake; HQ Agents tab cutover.
- **Ф6:** `micro`, `dev.multi` (multi-repo atomic lease), remote workers (Linux with hostres; macOS with Faro slots per D-089).

---

## 9. Design rationale, rejected alternatives, and dated measurements

- **Why Go + SQLite WAL single writer + pure core (origin: ADR-0001, v1 findings):** shuffler v1 (25k lines Python) decided from prose (~40 regexes), split state across stores, and had a 38-module import cycle. Rejected: Python refactor, TypeScript, Rust (static binary, `exhaustive` lint, agent iteration speed); Postgres, Temporal/Restate/DBOS (second writer or replay mismatch).
- **Why own task store (origin: ADR-0002):** Hermes Kanban reclaims claims, routes repeated blocks to `triage` (exit only via raw SQL), leaks subscriptions, and cannot claim in Faro's transaction. Rejected: Kanban adapter, beads (Dolt + external state machine), Plane/Vikunja/GitHub Issues/vault cards.
- **Why Ф3-only contracts with no `next/` overlay (dated 2026-11-26, step-06 cut, origin: ADR-0003, review 0003):** steps 04–05 kept a **1,098-line** `vocabulary.json` phase overlay and three future migrations, multiplying every Ф3 fix across four phases while adding zero safety. Cutting to the Ф3 exit gate reduced total design lines **13,216 → 6,338** (−52%), live/all contract files **33 → 15** (−55%), contract lines **5,721 → 2,115** (−63%), DDL lines **1,301 → 284** (−78%), Ф3 tables **16 → 10** (−38%), and event kinds **42 → 19** (−55%). Review 0003 also measured the old 8-step plan at **1.5–2.5 runs per step**, motivating the 14 one-run step breakdown.
- **Why two schema profiles, `contractv1/types`, and `contract.Decimal` (origin: ADR-0003, ADR-0005, reviews 0005–0006):** one agent-subset profile would lose per-kind `if/then` fail-closed validation; `oneOf` breaks CLIs and `go-jsonschema`; mapping hostres `$id`s to `contractv1` instead of `contractv1/types` pulled `jsonschema/v6`, `os`, `net`, and `regexp` into `core/`; `float64` rounds `2^53+1` and rejects schema-valid `1e400`; hand-written validators drifted from schemas (7 majors in hostres review 0005).
- **Why no timer table, no stored receipts, and worker-owned leases/watchdogs (origin: ADR-0001, ADR-0004):** a `timers` table duplicated deadlines already on owners and created cancellation hazards; storing release receipts raced against terminal views; core-emitted lease commands broke long hostres waits and Ф6 per-host brokers; daemon-owned stdout pipes or engine watchdogs killed agents on Faro restart; copying transcripts doubled storage and per-run CLI homes broke resume; treating exit `69` without `exec.json` as `lost` burned ladder slots on broker outages.
- **Why H1c simplification over coordinator transfer / `observation_kind` / `account_disabled` (dated 2026-11-28, origin: ADR-0006, D-122/D-123):** review 0016 showed bounded `failed(unreconciled)` + ownership transfer created orphaned grants, terminal-run filesystem scans, and extra contracts that hostres FR-10/FR-27 + SQLite-persisted `request_id` + unbounded `reconcileIntent` eliminate completely. Excluding `'unknown'` from `OpenLeases` closes the R-9b `404` loop without adding `observation_kind`/`lease_terminal` or breaking step-1/3 tests; fail-closed startup checks close disabled pinned accounts without adding a Ф4 multi-account wait kind. Waiting for an entire `start_job` goroutine on `stop_job` was rejected because it violates X-2 during long hostres waits.
- **Why `agent_slots` drain-down and unified `EventByIdempotencyKey` (origin: ADR-0006, trap-hunt verification):** rejecting `agent_slots` reductions below active usage prevented natural drain-down (e.g. `agent_slots = 0` before maintenance) without preemption (D-006); separate `TaskByIdempotencyKey` and `EventByIdempotencyKey` lookups collided on `events_actor_idem` for cross-endpoint key reuse (`switch.set` K → `task.submitted` K).
