# Decision log

The one place to find **what was decided, when, by whom, and why** in faro. Newest first, grouped by phase; numbers are chronological (D-001 is the oldest). Entries link to their source and never copy it. "orchestrator" is Randy. Plan of record: `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md` ("Журнал решений"); night notes: `~/agent-workspace/plans/shuffler-reset/morning-2026-11-27.md`. hostres-only decisions (for example FR-32, Dima, 2026-11-27) live in hostres, not here.

Rule: every new decision gets a D-NNN entry here in the same commit (AGENTS.md).

## Ф3 implementation (2026-11-27)

### D-123 H1c design simplification (D-122): SQLite-persisted `request_id` submit intent, unbounded `reconcileIntent`, and D-122(1) removals
- Date: 2026-11-28 · Decided by: H1c design simplification (last design round under D-122, `plan/f3-h1c.md`)
- Decision:
  - (1) **Submit intent = hostres `request_id` (UUIDv7) persisted in SQLite before first send (amends D-115, D-120):** before sending the first `POST /v1/leases` in session `S`, the worker persists `(hostres_session_id = S, hostres_request_id = request_id)` on `stage_runs` (existing columns; no new table or event kind).
  - (2) **One function, `reconcileIntent`, handles lost/ambiguous submit replies without a bound:** it resends the same `POST /v1/leases` with `request_id` while `S` is current (hostres FR-10) or calls `GET /v1/sessions/{sid}/lease?request_id=K` once `S` ended (hostres FR-27), with capped backoff and **no retry/time bound**. The run stays in its current state (`starting` or `stopping`) until hostres answers. There is no `failed(unreconciled)` caused by a reconciliation bound and no transfer of ownership. While hostres stays unreachable, the read API exposes the hostres-unreachable wait (reusing existing `api-read.v1` `wait_kind = "hostres_unavailable"`, FR-41) and the existing `hostres_unreachable` alert fires after a fixed time. Stop and cancel still interrupt `start_job` (X-2) and reconcile the same persisted intent with the same `reconcileIntent` before release.
  - (3) **Restart & session reference lifetime:** on restart, every persisted intent in SQLite without a reconciled lease (`hostres_request_id IS NOT NULL AND hostres_lease_id IS NULL`) goes through the same `reconcileIntent`. The session reference on `S` is held until `reconcileIntent` returns a terminal lease state or a confirmed `404` in the current `history_gen` (and once `hostres_lease_id` is recorded, while open in `OpenLeases`).
  - (4) **Deleted / simplified under D-122(1):**
    - Deleted leases-coordinator ownership transfer, `owner` fields, `unresolved_intents[]`, and `hostres_intent_unreconciled` contracts; removed bounded hostres-submit `failed(unreconciled)`, `core/task` unreconciled-terminal first observation (`H2-AC-8` clause), `G-2e` Variant e5 (terminal unreconciled run), and startup/GC filesystem scans of terminal run dirs' `lease.json`.
    - Replaced `contracts/event.v1.json` `observation_kind` + `stage_runs.lease_terminal` + `core/task` `LeaseTerminal` (`H2-AC-6`) with excluding `'unknown'` from `OpenLeases` and `stage_runs_open_lease` (`lease_json IS NULL OR json_extract(lease_json, '$.state') IN ('queued', 'granted', 'draining')`): confirmed `404` stops polling immediately, unmapped future states already fail closed (`stopping(lease_lost)`) in `core/task`, and step-1/step-3 tests stay green untouched.
    - Replaced `contracts/api-read.v1.json` `"account_disabled"` wait kind + `wait.account_id` (`H2-AC-11`, amending D-121) with the existing fail-closed startup config-integrity boundary: startup refuses to boot naming conflicting tasks/runs if a non-terminal route-pinned run's `account_id` is missing or `enabled: false` (alongside unchanged `config.v1` `x-faro-loader-rules`).
- Why: applies D-122(1) to eliminate ownership-transfer machinery, terminal unreconciled runs, and unnecessary contract changes in favor of hostres FR-10/FR-27, SQLite persistence, `OpenLeases`, and fail-closed startup validation.
- Source: [ADR-0006 §1.1–§1.3, §3–§4](adr/0006-f3-hardening-and-ownership.md), `plan/f3-h1c.md`, D-122
- Status: pending implementation (H2, steps 4–8, 12–14)


### D-122 Simplest fix first; at most two review rounds per step
- Date: 2026-11-28 · Decided by: Dima
- Decision:
  - (1) Before adding any mechanism for a finding (owners, coordinators, fences, generations, new states), the fixer answers: does a primitive we already have close it? Examples are an idempotent retry with the same key, crash-only restart, fail-closed at the boundary, and an existing lookup. A new mechanism is allowed only when none does, and the reason is written down.
  - (2) Reviewers rank their findings and propose the simplest fix for each. A finding against machinery that a simpler primitive would remove is answered by removing the machinery.
  - (3) A step gets at most two review rounds: the first review and one verification. After that it either merges, with the residue going to the register or to status Next, or goes to Dima for a decision. Design-only rounds count. Faro's paper hardening ends with H1c; the residue is pinned as tests in H2 and later steps.
- Why: across hostres step 4, faro step 3 and faro H1, each fix added machinery and the next review found holes in that machinery. Review on paper never converges for concurrent systems, and running code with tests gives faster, more honest feedback.
- Source: chat with Dima, 2026-11-28
- Status: active


### D-121 H1b design fix: unified write-API request identity, matched live `hostres_wait`, startup config integrity, H2 contract alignments, and G-2b/R-11 disposition
- Date: 2026-11-28 · Decided by: H1b design fix (closing review 0016, `plan/f3-h1b-design-fix.md`; simplified in H1c by D-123)
- Decision:
  - (1) **One request identity across all 4 write endpoints (amends D-119):** after schema syntax validation (`422`, consumes no key), `POST /v1/tasks`, `POST /v1/tasks/{id}/cancel`, `POST /v1/gates/{id}/answer`, and `POST /v1/switches` all execute the same `EventByIdempotencyKey(actor_kind, actor_id, idempotency_key)` lookup inside `BEGIN IMMEDIATE` **before** applying current admission rules (`reject_if_paused`) or choosing a replay response. Cross-endpoint key reuse (`existing.kind != endpoint_kind`, e.g. `switch.set` K followed by `task.submitted` K) returns `409 idempotency_conflict` without hitting `events_actor_idem`. Same-endpoint `task.submitted` replay compares `submit_sha256` and returns `200` regardless of a later pause. `event.rejected(unknown_entity)` maps to `404 unknown_task` on `task.cancelled` and `404 not_found` on `gate.answered` (matching existing `api-write.v1` `x-faro-http-status`).
  - (2) **Matched read-side live `hostres_wait` (amends D-114):** in step 12, `/v1` read endpoints attach a live `hostres_wait` sample from `leases` only when it is present, queued, and its `(lease_id, history_gen)` matches the `store.ReadTx` SQLite row's `hostres_lease_id` and snapshot `history_gen` (and `lease_gen` when non-null); otherwise omit the live detail (`wait.hostres = null`, keeping `wait.kind = "hostres_queued"`).
  - (3) **Fail-closed startup config integrity for pinned accounts (amends D-114; simplified in H1c by D-123):** keep `config.v1` `x-faro-loader-rules` unchanged so disabling the sole enabled account for a candidate CLI still fails startup, and fail closed at startup (naming conflicting tasks/runs) if any non-terminal route-pinned run's `account_id` is missing or `enabled: false` — removing H1b's `"account_disabled"` / `wait.account_id` addition to `api-read.v1.json` under D-122(1).
  - (4) **H2 contract alignments (amends D-116, D-118):** H2 aligns `contracts/command.v1.json` (`not_before`) with `outbox` `CHECK` to permit `not_before` on `run_maintenance` and `send_notification`; `core/task` canonicalises every emitted timestamp (copied `in.Event.Ts`/payload timestamps and computed `deadline`/`retry_after`) to 30-char UTC and H2 pins a whole-second wire input through `core/task.Apply` → `0001_init.sql` (keeping `acceptance/step3/review0012_persistence_test.go` green).
  - (5) **Scenario dispositions:** keep **G-2b** in step 8 as the late external-job / pre-mutex unit-start defense-in-depth case (local per-run mutex prevents in-process spawn after stop on the normal path); keep **R-11** stale-input rejection (`expires_set_seq` superseded → `event.rejected(invalid_transition)`) at the step-4 `core/ops` boundary (single `BEGIN IMMEDIATE` prevents interleaving on the normal engine path in step 6).
- Why: closes review 0016's reproduced cross-endpoint `events_actor_idem` collision, missing `unknown_entity` HTTP mapping, torn live `hostres_wait` attachment, H2 contract/test mismatches, and G-2b/R-11 scenario drift, while keeping Ф3 free of unnecessary multi-account wait contract changes under D-122(1).
- Source: [ADR-0006 §1.1, §1.4, §2 (H-1, H-5, H-7), §3 (SQL-9, SQL-10), §4](adr/0006-f3-hardening-and-ownership.md), `docs/reviews/0016-f3-h1-design-review.md`, `plan/f3-h1b-design-fix.md`, `plan/f3-h1c.md`
- Status: amended by D-123 (H1c, D-122); pending implementation (H2, steps 4, 5, 6, 8, 12)

### D-120 H1b/H1c submit reconciliation (`reconcileIntent`), spawn job reconciliation, session reference lifetime, and `OpenLeases`
- Date: 2026-11-28 · Decided by: H1b design fix (`plan/f3-h1b-design-fix.md`), simplified in H1c under D-122 (`plan/f3-h1c.md`, D-123)
- Decision:
  - (1) **Unbounded `reconcileIntent` over SQLite-persisted `request_id` & systemd spawn reconciliation (amends D-115):** the submit intent is the hostres `request_id` (UUIDv7), persisted in SQLite (`stage_runs.hostres_session_id`, `stage_runs.hostres_request_id`) before the first send. One function, `reconcileIntent`, handles every lost or ambiguous hostres submit reply by resending `POST /v1/leases` with the same `request_id` (hostres FR-10) or calling `GET /v1/sessions/{sid}/lease?request_id=K` when `S` ended (hostres FR-27), with capped backoff and **without a bound**. The run stays in its current state (`starting` or `stopping`) until hostres answers — no `failed(unreconciled)` caused by a bound and no transfer of ownership. While hostres stays unreachable, the read API shows the hostres-unreachable wait (existing `hostres_unavailable`, FR-41) and the existing `hostres_unreachable` alert fires after a fixed time. Stop/cancel interrupts `start_job` (X-2) and reconciles the same persisted intent with `reconcileIntent` before release. On a `StartTransientUnit` timeout or ambiguous D-Bus reply while Faro stays up, step 8 reconciles both the lease and any in-flight systemd start job/unit (`ListJobs`/`CancelJob`/`StopUnit`/`GetUnit`) until inactive before emitting `stage_run.ended` (X-3; exit 77 alone does not prove inactivity). Step 8 pins both lost-reply cases with Faro still running (`G-1i`, `G-2g`).
  - (2) **Restart and session reference lifetime (amends D-115):** on restart, every persisted SQLite submit intent without a reconciled lease (`hostres_request_id IS NOT NULL AND hostres_lease_id IS NULL`) goes through the same `reconcileIntent`. The session reference on `S` is held until `reconcileIntent` returns a terminal state or a confirmed `404` in the current `history_gen` (and once `hostres_lease_id` is recorded, while open in `OpenLeases`). `stage_run.ended` alone never retires `S`; no leases-coordinator ownership transfer, `owner` fields, `unresolved_intents[]`, `hostres_intent_unreconciled` contracts, or terminal-run `lease.json` filesystem scans exist.
  - (3) **Lease finality via `OpenLeases` (amends D-115; simplified in H1c under D-122(1)):** H1b's `observation_kind` contract field and `stage_runs.lease_terminal` column are removed. `OpenLeases` and `stage_runs_open_lease` exclude `'unknown'` (`WHERE hostres_lease_id IS NOT NULL AND (lease_json IS NULL OR json_extract(lease_json, '$.state') IN ('queued', 'granted', 'draining'))`), stopping infinite 404→Reset loops (R-9b) while `core/task` continues to fail closed on `unknown` (`stopping(lease_lost)`) and `UpdateStageRunLease` atomically persists `(hostres_lease_id, hostres_session_id, lease_json, lease_gen, lease_rev)` with R-9c preservation.
- Why: closes review 0016's realistic blocker (lost submit reply and late systemd job while Faro stays up) and eliminates H1b's bounded `failed(unreconciled)` / terminal-unreconciled-run / `observation_kind` machinery using hostres FR-10/FR-27, SQLite persistence, and existing `OpenLeases` (D-122).
- Source: [ADR-0006 §1.2–§1.3, §3 (SQL-1, SQL-4, SQL-5), §4](adr/0006-f3-hardening-and-ownership.md), `docs/reviews/0016-f3-h1-design-review.md`, `plan/f3-h1b-design-fix.md`, `plan/f3-h1c.md`, D-123
- Status: amended by D-123 (H1c, D-122); pending implementation (H2, steps 5, 6, 7, 8, 12, 13, 14)

### D-119 Atomic write-API idempotent replay (including rejected inputs) and bounded Cyrillic delivery slug with pre-push ref validation
- Date: 2026-11-28 · Decided by: H1 hardening amendment (accepted defaults over `plan/trap-hunt-verify.md`)
- Decision:
  - (1) Pre-persist intake failures (`POST /v1/tasks`: schema, intake rules, `reject_if_paused`) store nothing and consume no key (FR-1); accepted intake checks `TaskByIdempotencyKey` (`submit_sha256`) atomically inside `BEGIN IMMEDIATE` (FR-3).
  - (2) For non-intake API writes (`task.cancelled`, `gate.answered`, `switch.set`), domain rejections commit both the input event (with its `idempotency_key`) and derived `event.rejected` (`causation_id = input.id`) in one `BEGIN IMMEDIATE` transaction. `EventByIdempotencyKey` returns `(e.id, e.seq, e.kind, e.task_id, e.payload_json, r.payload_json AS rejected_payload_json)`. Replay compares canonical caller-supplied request identity `(kind, target_id, caller_fields)` ignoring server-generated fields (`switch_id`): mismatch → `409 idempotency_conflict`; match + accepted → `200 accepted {replayed: true}`; match + `event.rejected` → replay the mapped HTTP error (`x-faro-http-status`), never `200`. Unpersistable unknown kinds (R-6) append only `event.rejected {rejected_kind, schema_invalid}`.
  - (3) Vault delivery defines one pure zero-regex `slug(title)` (NFR-19): lowercase, static Russian Cyrillic (`а–я`, `ё`) → lowercase ASCII transliteration, keep `[a-z0-9]`, collapse other runs to single `-`, trim `-`, cap at 64 ASCII chars, fallback `"note"`. Before writing `intent.json`, committing, or pushing, the worker validates candidate `ref` (`<= 471` UTF-8 chars per D-110, valid `rel_path`/`AgentText`) and front-matter: invalid `ref` fails locally `failed(invalid_output)` with zero remote mutation; invalid front-matter returns `delivery.v1 rejected(front_matter_invalid)`; malformed `faro-contract.toml` fails `failed(protocol_error)`.
- Why: closes hazards 10 and 11 — prevents silent wrong-payload replays, bogus `200` on rejected writes, empty Cyrillic slugs, and remote pushes that fail `delivery.v1` `ref` length checks after landing.
- Source: [ADR-0006 §2 (H-7, H-8), §3 (SQL-9)](adr/0006-f3-hardening-and-ownership.md), `plan/f3-h1-ownership-design.md`, `plan/trap-hunt-verify.md` (#10, #11)
- Status: amended by D-121 (unified actor+key lookup across all write endpoints, `unknown_entity` → 404); pending implementation (H2, steps 5, 6, 11)

### D-118 Startup outbox requeue, pending-only dispatch/claim, and unconditional `command.finished`-anchored maintenance cadence
- Date: 2026-11-28 · Decided by: H1 hardening amendment (accepted defaults over `plan/trap-hunt-verify.md`)
- Decision:
  - (1) At daemon startup (after `lock_file`, before `dispatch`), one transaction executes `RequeueDispatchedCommands` (`UPDATE outbox SET state = 'pending' WHERE state = 'dispatched'`, preserving `attempts >= 1` so crashed starts still run `Recover`). `DispatchableCommands` and `ClaimCommandAttempt` operate on `state = 'pending'` only (while per-run serialization `NOT EXISTS` still checks `p.state IN ('pending', 'dispatched')`, with `stop_job` exempt per X-2). `HealthCounts` `outbox_due`/`outbox_oldest_due_at` count due `pending` rows.
  - (2) `outbox` `CHECK` widens to allow `not_before` on `run_maintenance` and `send_notification`; notification retry backoff and `per_kind_min_interval_s` mechanics stay in step 13.
  - (3) `run_maintenance` anchors `not_before = ts + gc_every_s|backup_every_s` on `command.finished.ts` (aligning `config.v1.json:578` to ADR-0001 §3 and `event.v1.json:1415`), unconditionally reschedules `trigger = 'schedule'` rows on both `ok: true` and `ok: false`, filters `OpenMaintenance` by `trigger = 'schedule'`, and enforces one open scheduled row per maintenance kind via partial unique index `outbox_open_scheduled_maint`.
- Why: closes hazard 4 — removes `LIMIT` starvation and live-command re-claim (`stale_attempt`) caused by overloading `dispatched`, and prevents failed GC/backups from stopping maintenance permanently.
- Source: [ADR-0006 §2 (H-5, H-6), §3 (SQL-6, SQL-10)](adr/0006-f3-hardening-and-ownership.md), `plan/f3-h1-ownership-design.md`, `plan/trap-hunt-verify.md` (#4)
- Status: amended by D-121 (`command.v1` `not_before` alignment); pending implementation (H2, steps 4, 5, 6, 13)

### D-117 `agent_slots` drain-down override semantics (FR-23), contract-generated resource profiles, and `temp_root` ownership
- Date: 2026-11-28 · Decided by: H1 hardening amendment (accepted defaults over `plan/trap-hunt-verify.md`)
- Decision:
  - (1) `config.limits.agent_slots` stays `1..64`; runtime switch override allows `0..64` (`null` = config). Lowering `agent_slots` below current active agent runs is accepted and immediately blocks new task claims and waiting-agent admissions (`agent_slots` wait) while running work drains naturally (no preempt, D-006; amends FR-23).
  - (2) Ф3 resource profiles (`agent`: `work`, 1 CPU, 3072 MiB, `gpu: none`; `light`: `work`, 1 CPU, 512 MiB, `gpu: none`) live in `contracts/work-type.v1.json` `x-faro-resource-profiles` and generate zero-stdlib `contract/resource_profiles_gen.go` via `internal/contractgen`, so `core/task.Apply(stage_run.admitted)` builds the complete, schema-valid `job.v1` in one place. Targeted schema-to-SQL persistence checks (including NUL-truncation boundary checks on `switches.reason`, `alerts.subject`) precede any broader validator codegen.
  - (3) `job.paths.temp_root` is always `config.server.temp_root`; the worker is the sole reader of `origin/main:faro-contract.toml` (validating via `contract/decode` and applying any repo `temp_root` override, or failing `protocol_error` on invalid repo contract).
- Why: resolves the FR-23 capacity-reduction conflict caught in `trap-hunt-verify.md`, eliminates split `job.v1` assembly (step-3 report question 2), and removes the pure-core vs. git `faro-contract.toml` contradiction (hazard 9).
- Source: [ADR-0006 §2 (H-3, H-4)](adr/0006-f3-hardening-and-ownership.md), [PROJECT_SPEC FR-23](PROJECT_SPEC.md), `plan/trap-hunt-verify.md` (#2, #3, #9, missed #3)
- Status: pending implementation (FR-23 amended in H1; profiles & `job.v1` in H2; enforcement in steps 4, 5, 6, 8, 11, 12)

### D-116 Canonical 30-char UTC SQLite timestamps and exact `TEXT` decimal `cost_usd`
- Date: 2026-11-28 · Decided by: H1 hardening amendment (accepted defaults over `plan/trap-hunt-verify.md`)
- Decision:
  - (1) Every SQLite timestamp column stores fixed-width 30-char UTC (`2006-01-02T15:04:05.000000000Z`), enforced by DDL `CHECK` (no regex, NFR-19), and one `store.CanonicalTS` codec formats all stored timestamps and all query timestamp arguments across all 9 timestamp-comparing SQL queries (`SwitchRows`, `NextDeadline`, `DispatchableCommands`, `HealthCounts`, `LastMaintenance`, `InsightCost`, `InsightRunTimes`, `InsightWaits`, `InsightFailureRate`). Wire inputs continue accepting 0..9 fractional digits and canonicalise on storage/query.
  - (2) `invocations.cost_usd` changes from `REAL` to nullable `TEXT` storing canonical non-negative `contract.Decimal` literals (with non-negative length/sign `CHECK`); SQLite never runs `sum(cost_usd)` or float64 math, and Go sums raw decimal strings with exact decimal arithmetic.
- Why: closes hazard 6 (ASCII `'.' < 'Z'` breaking sub-second lexical comparisons across all 9 queries, not only `NextDeadline`) and hazard 2 (`REAL` silently violating D-085 / ADR-0005 exact `contract.Decimal` preservation).
- Source: [ADR-0006 §2 (H-1, H-2), §3 (SQL-7, SQL-8)](adr/0006-f3-hardening-and-ownership.md), `plan/trap-hunt-verify.md` (#2, #6)
- Status: amended by D-121 (whole-second wire input pinned through `core/task` → `0001_init.sql`); pending implementation (H2, steps 5, 12)

### D-115 Worker submit/spawn fence (X-2 preserving) and single-coordinator `leases` ownership with crash-final resets
- Date: 2026-11-28 · Decided by: H1 hardening amendment (Codex verify rules over `plan/trap-hunt.md`)
- Decision:
  - (1) **Worker (preserving X-2):** `stop_job` never waits for an entire long-running `start_job`; `dispatch` cancels the local `start_job` context immediately, while the worker holds a per-`stage_run_id` fence over only the bounded `lease.json`/submit-intent/`StartTransientUnit` critical section, reconciling ambiguous submit replies via `lease.json` and ADR-0001 §9 resolve-then-cancel.
  - (2) **`leases` single coordinator:** one serialized goroutine owns `sessions_file`, `current → retiring` rotation, submit/registration refcounts, `history_gen`, per-generation cancellation contexts, and `ResetHostresHistory`. A session reference/secret is kept from submit-intent acquisition through durable SQLite registration (`stage_runs.hostres_lease_id`) or durable terminal reconciliation (closing the post-submit pre-SQLite gap); startup scans both SQLite and non-terminal `lease.json` files before any retirement.
  - (3) **Crash-final resets & lease SQL ownership:** `hostres_cursor.rescan_needed` (`0|1`) persists unfinished baseline rescans across crashes; `ResetHostresHistory` and `AdvanceHostresCursor` are generation-fenced (`:execrows`); the engine fences `stage_run.lease_observed` against `hostres_cursor.history_gen` and persists `core/task`'s accepted aggregate (`UpdateStageRunLease` replacing `SettleLease`, with `0001_init.sql:171` relaxed so pre-`started` views store `hostres_lease_id` and R-9c terminal views are preserved). `stage_runs.lease_terminal` (`0|1`, indexed by `stage_runs_open_lease`) distinguishes confirmed `404` (`1`, excluded from `OpenLeases`) from unmapped future hostres states (`0`).
  - (4) **Collector precedence & sandbox attribution:** decided in steps 8–9 (`0008-worker`, `0009-claude-runner`) and step 10 (`0010-permissions-realproc`); any change to `FR-58` must be an explicit amendment in step 10.
- Why: closes hazard 1, hazard 7 (`OpenLeases`, `AdvanceHostresCursor`, `ResetHostresHistory`, `SettleLease`, `stage_runs_open_lease`), and both lease-ownership gaps caught in `trap-hunt-verify.md` (reset finality on crash, session retirement after submit resolves) while preserving X-2. Rejected: waiting for whole `start_job` (violates X-2); dropping `'unknown'` from `OpenLeases` without distinguishing 404 from unmapped states.
- Source: [ADR-0006 §1.2–§1.4, §3 (SQL-1–SQL-5)](adr/0006-f3-hardening-and-ownership.md), `plan/trap-hunt-verify.md` (#1, #7, #8, missed #1–#2)
- Status: amended by D-120 and D-123 (SQLite-persisted `request_id` submit intent, unbounded `reconcileIntent`, session ref held until terminal/404, `OpenLeases` excluding `'unknown'`); pending implementation (H2, steps 5, 6, 7, 8, 9, 10, 12, 13, 14)

### D-114 Single-owner scheduling, transactional intake, and unified wait evaluation
- Date: 2026-11-28 · Decided by: H1 hardening amendment (D-113 read/apply rule)
- Decision:
  - (1) Each scheduling iteration wraps `readSnapshot(now) → core/queue.Evaluate(snap) → apply decisions[0]` in one `BEGIN IMMEDIATE` transaction, looping in-place with the same `now` until idle before `NextDeadline(now)` (no multi-decision buffering across transactions).
  - (2) Intake validation (aliases, declaration/repo/role checks, `submit_sha256` idempotency, and `reject_if_paused`) runs atomically inside the `task.submitted` `BEGIN IMMEDIATE` transaction.
  - (3) One pure `core/queue.Evaluate(snap) → (*Decision, WaitMap)` serves both the engine loop and `/v1` read endpoints (`GET /v1/queue`, `GET /v1/tasks/{id}`) inside one `store.ReadTx` (`BEGIN DEFERRED`) snapshot; `hostres_wait` stays a live pass-through from `leases` (never fabricated from `lease_json`).
  - (4) Startup checks referential integrity of active tasks' `role`, `repos[]`, and pinned retry `account_id` against loaded config (refusing startup if removed; `enabled: false` stays visible as `account_busy`).
- Why: removes the snapshot-to-apply gap for global invariants (`pause`, `agent_slots`, `account.max_concurrent`), the `reject_if_paused` TOCTOU race, torn multi-query reads, and scheduler-vs-read wait drift (hazards 3, 9, 12; D-113).
- Source: [ADR-0006 §1.1](adr/0006-f3-hardening-and-ownership.md), `plan/trap-hunt-verify.md` (#3, #9, #12)
- Status: amended by D-121 and D-123 (matched live `hostres_wait`, fail-closed startup config check on missing/disabled pinned account + preserved loader rule, intake replay before `reject_if_paused`); pending implementation (H2, steps 4, 5, 6, 12)

### D-113 Design reviews check every read/apply boundary; two rounds of one class stop the patching
- Date: 2026-11-28 · Decided by: Dima
- Decision:
  - (1) Every design, spec and test-gate review asks the same question at each boundary where state is read in one place and applied in another (async worker, cache, snapshot, external call): what can change between the read and the apply? Prefer a design that makes the answer "nothing" by construction over one where correctness depends on remembering a check.
  - (2) If the same class of finding appears in two review rounds in a row, fix rounds stop. The step gets a design review before any further patch.
- Why: hostres step 4 needed five rounds (reviews 0012–0017) for one class of stale reads before a structural change (hostres D-097) removed it. faro step 3 needed five rounds (0010–0015) for duplicated validation. In both cases the class was visible by round 2.
- Source: chat with Dima, 2026-11-28
- Status: active


### D-112 Stopping rule for review rounds; critical steps merge after a Codex verdict or Dima's explicit acceptance
- Date: 2026-11-28 · Decided by: Dima
- Decision:
  - (1) If a fix round is followed by a verification that finds only `exotic` findings with no silent corruption, the findings go to `docs/exotic-failures.md` and the step merges. Another round is not run.
  - (2) Critical steps merge only after an `accept` from a Codex review. Dima may accept explicitly instead; step 3 merged this way after verification 0015, which found loud failures only, and its residuals moved to status Next.
  - (3) Roles: Codex writes the tests and reviews; Gemini writes the code, or Codex does when Gemini is unavailable. Codex never reviews code that Codex wrote.
- Why: step 3 went through five verification rounds (0010–0015), and each round produced narrower findings. The rule stops the tail while keeping silent defects blocking.
- Source: chat with Dima, 2026-11-28
- Status: active


### D-111 Step 3l one-table parity: agent-supplied value constraints generate both core validators and wire descriptions
- Date: 2026-11-27 · Decided by: orchestrator amendment to `plan/f3-03l-fix.md` (implemented on `f3-step3-fix`)
- Decision: The agent-facing wire schema profile (ADR-0003 §4, NFR-19) forbids `minLength`, `maxLength`, `pattern`, `not`, and custom formats, so core's value constraints cannot be expressed as JSON Schema keywords in `contracts/wire/`. Instead, `internal/contractgen/agent_constraints.go` holds one table (`researchAgentFieldConstraints`, cross-checked against `gate.v1` and `common.v1`) for every non-enum agent-supplied string field of `result.research.v1` (control-character policy, key rule, Unicode rune length bounds, reserved fixed gate option IDs, and `default_option` rule). From that single table, `make contracts` generates both (1) `core/task/research_constraints_gen.go` (used exclusively by `validateResearchResultBody` and `parseDecisionQuestion`, with no hand-written value checks outside the table) and (2) the field descriptions in `contracts/wire/result.research.v1.json` (mirrored in `contracts/result.research.v1.json` so `TestWireCopies` stays exact). Violations remain loud `invalid_output` failures (D-107). Review 0014's three exotic findings are registered as `X-12`..`X-14` without bespoke fixes, and `NextDeadline` sub-second ordering is queued in `docs/status.md` for step 4.
- Why: prevents agent-facing wire instructions and core value validation from ever drifting (review 0014 `continue research` finding) while keeping the strict Claude/OpenAI wire profile intact. Rejected: relaxing the wire profile to add `minLength`/`maxLength`/`pattern` or keeping hand-written core checks alongside hand-written descriptions.
- Source: `plan/f3-03l-fix.md` (Amendment), `docs/reviews/0014-f3-step3k-verify-sol.md`, `plan/f3-03i-fix-log.md`, `docs/exotic-failures.md` (X-12..X-14), `acceptance/step3/review0014_test.go`
- Status: active (implemented on `f3-step3-fix`)

### D-110 Step 3k generic rules: schema-exact validators and decode canonicalisation, representable delivery refs, contiguous attempt sequences, and contract-generated decision rules
- Date: 2026-11-27 · Decided by: verification 0013 + brief `plan/f3-03k-fix.md` (implemented on `f3-step3-fix`)
- Decision: (1) Hand-written validators accept exactly what the JSON Schema accepts (never stricter or looser), and JSON numbers representing signed zero (`-0`, `-0.000e+2`) are canonicalised to `0` at decode (`contract/decode` and `contract.Decimal.UnmarshalJSON`); `validNonNegativeDecimal` matches JSON Schema `minimum: 0`. (2) A success is never recorded with an unrepresentable value: `delivery.v1` bounds `ref` to 471 UTF-8 characters so `path@sha` always fits `outcome.delivery_ref` (512 characters); paths > 471 characters fail schema validation and settle as `invalid_output` with no delivery outcome (superseding the 3i null-ref fallback in D-108). (3) A loaded task aggregate whose runs do not form a contiguous `1..N` attempt sequence per stage is corrupt; `validateState` fails closed with `(Output{}, err)` on every `Apply` call, and `requiredRetryRoute` never searches past `attempt-1`. (4) `internal/contractgen` derives the `decision_auto_default` fixed-`cancel` exception and reserved fixed option ids from `gate.v1` `x-faro-gate-kinds.decision` + `common.v1` `auto_default_option` and enforces parity with every agent-facing `result.*` contract and its generated `contracts/wire/` copy.
- Why: closes all four verification 0013 findings (signed-zero accounting loss, oversized delivery ref loss, gapped attempt wrong-account retry, and agent-facing wire contract drift) by generic rules rather than case-by-case handling (D-107).
- Source: `docs/reviews/0013-f3-step3j-verify-sol.md`, `plan/f3-03k-fix.md`, `plan/f3-03i-fix-log.md`, `acceptance/step3/README.md` (3k AC-1..AC-4), `docs/exotic-failures.md` (X-4, X-9..X-11)
- Status: active (implemented on `f3-step3-fix`)

### D-109 Step 3j principles: per-component metadata preservation, unified agent string boundary, stopping-only timed defaults, and shipped decision auto-default
- Date: 2026-11-27 · Decided by: review 0012 + acceptance 3j defaults (implemented on `f3-step3-fix`)
- Decision: (1) Terminal metadata is validated per component (`sanitizeTerminalMetadata`): invalid transcript refs (including relative paths not starting with `/`) or malformed/duplicate-`n` invocation rows settle the run as `failed(protocol_error)` with `CloseRun`, discarding only the invalid/ambiguous component while preserving every independently valid unambiguous invocation (and its usage) and a valid transcript. (2) One boundary validator (`validAgentText`) enforces valid UTF-8 and rejects NUL, disallowed C0 controls (allowing `\t`/`\n`/`\r` only in multiline text), DEL (`0x7F`), and C1 controls (`U+0080`..`U+009F`) across every agent result string (including `delivery.ref`), stored records, and submitted task text; bad delivery refs take `invalid_output` before success is recorded. (3) `internal/contractgen` rejects any `auto_default_option` whose effect is not `cancel` or that requires human-supplied answer values, and `failure.default` must be an `auto_default_option`; `core/task` enforces the same invariant on deadline creation and `system` timeout answers. (4) A waiting `execute` retry carrying `retry_after` with `resumed_from == nil` fails closed with `(Output{}, err)` at admission if its failed predecessor run is missing or inconsistent. (5) Under the shipped `agent_default: true` decision policy, when `decision_auto_default` is enabled the agent may set `question.default_option` to the generated fixed stopping auto-default (`cancel`) without placing it in `question.options`, opening a timed decision gate answered by `system` at the deadline.
- Why: closes review 0012's 3 new majors (silent accounting loss, silent reference loss, unsafe timed auto-resume) and partials R5-1, R5-3, R5-6, and 0011 R5-4 by principle (D-107).
- Source: `docs/reviews/0012-f3-step3i-review.md`, `plan/f3-03j-fix.md`, `plan/f3-03i-fix-log.md`, `acceptance/step3/README.md` (3j AC-1..AC-5), `docs/exotic-failures.md` (X-3, X-5, X-7..X-9)
- Status: active (implemented on `f3-step3-fix`)

### D-108 Step 3i boundary rules: persistable output, identity guards, nanosecond UTC cap, and fixed-default decision gates
- Date: 2026-11-27 · Decided by: acceptance 3i defaults (implemented on `f3-step3-fix`)
- Decision: (1) `core/task` validates `result.research.v1` and `delivery.v1` bodies against their declared contracts and semantic rules (incoming invalid → `invalid_output` with `CloseRun`; stored invalid → error + `Output{}`). (2) Malformed terminal metadata (duplicate invocation `n` or `offset_end < offset_start`) settles as `failed(protocol_error)` with persistable empty invocations, nil transcript, and `CloseRun` (recorded cancel wins). (3) Delivery `path@sha` counts UTF-8 characters up to 512; an oversized join or null component keeps delivery success with null `delivery_ref`. (4) Vault deliver admits require repo lease `second-brain` and null route; execute admits require a route; pinned execute retries with missing/null predecessor route fail closed with error; hostres identity pins `(lease_id, session_id)` and a resolved null ref closes the first-observation window. (5) Decision gates always validate the agent default against the agent's own options; when `x-faro-gate-kinds.decision.agent_default` is `false`, core emits the table's fixed options and default (allowing a stopping timeout when `decision_auto_default` is enabled); duplicate JSON members fail schema ingestion. (6) Gate resume sets `EnqueueSeq` and `UpdatedAt` from the answer envelope; UTC timestamps accept 0..9 fractional digits at wire and typed boundaries; supported typed JSON slices are deep-copied by value; `core/graph` enforces `common.v1` keys on stage ids, entry, edges, names, roles, and aliases.
- Why: closes post-merge reviews 0010 (`R5-1`..`R5-13`) and 0011 (`R5-1`..`R5-8`) with general boundary validation per D-107.
- Source: `acceptance/step3/README.md` (Rules 6–10), `acceptance/step3/REPORT.md` (Amendment 3i), `plan/f3-03i-fix-log.md`, `docs/reviews/0010-f3-step3-postmerge-review.md`, `docs/reviews/0011-f3-step3-postmerge-review-sol.md`
- Status: active (implemented on `f3-step3-fix`)

### D-107 Fix by consequence, not by rarity; exotic failures get one generic fail-closed path and go to a register
- Date: 2026-11-27 · Decided by: Dima + orchestrator
- Decision: (1) **Silent corruption is always fixed**, however rare: a wrong grant, lost accounting, a task stuck with nobody seeing it. (2) **Exotic environment failures** (disk full, I/O errors, a failed database commit, clock jumps) get one generic treatment: crash-only, then restart and recover from the database. There is no bespoke recovery per case. For faro the daemon follows the same crash-only rule once it has a store (step 5); core stays pure and rejects inputs at the boundary. (3) **Odd inputs our own tools never produce** (NUL in text, precision beyond what core compares, oversized multibyte paths) are rejected at the boundary by one general validation. (4) Reviewers tag every finding `realistic` or `exotic`. Exotic findings are fixed only if they cause silent corruption; otherwise they are closed by (2)/(3) or accepted. (5) **Every exotic failure we know of is recorded** in `docs/exotic-failures.md`, whether it was found in review, planning or tests. Each entry gives the failure, the current handling, the consequence, the source, and what doing it properly would take, so that it can be picked up later.
- Why: hostres step 4 needed five review rounds, mostly over in-memory rollback after failed commits, and every round found new paths. faro review 0010 mixed real defects with exotic inputs. A single host with a single user can accept loud failures; it cannot accept silent ones. Dima asked that rare failure types still be written down so that they can be revisited.
- Source: chat with Dima, 2026-11-27; hostres reviews 0010, 0011 and the Sol verification of step 4; faro reviews 0010, 0011
- Status: active. Revisit if there is ever more than one host or user.


### D-106 Model roles until the Claude weekly reset (Thu 2026-12-03): spare Claude, spend Codex
- Date: 2026-11-27 · Decided by: Dima + orchestrator
- Decision: for this repo, until the reset: acceptance tests by Codex (gpt-6.2-astra, account sasha); spec-and-tests gate (D-096) by Gemini 4 Neon (agy); implementation by Gemini 4 Neon (agy, account auto); code review and fix verification by Codex (account sasha). Every pair stays cross-family (test author vs implementer, reviewer vs implementer, gate vs test author). Claude Opus is kept for the chat and for a final verification only where no other family qualifies.
- Why: Dima, 27.11: Claude has under half its weekly limit left and the chat must stay alive; a second Codex account (sasha) has two weekly resets that expire on 11/30 and 12/1 and should be used up. This also gives a first data point on other implementers and test authors (runs ledger).
- Source: chat with Dima, 2026-11-27; D-054, D-055, D-096
- Status: active until 2026-12-03, then revert to D-055 unless the ledger shows otherwise


### D-105 Loader diagnostics report the smallest error in `(instance path, keyword)` order
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: when schema validation produces multiple leaf errors, `contract/decode` (and therefore `worktype.Load`) reports the lexicographically smallest `(instance path, keyword)` by plain string order of the JSON Pointer, independent of Go map iteration order.
- Why: deterministic diagnostics across repeated loads of one invalid file (review 0007 R3-16). Rejected: taking the validator's first cause, which inherits randomized map order.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decision 8), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-16)
- Status: active (merged with Ф3 step 3, 27.11)

### D-104 Gate-kind table is generated from `x-faro-gate-kinds` with no hand-written option literals in core
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: `internal/contractgen` generates a `// Code generated` Go table (`contract/gate_kinds_gen.go`) directly from `contracts/gate.v1.json` `x-faro-gate-kinds`, and no hand-written file under `core/` holds a string literal equal to a gate option id or effect.
- Why: single source of truth from the contract (ADR-0002 §4, review 0007 R3-11). Rejected: duplicating option ids, effects, defaults, and actors by hand in `core/task`.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decision 7), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-11)
- Status: active (merged with Ф3 step 3, 27.11)

### D-103 Only `end_reason = client_release` counts as faro's own release
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: while a run is `starting` or `running`, a stored lease view stops the run (`stopping(lease_lost)` + `stop_job`) iff its state is `unknown`, or it is neither `queued` nor `granted` and its `end_reason` is not `client_release`. Faro's own `client_release` settles the projection without issuing `stop_job`; `client_cancel` is not treated as own in `starting`/`running`.
- Why: matches ADR-0001 §9 and `event.v1` own-release exception while ensuring abandoned/cancelled leases still stop an active run (review 0007 R3-3). Rejected: stopping on every non-`queued`/non-`granted` state.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decision 6), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-3)
- Status: active (merged with Ф3 step 3, 27.11)

### D-102 Route identity is pinned for ladder retries (`limit`, `transient`) and `resumed_from` runs
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: a ladder retry of `limit` or `transient`, and any run with `resumed_from`, is admitted only with its predecessor's `(cli, model, effort, account_id)` (`route.source` may differ). Fresh session-loss retries and runs after a gate resume are not route-pinned.
- Why: preserves ADR-0001 §6 and FR-34 route affinity without blocking fresh retries or human-resumed runs (review 0007 R3-6). Rejected: allowing silent route switches on retry or pinning fresh retries.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decision 5), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-6)
- Status: active (merged with Ф3 step 3, 27.11)

### D-101 Reject reasons: `schema_invalid` for mispaired gate answers, `invalid_transition` for ref or route mismatches
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: a `gate.answered` whose `extend_budget_s` presence/absence does not match `x-faro-gate-kinds` is rejected with `schema_invalid` (gate stays open). A foreign or `null` `hostres_lease` in `stage_run.started` after a lease was already observed, an unfenced deliver admit, or a retry admitted with another route is rejected with `invalid_transition`.
- Why: cleanly separates payload pairing errors from state/identity transition guards (review 0007 R3-1, R3-2, R3-6, R3-9). Rejected: using `stale_run` for identity mismatches or silently ignoring stray `extend_budget_s`.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decisions 4–5), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-1, R3-2, R3-6, R3-9)
- Status: active (merged with Ф3 step 3, 27.11)

### D-100 Timestamp overflow or out-of-range returns a Go error with `task.Output{}`
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: every computed timestamp in `core/task` (gate deadlines, `retry_after`) uses checked arithmetic; any overflow or result outside the contract range `0001-01-01T00:00:00Z`..`9999-12-31T23:59:59Z` returns a Go error with exactly `task.Output{}` (never wrapped, clamped, or stored).
- Why: a duration that overflows the contract range means the config is inconsistent with the contract (NFR-4, review 0007 R3-14). Rejected: wrapping `time.Duration` into the past or rejecting the event.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decision 3), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-14)
- Status: active (merged with Ф3 step 3, 27.11)

### D-099 A `limit` failure without `resets_at` counts as `protocol_error`
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: a `stage_run.ended(failed, limit)` with `resets_at = null` is stored on the stage run as `protocol_error` and opens a `failure` gate at once with `context.failure_class = protocol_error` and no retry.
- Why: `limit` is exempt from the breaker, so retrying immediately without a reset timestamp could spin on an exhausted account (review 0007 R3-5). Rejected: scheduling an immediate waiting retry.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decision 2), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-5)
- Status: active (merged with Ф3 step 3, 27.11)

### D-098 Invalid `stage_run.ended(succeeded)` reports take the `invalid_output` failure path
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: a `succeeded` report whose `result.schema` disagrees with the stage's `output_contract`, whose `routing_key` the stage cannot produce, whose typed body `status` disagrees with `routing_key`, or whose decision question cannot produce a valid `gate.v1` record ends the run `failed(invalid_output)` with no stored result, sets `CloseRun`, and opens a `failure` gate at once (unless a recorded cancel wins).
- Why: the worker sends one terminal report, so rejecting it would strand the run (review 0007 R3-4, R3-10). Rejected: emitting `event.rejected` and leaving the run active.
- Source: `acceptance/step3/REPORT.md` (amendment 3e, decision 1), `plan/f3-03f-fix.md`, `docs/reviews/0007-f3-step3-code-review.md` (R3-4, R3-10)
- Status: active (merged with Ф3 step 3, 27.11)

### D-097 dev.repo pipeline: hard role invariants plus tier presets for model choice
- Date: 2026-11-27 · Decided by: Dima + orchestrator
- Decision: (1) Invariants enforced in faro code, not configurable: the acceptance-test author and the implementer are of different model families; every reviewer is of a different family from the implementer (D-054); the implementer never changes `acceptance/`; the spec-and-tests review gate (D-096) runs before implementation for `standard` and `critical`. (2) Models per role come from a small set of tier presets chosen per step, not free per-task picks: `mechanical` (docs, renames, lint: Sonnet or Neon medium, no cross-family review), `standard` (tests Opus, code Neon high, review Opus through agy), `critical` (core, concurrency, host interaction: adds the pre-implementation gate, a Codex first review and the three-run gate). Preset contents live in config; tiers and invariants live in code. (3) faro records rounds and review findings per role and model so presets are tuned from data.
- Why: in Ф2/Ф3 the quality came from the roles (cross-family review found blockers same-family review missed; Opus-authored tests kept Neon honest) rather than from which model implemented; mechanical runs (3d lint fix, decision logs) were fine on cheap models, while critical steps needed the full chain. Free per-task model choice would make results incomparable. Rejected: only the implementer's model being configurable (the leverage is in the reviewer and test-author roles); a fully free role-to-model matrix per task.
- Source: chat with Dima, 2026-11-27; D-009, D-054, D-055, D-096; reviews 0005–0007, hostres 0008–0011
- Status: accepted direction for Ф4 (`dev.repo`); **not designed yet**. Gap found 2026-11-27: today faro records per stage run only tokens, time and route (FR-72, `/v1/insights` cost/time/failure_rate); there is no typed review result (no `result.review.v1` with findings by severity) and no rounds-per-role query. Ф4 starts with a design step (ADR + contracts + review, as in Ф1) that must cover the review result contract, the role/preset config and the insights query before any implementation. The preset contents are an initial guess to be tuned by that data.


### D-096 Spec-and-tests review gate before implementation; negative-input checklist for test briefs
- Date: 2026-11-27 · Decided by: Dima + orchestrator
- Decision: after the test author's run and before the implementation run, a model of a different family from the test author (Codex with a review bundle; Neon when Codex is rate-limited) reviews only the spec, ADR excerpts and acceptance tests for behaviour that is unpinned or pinned wrong and for spec ambiguities; ambiguities are decided before code. Every acceptance brief carries a checklist: a deliberately inconsistent variant for every input builder, a null case for every nullable field, boundary values taken from the schema, an oracle that derives the expected result from before-state and input, and a no-aliasing check after the call.
- Why: about half of the majors in faro review 0007 and several in hostres 0010/0011 were tests pinning wrong behaviour or never feeding inconsistent inputs, which cost a full test-amend plus fix round each. Rejected: changing the test author (the implementer's family must stay different, and Codex is the scarcest quota).
- Source: chat with Dima, 2026-11-27; faro review 0007, hostres reviews 0010, 0011
- Status: active from the next step (hostres step 5, faro step 4)


### D-095 Native Go fuzzing runs nightly, not in make check (deferred)
- Date: 2026-11-27 · Decided by: Dima
- Decision: add Go native fuzz targets (`go test -fuzz`) for decoders, config and pure-core transitions, run as a separate nightly job at idle CPU weight; inputs it finds are committed to `testdata/fuzz/` and then run as ordinary regression cases in `make check`. Not implemented now.
- Why: coverage-guided fuzzing finds inputs nobody thought of, which fixed-seed property tests do not; it is open-ended, so it cannot live in the per-step gate. Deferred to avoid loading the host during active development.
- Source: chat with Dima, 2026-11-27
- Status: deferred (no implementation until Dima schedules it)


### D-094 One check level; test-time budget is a warning; split only past 3 minutes
- Date: 2026-11-27 · Decided by: Dima
- Decision: `make check` runs everything (no fast/slow tiers for now). `scripts/check.sh` prints a WARNING (does not fail) when one package's tests exceed 60 s or the whole `make check` exceeds 3 min. `docs/status.md` records the `make check` wall time at every merge to main. When the total passes 3 min, revisit: long fuzzing, `realproc`/systemd/kill-matrix, `-race` and `-count=1` move to the pre-merge gate only, the regular run keeps fixed seeds; the merge gate always runs everything.
- Why: two tiers now would risk coverage drifting between them while the suite is fast (hostres 38 s, faro 5 s on 2026-11-27). Rejected: a failing time budget (a slow test is a signal, not a defect) and splitting into several Go modules (packages already give parallelism and per-package test caching; modules add versioning and pin churn).
- Source: chat with Dima, 2026-11-27
- Status: pending implementation (the warning lands in the next step of this repo; the 3-minute split is a trigger, not scheduled)


### D-093 Test git repos are isolated from the host's global git config and hooks
- Date: 2026-11-27 · Decided by: Dima
- Decision: every test that creates a git repo or commits runs git with `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1` and `core.hooksPath` set to an empty temp dir, using one shared test helper; an acceptance test proves that no fixture commit invokes a global hook.
- Why: in shuffler v1 the host's global gitleaks pre-commit/pre-push hook (`core.hooksPath=~/.git-hooks-global`) ran on every fixture commit and made the suite slow. Today the tests only read git (`ls-files`, `ls-tree`, `show`), but the worktree and merge-queue steps (step 11 vault lane `worktree`, Ф4 `dev.repo`) will commit. Rejected: unsetting the global hook on the host, which would weaken real commits.
- Source: chat with Dima, 2026-11-27
- Status: pending implementation (the first step whose tests create repos or commit; its acceptance brief must pin the helper and the hook test)

### D-092 Decision log and status page
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: decisions go in `docs/decisions.md` (D-NNN, in the same commit); `docs/status.md` is updated on every merge to main.
- Why: no single place said what was decided, when and by whom. Rejected: decisions only in briefs, fix logs and the vault.
- Source: [plan/docs-decisions.md](../plan/docs-decisions.md)
- Status: active

### D-091 Step 3: `worktype` loader outside core, accepted test defaults
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: the work-type loader is package `worktype` (strict decode); core gets `core/graph.New(contract.WorkType)`. Also the ladder readings, the settle rule (a terminal view is kept), unknown input = Go error, and `gate.v1 answer.extend_budget_s`.
- Why: core may not import `encoding/json` or the validator. Rejected: loader inside core.
- Source: `acceptance/step3/REPORT.md` and `plan/f3-03b-implement.md` on branch `f3-step3`; commits 8970d1b, 5b1b3ba, 9b1c35e
- Status: pending implementation (implemented on `f3-step3`, in review)

### D-090 staticcheck QF1001 stays enabled
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: the temporary `-QF1001` exclusion is removed; hits are fixed in code (3d) and in the step-3 tests (3c).
- Why: not recorded.
- Source: `plan/f3-03d-lint.md` on branch `f3-step3`; commits 9b1c35e, 9d8dae8
- Status: pending implementation (on `f3-step3`, in review)

### D-089 hostres is Linux-only; a Mac faro worker runs on faro slots
- Date: 2026-11-27 · Decided by: Dima
- Decision: hostres Ф2 supports Linux only; until a separate phase, a macOS faro worker uses faro's own slots, without hostres.
- Why: the Darwin boot clock and /proc differ, so support would be a second implementation (hostres review 0008, R4-10).
- Source: plan of record log 27.11; morning note 27.11; [ADR-0001 §Later Ф6](adr/0001-faro-architecture.md)
- Status: active (Ф6 remote workers pending implementation)

### D-088 No regex-valued lint exclusions
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (review 0006, accepted by orchestrator)
- Decision: `.golangci.yml` has no `exclusions.rules` with `path`/`text`; the acceptance `yaml.Kind` switch became exhaustive instead.
- Why: those values are regexes (NFR-19). Rejected: a scoped exclusion for the test file (1d).
- Source: [review 0006 R2-2](reviews/0006-f3-step1-fix-verification.md); [ADR-0005 §2](adr/0005-codegen.md); commits a6413a9, 9d2f5ef
- Status: active

### D-087 Endpoint format `faro-endpoint` on disk, no in-memory schema rewrite
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (review 0006, accepted by orchestrator)
- Decision: `common.v1#/$defs/endpoint` carries `format: faro-endpoint` (`unix:///abs/path` or `http://host:port`); the decoder compiles the schemas on disk; `decode.SchemaDocuments()` exposes them.
- Why: the in-memory rewrite (1d, R1-4) made the schema and the decoder disagree (NFR-2).
- Source: [review 0005 R1-4](reviews/0005-f3-step1-code-review.md), [review 0006 R2-1](reviews/0006-f3-step1-fix-verification.md); [ADR-0005 §2](adr/0005-codegen.md); 9d2f5ef
- Status: active

### D-086 Core `time` allowlist excludes the Local zone
- Date: 2026-11-27 · Decided by: gpt-6.2-astra and claude-opus-5-5 (reviews 0005, 0006; accepted by orchestrator)
- Decision: core may not call `LoadLocation`, `Unix*`, `Parse` or any `.Local`; `Date`/`ParseInLocation` only with `time.UTC`. Checked symbol by symbol.
- Why: these read `$TZ` or `/etc/localtime`, so output becomes host-dependent (NFR-6, NFR-8, NFR-12).
- Source: review 0005 R1-9, review 0006 R2-3; `acceptance/step1/REPORT.md` (1e); a6413a9
- Status: active

### D-085 Exact decimals for every schema `number`
- Date: 2026-11-27 · Decided by: gpt-6.2-astra (review 0005, accepted by orchestrator)
- Decision: every `"type": "number"` maps to `contract.Decimal`, a named string that keeps the validated literal; `1e400` is preserved exactly, not rejected. Mapping is by schema type, not Go name.
- Why: `float64` rounds `2^53+1` and fails on `1e400`.
- Source: review 0005 R1-1, review 0006 R2-4/R2-6; [ADR-0005 §2, Alternatives](adr/0005-codegen.md); 89ccfae, 9d2f5ef
- Status: active

### D-084 Strict lint and generation checks from review 0005
- Date: 2026-11-27 · Decided by: gpt-6.2-astra (review 0005, accepted by orchestrator)
- Decision: `exhaustive` with `default-signifies-exhaustive: false`; the kind→payload registry is generated and fails on mismatch; `check.sh` fails on untracked generated output (`_test.go` exempt); `api.v1.yaml` is parsed with yaml.v3; one signed `int64` def for `exit_code`.
- Why: a `default` hid new enum values, a hand-written registry compiled with wrong types, and a missing generated file passed CI.
- Source: review 0005 R1-2, R1-5–R1-8, review 0006 R2-11; [plan/f3-01d-fix-log.md](../plan/f3-01d-fix-log.md); 89ccfae
- Status: active

### D-083 Date-time and config defaults
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (1c test defaults, accepted by orchestrator)
- Decision: date-time needs upper-case `T` and `Z` and years 0001–9999; `hostres.session_ttl_s` is optional with default 300; no required property carries a default.
- Why: Go accepted year `0000`, which the old checker rejected; a default on a required property is dead.
- Source: review 0005 R1-14; `acceptance/step1/REPORT.md` (1c); 89ccfae
- Status: active

### D-082 hostres checkout drift is a skip at HEAD
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: an offline pin test, plus `TestHostresCheckoutDrift` when `~/dev/hostres` exists: a difference at the pinned commit fails; drift at HEAD skips with a message.
- Why: keep the old checker's signal without turning faro CI red when hostres moves on.
- Source: review 0005 R1-12; [plan/f3-01c-acceptance-amend.md](../plan/f3-01c-acceptance-amend.md); [ADR-0003 §11](adr/0003-contracts-and-codegen.md)
- Status: active

### D-081 Pin hostres `9b0b43d`; `wait_timeout_s` is an explicit `null`
- Date: 2026-11-27 · Decided by: gpt-6.2-astra (review 0005 R1-3, accepted by orchestrator)
- Decision: `hostres_lease_request` keeps `required: ["wait_timeout_s"]`; hostres step 3k fixed its generator to marshal `null`; faro re-pinned to `9b0b43d`.
- Why: dropping `required` changed faro's wire contract. Rejected: an optional field.
- Source: review 0005 R1-3; [ADR-0005 §2](adr/0005-codegen.md); `contracts/hostres/PIN.json`; c0e0bd3, bd870b1, 89ccfae
- Status: active (supersedes the pins of D-076 and D-078)

### D-080 Contract code generation reuses hostres ADR-0003
- Date: 2026-11-27 · Decided by: gemini-4-neon (accepted by orchestrator)
- Decision: go-jsonschema `--only-models` via the `tool` directive, jsonschema/v6 compiled at `init()`, strict single-pass decoding; models in `contract`, decoding and registry in `contract/decode`.
- Why: one design for both services. Rejected: hand-written models, registry or validator (NFR-2).
- Source: [ADR-0005](adr/0005-codegen.md); [plan/f3-01b-implement.md](../plan/f3-01b-implement.md); 3c5e7e5
- Status: active

### D-079 No `fmt` or `encoding/json` in `contract` or core
- Date: 2026-11-27 · Decided by: claude-opus-5-5 (1a tests, accepted by orchestrator)
- Decision: the closures of `contract` and `core/...` exclude `fmt`, `encoding/json`, `reflect`, `os`, `io/fs`, `net`, `regexp` and rand; raw payloads are `any` or typed unions; errors use `errors` and `strconv`.
- Why: `fmt` and `encoding/json` pull in `os`, `io/fs` and `reflect` (NFR-6).
- Source: `acceptance/step1/REPORT.md` open points 2–3; [ADR-0001 §1](adr/0001-faro-architecture.md)
- Status: active

### D-078 hostres `$id`s map to the `contractv1/types` leaf
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: faro's generated types use `github.com/Shiftuia/hostres/contractv1/types` (closure: `enum`, `types`); only `contract/decode` may import `contractv1`. Pin `5c7331f` at the time.
- Why: `contractv1` pulls `os`, `net/url`, `regexp` and jsonschema into core (raised in 1a).
- Source: [plan/f3-01a2-repin-leaf.md](../plan/f3-01a2-repin-leaf.md); [ADR-0005 Alternatives](adr/0005-codegen.md); 5b5fd45
- Status: active (pin superseded by D-081)

### D-077 Step tests live on the step branch; parallel runs use worktrees
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: acceptance tests are committed on the step branch and merge into main only with the implementation; parallel runs each get their own git worktree.
- Why: main must not go red; uncommitted tests of one step broke `make check` of another in a shared checkout.
- Source: morning note 27.11 (hostres 2a/3a lessons); [plan/f3-01a-acceptance.md](../plan/f3-01a-acceptance.md)
- Status: active

### D-076 Re-pin hostres to `e575bf7` in Ф3 step 1
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: step 1 re-pins hostres from `a7876d2` to `e575bf7` (`format: uuidv7` on broker ids, integer `maximum`s, required `ttl_s`).
- Why: hostres contracts changed after faro's design pin.
- Source: [plan/f3-01a-acceptance.md](../plan/f3-01a-acceptance.md); morning note 27.11; be2ce06
- Status: superseded by D-078, D-081

### D-075 Schema validator, not hand-written rules (hostres lessons are binding)
- Date: 2026-11-27 · Decided by: orchestrator
- Decision: decoding uses a JSON Schema validator (jsonschema/v6, refusing regexp engine), one `UseNumber` tree, duplicate-key and UTF-8 rejection, a lowerable 1 MiB cap, 32-byte numbers, 256-byte errors, `maximum` on every integer, `uuidv7` ids.
- Why: hostres review 0005 found hand-copied rules drifting from the schemas (7 majors). Alternative offered: a check generator from schemas, about +1 step.
- Source: morning note 27.11; [plan/f3-01a-acceptance.md](../plan/f3-01a-acceptance.md); [ADR-0005 §1](adr/0005-codegen.md)
- Status: active

## Ф1 design, steps 01–07 (2026-11-26)

### D-074 Ф3 is 14 implementation runs, gated per hostres step
- Date: 2026-11-26 · Decided by: orchestrator (default, Q16)
- Decision: 14 one-run steps plus 14 acceptance runs, the HQ panel and 10 real tasks; each step gates on the hostres Ф2 step it needs (H1, H3, H4, H5); a scenario belongs to the step that delivers its last piece; step 14 reruns all.
- Why: the old step 9 was two runs. Rejected: split 7 and 8 now (16 runs); merge back to 8–10 (1.5–2.5× overrun).
- Source: [phase-3-slice](phase-3-slice.md); [review 0004 V-15, V-16](reviews/0004-step06-diff-verification.md); [plan/07-fix-log.md](../plan/07-fix-log.md); b082dae
- Status: active (supersedes D-051, D-064)

### D-073 A recorded cancel wins at the task boundary
- Date: 2026-11-26 · Decided by: orchestrator (default, Q18)
- Decision: at `stage_run.ended`, a run with `stop_cause = cancel` or `pending_intent = cancel` stores its actual result, and the task becomes `cancelled` with no successor, retry or gate.
- Why: a cancel means "stop this task". Rejected: a result in grace still advances the task (the race decides the outcome).
- Source: [review 0004 V-11](reviews/0004-step06-diff-verification.md); [ADR-0002 §3](adr/0002-task-store.md); open-questions Q18
- Status: pending implementation (core part on `f3-step3`)

### D-072 The start claim re-checks run state atomically
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: `ClaimCommandAttempt` of a start_job updates only if the run is `starting`/`running` and has no stop_job, in one statement.
- Why: it also covers a `dispatched` start_job re-claimed after a crash. Rejected: cancel a pending start in the cancel transaction.
- Source: review 0004 V-10; [ADR-0001 §3](adr/0001-faro-architecture.md); [plan/07-report.md](../plan/07-report.md)
- Status: pending implementation (Ф3 step 6)

### D-071 The deliver job carries the research result
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: `job.v1` deliver carries `source_stage_run_id` and the validated `research` result from `stage_runs.result_json`, not a run-dir path.
- Why: the result is stored forever, so GC needs no look-ahead. Rejected: GC keeps `result.json` while a delivery may need it.
- Source: review 0004 V-9; [ADR-0004 §6](adr/0004-agent-runs.md); [plan/07-report.md](../plan/07-report.md)
- Status: pending implementation (Ф3 step 11)

### D-070 One push intent per logical delivery
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: `intent.json` lives in a per-task `delivery_dir` shared by every deliver attempt; the first resolved path is never re-derived.
- Why: a retry could otherwise pick a different note path (V-14).
- Source: review 0004 V-14; [ADR-0001 §13](adr/0001-faro-architecture.md); [ADR-0004 §1](adr/0004-agent-runs.md)
- Status: pending implementation (Ф3 step 11)

### D-069 Resolve the lease before reporting `started`
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: stop and Recover resolve a `lease.json` without a lease id (replay in the live session, lookup by request in an ended one, never replay in a newer one) before `stage_run.started`.
- Why: one ordering rule, no new schema. Rejected: a writer operation that binds the lease later.
- Source: review 0004 V-3, V-4; [ADR-0001 §9](adr/0001-faro-architecture.md); [plan/07-report.md](../plan/07-report.md)
- Status: pending implementation (Ф3 steps 7–8)

### D-068 hostres history loss starts a new generation
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: `410 cursor_unknown`, a lower rev, or a 404 for a recorded lease raises `history_gen`; the watcher re-reads every open lease, and `(gen, rev)` orders views.
- Why: a hostres restore invalidates lease revisions (V-5).
- Source: review 0004 V-5; [ADR-0001 §9](adr/0001-faro-architecture.md); [plan/07-fix-log.md](../plan/07-fix-log.md)
- Status: pending implementation (Ф3 step 7)

### D-067 Step 07 is the last design step
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: every remaining finding becomes a fix plus a step-by-step scenario in `acceptance-scenarios.md`; from here fault-injection tests verify the design, with no paper review.
- Why: three paper reviews kept finding recovery bugs in an ever larger design.
- Source: [plan/07-close-v.md](../plan/07-close-v.md); [acceptance-scenarios](acceptance-scenarios.md)
- Status: active

### D-066 No more full design-review rounds
- Date: 2026-11-26 · Decided by: Dima
- Decision: after step 06, Codex verifies only the diff, then Dima reviews, then Ф2/Ф3 start with acceptance tests (kill at any point) written by a separate model before code.
- Why: the third review (Gemini) again found 6 blockers.
- Source: plan of record log 26.11; [review 0004](reviews/0004-step06-diff-verification.md)
- Status: active

### D-065 Wait attribution in three buckets
- Date: 2026-11-26 · Decided by: orchestrator (default, Q17)
- Decision: a decision's wait split is `paused`, `retry_backoff`, `contention`, computed from durable rows; hostres keeps its own per-reason split.
- Why: no pass-to-pass state in core (G-14). Rejected: per-reason contention with a persisted fold per waiter.
- Source: [review 0003 G-14](reviews/0003-gemini-review.md); [ADR-0001 §2](adr/0001-faro-architecture.md); open-questions Q17
- Status: pending implementation (Ф3 step 4)

### D-064 Ф3 is 13 one-run steps
- Date: 2026-11-26 · Decided by: orchestrator (default, Q16)
- Decision: 13 steps of one run each; hostres Ф2 step 1 is a hard prerequisite.
- Why: review 0003 measured a 1.5–2.5× overrun of the 8-run plan (G-17).
- Source: [plan/06-fix-log.md](../plan/06-fix-log.md); 982e40b
- Status: superseded by D-074

### D-063 Ф4 deploy problems recorded, not designed
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: Ф4 must solve (1) a stale deploy never downgrades production (`superseded`; the repo lease covers deploy and verify) and (2) self-deploy without a marker Catch-22.
- Why: designing Ф4 deploy now would repeat the speculative-schema cost (G-7, G-16).
- Source: [review 0003 G-7](reviews/0003-gemini-review.md); [ADR-0001 §Later](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф4)

### D-062 Ф3 run fixes that changed the design (review 0003)
- Date: 2026-11-26 · Decided by: gemini-4-neon (review 0003, accepted by orchestrator)
- Decision: a retry derives the next run in the failure's transaction (G-5); exit 69 is `spawn_error`, never `lost` (G-6); fencing token = the admitting event's seq (G-8); GC by the `.faro-owner` of a terminal run (G-9).
- Why: each closed a blocker or major; the rejected alternatives are in the ADRs' Alternatives sections.
- Source: [plan/06-fix-log.md](../plan/06-fix-log.md); [ADR-0004 Alternatives](adr/0004-agent-runs.md); 3727ead
- Status: pending implementation (Ф3 steps 3–8)

### D-061 One stored lease projection from the terminal view
- Date: 2026-11-26 · Decided by: gemini-4-neon (review 0003 G-10, accepted by orchestrator)
- Decision: `hostres_lease` is the only stored projection; receipts are acted on, never stored; a hostres event is only a trigger to GET the view (V-2).
- Why: settling stored receipts later raced. Rejected: storing receipts (step 05).
- Source: review 0003 G-10, review 0004 V-2; [ADR-0001 §9, Alternatives](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 step 7)

### D-060 Extra Ф3 cuts
- Date: 2026-11-26 · Decided by: orchestrator (default, Q15)
- Decision: drafts and edits, dependencies and `dependency_failed`, gate reminders, SSE, `/v1/routing`, `/v1/gates` go to Ф4; `artifacts`, `repo_leases`, `task_repos` fold into columns; several events merge (`stage_run.ended`, `command.finished`, `gate.closed`, `switch.set`).
- Why: the 10 exit tasks are independent and watched by a polling HQ panel. Rejected: drafts and deps in Ф3 (about half a run).
- Source: [plan/06-fix-log.md](../plan/06-fix-log.md); [ADR-0002 §Later](adr/0002-task-store.md); open-questions Q15
- Status: active

### D-059 Defer workspaces, comments and `report`; the manifest embeds the stage run
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: `workspaces`, `remove_workspace`, `task_comments` and the `report` type go to Ф4; `run-manifest.v1` = `stage-run.v1` + `faro_revision`, `written_at`, `cli_home`.
- Why: not needed by the Ф3 exit gate; the manifest duplicated 35 fields.
- Source: [plan/06-cut-and-fix.md](../plan/06-cut-and-fix.md); [ADR-0004 §5](adr/0004-agent-runs.md)
- Status: active

### D-058 No timer table; deadlines live on their owners
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: `timers` and `timer.fired` are deleted; deadlines are `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after`, `outbox.not_before`.
- Why: a second copy of each deadline was a cancellation hazard (G-5). Rejected: a timer table (steps 04–05).
- Source: [ADR-0001 §2, Alternatives](adr/0001-faro-architecture.md); [plan/06-fix-log.md](../plan/06-fix-log.md)
- Status: active

### D-057 Cut first, then fix; later phases only as prose
- Date: 2026-11-26 · Decided by: Dima
- Decision: `contracts/next/`, migrations 0002–0004, `db/queries/next/`, `config/work-types/next/` are deleted; Ф4–Ф6 exist as "Later" prose; each phase designs its contracts and one migration when it starts.
- Why: every Ф3 fix had to be made four times and Ф3 got no safer (G-16). Rejected: keep `next/` and the patch file.
- Source: [ADR-0003 §2](adr/0003-contracts-and-codegen.md); [review 0003 G-16](reviews/0003-gemini-review.md); plan of record log 26.11
- Status: active (supersedes D-041)

### D-056 CLI versions are pinned in automation's Ansible
- Date: 2026-11-26 · Decided by: Dima
- Decision: agent CLI versions are pinned in Ansible: codex 0.172.0 first; claude, agy and opencode later, as faro tasks.
- Why: gpt-6.2 models need a fresh codex CLI.
- Source: plan of record log 26.11; `cli_untested_version` alert in [ADR-0001 §12](adr/0001-faro-architecture.md)
- Status: active

### D-055 Model roles for implementation
- Date: 2026-11-26 · Decided by: Dima
- Decision: acceptance tests by Opus 5.5; code by Gemini 4 Neon via agy; reviews by Opus and Codex gpt-6.2-astra; mechanics by Sonnet 5.5. If Neon fails hostres, Opus writes faro's core.
- Why: not recorded beyond lifting the Opus-only rule.
- Source: plan of record log 26.11
- Status: active (supersedes D-002)

### D-054 Reviews by a different model family
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: a review is always by another model family than the author; faro's review stage must enforce it.
- Why: a same-family (Opus) reviewer missed all 6 blockers Codex found.
- Source: plan of record log 26.11; [review 0002](reviews/0002-cross-model-review.md)
- Status: active

### D-053 Step 05 defaults accepted by Dima
- Date: 2026-11-26 · Decided by: Dima
- Decision: ids derived from the input id; watchdogs inside `faro worker exec` (stop causes only `cancel`, `lease_lost`); worker intents in run-dir files; every stage, deliver included, under a hostres `light` lease.
- Why: replay gives byte-equal output; a faro restart never kills an agent. Rejected: recorded allocations, engine timers, intents as events.
- Source: [open-questions "Decided"](open-questions.md); [ADR-0001 §2, §6, Alternatives](adr/0001-faro-architecture.md); [plan/05-report.md](../plan/05-report.md)
- Status: active

### D-052 Self-deploy stops faro; deploy entrypoints are idempotent
- Date: 2026-11-26 · Decided by: Dima
- Decision: self-deploy stops the daemon for backup, migration and verify (was Q14); repo deploy entrypoints must be idempotent per revision.
- Why: nothing acknowledged after the backup is lost. Rejected: an online quiesce.
- Source: [review 0002 X-8, X-9](reviews/0002-cross-model-review.md); [open-questions "Decided"](open-questions.md); plan of record log 26.11
- Status: pending implementation (Ф4)

### D-051 Ф3 in 8 runs, reordered
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: Ф3 is 8 runs in the review's order; hostres Ф2 and its Go client precede the worker step.
- Why: review 0002 X-20.
- Source: [plan/05-xreview-fix.md](../plan/05-xreview-fix.md)
- Status: superseded by D-064

### D-050 Recovery contracts: intent, probe, one event
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: every side effect has a durable intent written before it, a probe after an ambiguous outcome, and one resulting event; release-gate outcomes are step-by-step scenarios.
- Why: review 0002 found lost or duplicated effects (X-1, X-2, X-7).
- Source: [ADR-0001 §13](adr/0001-faro-architecture.md); [acceptance-scenarios](acceptance-scenarios.md); [plan/05-fix-log.md](../plan/05-fix-log.md)
- Status: pending implementation (Ф3 steps 6–14)

### D-049 Vendor hostres contracts, never mirror
- Date: 2026-11-26 · Decided by: gpt-6.2-astra (review 0002 X-10, accepted by orchestrator)
- Decision: `contracts/hostres/v1/` holds hostres's schemas byte for byte at `PIN.json`; faro `$ref`s what it sends and projects what it receives (`unknown` for new enum values).
- Why: a mirror drifts; stored data stays valid when hostres adds a value.
- Source: [ADR-0003 §11](adr/0003-contracts-and-codegen.md); [plan/05-fix-log.md](../plan/05-fix-log.md); 1f9b51a
- Status: active

### D-048 Align with hostres 05
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: no child leases (a stage declares its whole need); every payload runs under `hostres exec` (exit 77 = denied); cancel by request = replay the stored request, then release; events keyed by broker id + event UUID, cursor committed with the import.
- Why: hostres 05 removed nested leases and added the confirm fence.
- Source: [plan/05-xreview-fix.md](../plan/05-xreview-fix.md); [ADR-0001 §9](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 steps 7–8)

### D-047 Invocations are the only usage record
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: agent usage lives only on `invocations`; run and task totals are sums.
- Why: run-level copies disagreed (X-19).
- Source: [review 0002 X-19](reviews/0002-cross-model-review.md); [ADR-0001 §12](adr/0001-faro-architecture.md)
- Status: active

### D-046 Quota-aware routing waits for Ф4
- Date: 2026-11-26 · Decided by: orchestrator (default, Q13)
- Decision: Ф3 runs one claude account with Opus and no pools; a `limit` waits until the reset time.
- Why: pools need two tables, a collector and `/v1/routing`, useful only with Fable or codex.
- Source: open-questions Q13; [ADR-0001 §7](adr/0001-faro-architecture.md)
- Status: active

### D-045 A verified rollback ends `done(rolled_back)`
- Date: 2026-11-26 · Decided by: orchestrator (default, Q12)
- Decision: after a verified rollback the task is `done(rolled_back)`.
- Why: the code landed, so children proceed. Rejected: `failed(rolled_back)`, which blocks children.
- Source: open-questions Q12; [review 0001 F-12](reviews/0001-design-review.md)
- Status: pending implementation (Ф4)

### D-044 Discord notifications and the wall budget are in Ф3
- Date: 2026-11-26 · Decided by: orchestrator (default, Q11)
- Decision: gates and alerts notify Discord, and the wall budget (FR-38) runs, in Ф3.
- Why: the 10 real tasks need gates seen without polling; a looping agent has no other watchdog.
- Source: open-questions Q11; [phase-3-slice](phase-3-slice.md) steps 9, 13
- Status: pending implementation (Ф3 steps 9, 13)

### D-043 A lost lease stops the run
- Date: 2026-11-26 · Decided by: orchestrator (default, Q10)
- Decision: a run whose hostres lease is lost is stopped (`lease_lost`) and resumed under a new lease.
- Why: the host never runs unaccounted work. Rejected: review 0001's "let it finish".
- Source: open-questions Q10; [review 0001 F-23](reviews/0001-design-review.md); [ADR-0001 §5](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 steps 3, 8)

### D-042 The `regexp` ban covers faro's own packages
- Date: 2026-11-26 · Decided by: orchestrator (default, Q9)
- Decision: the lint covers every faro package, tests included; third-party code (the schema validator, drivers) may use `regexp` internally.
- Why: no schema uses `pattern`, so no regex is evaluated. Rejected: banning such dependencies (several hundred lines of own checks).
- Source: open-questions Q9; morning note 27.11 (same answer for hostres)
- Status: active

### D-041 Future-phase schemas in `contracts/next/`
- Date: 2026-11-26 · Decided by: orchestrator (review 0001 F-32 default)
- Decision: Ф4–Ф6 schemas live in `contracts/next/` with a phase patch file; migrations split by phase.
- Why: keep Ф3 code free of later values.
- Source: [plan/04-fix-log.md](../plan/04-fix-log.md) F-32; f0963dd
- Status: superseded by D-057

### D-040 Every enum column is a `CHECK`
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: every enum column has a `CHECK (col IN (…))` with an `-- enum:` marker; a later phase widens it by the SQLite table rebuild.
- Why: the step 02 brief requires it. Rejected: lookup tables for high-churn enums (F-32 part 3).
- Source: [ADR-0003 §10](adr/0003-contracts-and-codegen.md); [plan/04-fix-log.md](../plan/04-fix-log.md) F-32
- Status: active

### D-039 Pure core: inputs versus derived events
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (review 0001 F-17, accepted by orchestrator)
- Decision: `Apply(state, input, ids) → (state, derived, commands)` and `Schedule(snapshot) → decisions`; input and derived kinds are disjoint (`x-faro-origin`); one owner per column group.
- Why: blocker F-17: decisions and events had several writers.
- Source: [review 0001 F-17](reviews/0001-design-review.md); [ADR-0001 §2](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 steps 3–4)

### D-038 Claude and sandbox spikes with recorded fallbacks
- Date: 2026-11-26 · Decided by: orchestrator (review 0001 F-24, F-34 defaults)
- Decision: a Ф3 spike checks `stream-json` + `--json-schema` + `--resume` (fallback: `--output-format json` per invocation) and the user-unit sandbox (fallback: allowlist, docker shim, post-run checks, `sandbox: degraded`); rate-limit shapes come from v1 logs.
- Why: the flag combinations faro needs are undocumented.
- Source: [ADR-0004 §3, §7](adr/0004-agent-runs.md); [plan/04-fix.md](../plan/04-fix.md)
- Status: pending implementation (Ф3 step 2)

### D-037 One `research` declaration with aliases
- Date: 2026-11-26 · Decided by: orchestrator (review 0001 F-6 default)
- Decision: one `research` work type; `research.repo`, `research.multi`, `research.web` are intake aliases with fixed repo counts and options.
- Why: the three declarations differed only by workspace and options.
- Source: [review 0001 F-6](reviews/0001-design-review.md); [ADR-0002 §5](adr/0002-task-store.md)
- Status: active

### D-036 The worker acquires the hostres lease
- Date: 2026-11-26 · Decided by: orchestrator (review 0001 F-2 default)
- Decision: `Worker.Prepare` submits the lease and reports it in `stage_run.started`; core emits no lease commands.
- Why: a hostres wait can last hours and would break per-host hostres in Ф6. Rejected: lease acquisition as outbox commands.
- Source: [ADR-0001 §9, Alternatives](adr/0001-faro-architecture.md); [plan/04-fix-log.md](../plan/04-fix-log.md) F-2
- Status: pending implementation (Ф3 step 8)

### D-035 hostres client side per `client-integration.md` §1
- Date: 2026-11-26 · Decided by: orchestrator (accepted hostres defaults)
- Decision: faro session TTL 300 s, secret in a 0600 file, lease id known at enqueue, fence = lease seq, contract `hostres.v1`; hostres alerts reach faro via `/v1/events` from Ф3; FIFO by lease seq within a class.
- Why: hostres H-29 lists what faro must change.
- Source: [plan/04-fix.md](../plan/04-fix.md) addendum; [open-questions "Decided"](open-questions.md); [ADR-0001 §9](adr/0001-faro-architecture.md)
- Status: active

### D-034 Agent session capture: hooks only
- Date: 2026-11-26 · Decided by: Dima
- Decision: Ф3 keeps raw stdout/stderr per invocation, a transcript pointer (no copy), `run-manifest.v1`, per-invocation usage, CLIs on the account home; raw logs ≥ 30 days, manifests forever, never served. No unified format now.
- Why: the raw corpus doubles as the NFR-18 replay set; a normaliser can come later from real data.
- Source: plan of record log 26.11; [ADR-0004 §5](adr/0004-agent-runs.md)
- Status: pending implementation (Ф3 steps 8–9)

### D-033 Observability is first-class
- Date: 2026-11-26 · Decided by: Dima
- Decision: structured logs and retention, tokens, cost, run and wait time per reason, lease telemetry, `/health` and alerts, built on the event log and read queries.
- Why: Dima's request.
- Source: plan of record log 26.11; [ADR-0001 §12](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 steps 12–13)

### D-032 No borrow, no yield
- Date: 2026-11-26 · Decided by: Dima + orchestrator
- Decision: hostres classes are queue order only; borrow, GPU yield and the 5-minute start guarantee leave hostres v1; faro removes every yield dependency.
- Why: interactivity is not the main requirement now; do not over-engineer.
- Source: plan of record log 26.11; [ADR-0001 §9](adr/0001-faro-architecture.md); [plan/04-fix-log.md](../plan/04-fix-log.md) decision 7
- Status: active

### D-031 Identity ids are UUIDv7; order is writer seq
- Date: 2026-11-26 · Decided by: Dima
- Decision: every id is UUIDv7 (`format: uuid`, since Ф3 step 1 `uuidv7`), generated outside the core; order, cursors and fencing use the writer's integer seq; unit names use 32 hex digits.
- Why: removes every need for `pattern` on ids (hostres lesson H-1).
- Source: plan of record log 26.11; [ADR-0001 §2](adr/0001-faro-architecture.md); [plan/04-fix.md](../plan/04-fix.md) decision 2
- Status: active

### D-030 No regex anywhere
- Date: 2026-11-26 · Decided by: Dima
- Decision: no `regexp` import in the module, tests included, and no `pattern`/`patternProperties` in any schema; any regex needs Dima's approval. The same day's earlier allowance of `pattern` for id formats was withdrawn.
- Why: v1 decided from prose with ~40 regexes.
- Source: plan of record log 26.11; [ADR-0003 §3](adr/0003-contracts-and-codegen.md); NFR-19; AGENTS.md
- Status: active

### D-029 Quota pools per model
- Date: 2026-11-26 · Decided by: Dima
- Decision: pools get `applies_to` (models or families); a candidate is eligible only if every applicable pool is above its reserve; `/v1/routing` and HQ show remaining, reset and reserve per account × pool.
- Why: per-model limits inside one CLI (Claude Fable, agy Gemini Pro) were not modelled.
- Source: plan of record log 26.11; [plan/04-fix.md](../plan/04-fix.md) decision 4; [ADR-0001 §Later](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф4, see D-046)

### D-028 Step 02 Ф4 defaults
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: repo contract file `faro-contract.toml`; `loop_exhausted` accept → integrate with a reason; `dependency_failed` wait → park.
- Why: v1's `repo-contract.toml` must stay readable; a "wait" on a terminal parent never ends.
- Source: [plan/02-report.md](../plan/02-report.md); [plan/03-review.md](../plan/03-review.md)
- Status: pending implementation (Ф4 redesigns them, D-057)

### D-027 Generators and two schema profiles
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: full draft 2020-12 for records, events and API; agent outputs use the Claude ∩ OpenAI subset with stripped wire copies; go-jsonschema, jsonschema/v6, json-schema-to-typescript; generated code is committed.
- Why: per-kind payload validation stays fail-closed. Rejected: one agent profile for all, `oneOf` unions, Protobuf/CUE, hand-written types.
- Source: [ADR-0003 §4, §7](adr/0003-contracts-and-codegen.md); b7d977c
- Status: active

### D-026 HQ Agents tab moves to faro in Ф5
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: the HQ Agents tab switches wholly to faro `/v1` in Ф5; its Kanban and shuffler parts are removed; the tab name is Dima's call at the HQ review.
- Why: not recorded.
- Source: plan of record log 26.11
- Status: pending implementation (Ф5)

### D-025 Stable pool ids from the usage collector
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: automation's usage collector gets a stable id per window as an adjacent Ф4 step; faro models `pool_id` as an opaque string.
- Why: v1 matched windows by label (the N1 root cause).
- Source: [plan/01-report.md](../plan/01-report.md) item 4; [plan/02-contracts.md](../plan/02-contracts.md)
- Status: pending implementation (Ф4)

### D-024 Minimal HQ read-only tasks panel in Ф3
- Date: 2026-11-26 · Decided by: Dima
- Decision: an adjacent HQ step builds a read-only tasks panel on `/v1` in Ф3.
- Why: HQ is Dima's only UI; without it he reviews the 10 research tasks only through Randy and the CLI.
- Source: [plan/01-report.md](../plan/01-report.md) item 5; plan of record log 26.11
- Status: pending implementation (after Ф3 step 12)

### D-023 Roles through a config bridge
- Date: 2026-11-26 · Decided by: orchestrator (Q8)
- Decision: permission ceiling, default model and work types come from `[roles.<id>]`; an agent-skills step before Ф4 adds them to `role.yaml`, plus a `researcher` role.
- Why: `role.yaml` v1 lacks these fields.
- Source: [plan/02-contracts.md](../plan/02-contracts.md); [ADR-0001 §8](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 step 5)

### D-022 Intake while paused is accepted and queued
- Date: 2026-11-26 · Decided by: orchestrator (Q7)
- Decision: a paused faro accepts and queues tasks with reason `paused`; `reject_if_paused` opts out.
- Why: not recorded beyond the default.
- Source: [plan/02-contracts.md](../plan/02-contracts.md); [ADR-0001 §10](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 step 6)

### D-021 Self-deploy waits for zero active runs
- Date: 2026-11-26 · Decided by: orchestrator (Q6)
- Decision: self-deploy starts only with no active runs.
- Why: not recorded beyond the default.
- Source: [plan/02-contracts.md](../plan/02-contracts.md); [open-questions "Decided"](open-questions.md)
- Status: pending implementation (Ф4)

### D-020 Ф4 ships claude and codex; agy follows its fixtures
- Date: 2026-11-26 · Decided by: orchestrator (Q5)
- Decision: Ф4 runs claude and codex; agy joins in native `--json-schema` mode if its fixtures pass, else in file mode.
- Why: agy 1.5.18 has `--json-schema` but is untested.
- Source: [plan/02-contracts.md](../plan/02-contracts.md); [plan/04-fix.md](../plan/04-fix.md) decision 8; [ADR-0004 §Later](adr/0004-agent-runs.md)
- Status: pending implementation (Ф4)

### D-019 Gate answers from the CLI and Discord
- Date: 2026-11-26 · Decided by: Dima
- Decision: gates are answered from the CLI and the Discord adapter; HQ answers later through `POST /v1/gates/{id}/answer` with an actor.
- Why: not recorded.
- Source: [plan/02-contracts.md](../plan/02-contracts.md); plan of record log 26.11; [ADR-0002 §5](adr/0002-task-store.md)
- Status: pending implementation (Ф3 step 12)

### D-018 A gate default applies by itself only if it stops
- Date: 2026-11-26 · Decided by: orchestrator (Q3)
- Decision: only stop or wait defaults apply at a deadline; approvals never auto-approve.
- Why: not recorded beyond the default.
- Source: [plan/02-contracts.md](../plan/02-contracts.md); [ADR-0002 §4](adr/0002-task-store.md)
- Status: pending implementation (Ф3 steps 3–4)

### D-017 Accounts ordered by weekly headroom
- Date: 2026-11-26 · Decided by: orchestrator (Q2)
- Decision: among eligible accounts, the highest remaining weekly headroom in % wins; ties go by config order.
- Why: not recorded beyond the default.
- Source: [plan/02-contracts.md](../plan/02-contracts.md)
- Status: pending implementation (Ф4)

### D-016 v1 runs no work while faro is built
- Date: 2026-11-26 · Decided by: Dima
- Decision: v1 takes no work; all other work is paused; a repo's v1 work stays parked until it moves; no `reserved_external`.
- Why: there is then no overlap of two executors on one host to model.
- Source: [plan/02-contracts.md](../plan/02-contracts.md) Q1; plan of record log 26.11 and §10
- Status: active

### D-015 Step 01 baseline accepted
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: task state and stage-run state are separate; waits are typed reasons, not states; `succeeded` = a valid typed result, `failed` = none, one retry ladder; every human stop is a typed gate; no triage, no auto-reclaim.
- Why: v1 hid routing in triage and decided from prose.
- Source: [ADR-0001 §5–§6](adr/0001-faro-architecture.md); [ADR-0002 §3–§4](adr/0002-task-store.md); [plan/01-report.md](../plan/01-report.md); 88dbe5a
- Status: pending implementation (Ф3 step 3)

## Plan of record (2026-11-26)

### D-014 Stack
- Date: 2026-11-26 · Decided by: Dima (Go), claude-opus-5-5 (details, accepted by orchestrator)
- Decision: one static Go binary; SQLite WAL with a single writer; sqlc, goose; Go types from JSON Schema; `exhaustive`, depguard, forbidigo, go-arch-lint.
- Why: static binary, exhaustiveness, agent iteration cost. Rejected: Python refactor, TypeScript, Rust, Postgres, Temporal/Restate/DBOS.
- Source: [ADR-0001 §11, Alternatives](adr/0001-faro-architecture.md)
- Status: active

### D-013 Single writer, transactional outbox, pure core
- Date: 2026-11-26 · Decided by: claude-opus-5-5 (accepted by orchestrator)
- Decision: one engine loop writes; one input per transaction with its outbox rows; adapters are idempotent by command id; core has no IO, clock or filesystem.
- Why: v1 kept facts in several stores and had a 38-module import cycle.
- Source: [ADR-0001 §1–§3](adr/0001-faro-architecture.md); plan §5.3
- Status: pending implementation (Ф3 steps 3–6)

### D-012 How faro is built
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: Randy runs `claude -p` sessions on briefs `plan/NN-*.md`; each returns schema JSON; Randy checks the AC and reports to Dima. Spec-lite, contracts before logic, acceptance tests from a separate run. v1 is not used to build faro.
- Why: ready target tests cut agent regressions (TDAD: 1.8 % vs 6.1–9.9 %).
- Source: plan of record log 26.11 and §8; AGENTS.md
- Status: active

### D-011 Name and repos
- Date: 2026-11-26 · Decided by: orchestrator
- Decision: v2 is **faro**; repos `~/dev/faro` and `~/dev/hostres` (GitHub Shiftuia, private).
- Why: the faro shuffle is the perfectly deterministic riffle shuffle.
- Source: plan of record log 26.11; README.md; 98d04a7
- Status: active

### D-010 Remote workers on any available machine
- Date: 2026-11-26 · Decided by: Dima
- Decision: remote workers may be any available machine; the first scope is faro-run command stages.
- Why: not recorded.
- Source: plan of record log 26.11; [plan/01-report.md](../plan/01-report.md) item 9; [ADR-0001 §Later Ф6](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф6)

### D-009 Roles are first-class
- Date: 2026-11-26 · Decided by: Dima
- Decision: roles and profiles are mandatory; a role composes with a work type (effective permission = stage ∩ ceiling).
- Why: not recorded.
- Source: plan of record log 26.11; [ADR-0001 §8](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 steps 5, 9)

### D-008 Multi-CLI, multi-subscription routing, simplified
- Date: 2026-11-26 · Decided by: Dima
- Decision: keep routing across several CLIs and accounts, as an ordered most-specific `(work type × stage × tier) → candidates` table.
- Why: not recorded beyond "keep, simplify".
- Source: plan of record log 26.11; [ADR-0001 §7](adr/0001-faro-architecture.md)
- Status: pending implementation (Ф3 one account; Ф4 full)

### D-007 v1 is untouched
- Date: 2026-11-26 · Decided by: Dima
- Decision: no R1–R3 fixes and no life-support card in v1; product cards are rewritten when their repo moves; the 3 shuffler-core cards are archived.
- Why: not recorded.
- Source: plan of record log 26.11 (§11 q6–q7)
- Status: active

### D-006 No preempt
- Date: 2026-11-26 · Decided by: Dima
- Decision: preempt is not carried over; faro has no yield either.
- Why: classes, borrow and hold were to replace it (borrow later deferred, D-032).
- Source: plan of record log 26.11 (§11 q5); [ADR-0001 §9](adr/0001-faro-architecture.md)
- Status: active

### D-005 hostres is a separate, mandatory service
- Date: 2026-11-26 · Decided by: Dima (separate repo proposed by orchestrator)
- Decision: hostres is its own daemon and repo; faro cannot run work without it and has no off mode; without cgroups hostres runs in slots mode.
- Why: three equal clients and its own contract version; no second code path.
- Source: plan of record log 26.11 (§11 q3); [ADR-0001 §9, Consequences](adr/0001-faro-architecture.md)
- Status: active

### D-004 Own task store; Hermes Kanban becomes a read-only archive
- Date: 2026-11-26 · Decided by: Dima
- Decision: faro owns tasks, gates and events in its SQLite DB; no hand-moved board; HQ is the only human UI.
- Why: Kanban reclaims claims, routes to triage and cannot claim in faro's transaction. Rejected: a Kanban adapter, beads, Plane and others.
- Source: [ADR-0002 §1, Alternatives](adr/0002-task-store.md); plan of record log 26.11
- Status: pending implementation (Ф3; Kanban import Ф5)

### D-003 Straight to v2
- Date: 2026-11-26 · Decided by: Dima
- Decision: build v2 now, without waves or a shadow mode; v1 runs until v2 is ready, then each repo moves as its pause lifts.
- Why: not recorded beyond the answer. Rejected: refactor v1 in Python.
- Source: plan of record log 26.11 (§11 q1); [ADR-0001 Alternatives](adr/0001-faro-architecture.md)
- Status: active

### D-002 All shuffler work on Opus 5.5
- Date: 2026-11-26 · Decided by: Dima
- Decision: all shuffler work runs on Opus 5.5; on a quota limit, wait for the reset rather than change model.
- Why: not recorded.
- Source: plan of record log 26.11 and §10
- Status: superseded by D-055

### D-001 Fabro for ideas only
- Date: 2026-11-26 · Decided by: Dima + orchestrator
- Decision: Fabro is not the base; only its ideas are taken.
- Why: see plan §4 ("fork or own").
- Source: plan of record log 26.11
- Status: active
