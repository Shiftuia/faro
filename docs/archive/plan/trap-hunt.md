> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3–§6 and docs/status.md.

# Trap Hunt: Design-Level Hazards in Remaining Steps

Read-only design audit across **hostres** (`/home/shiftuia/dev/hostres` `main`, `/home/shiftuia/dev/hostres-wt/step4` `f2-step4`) and **faro** (`/home/shiftuia/dev/faro` `main`), covering hostres step 4j / step 5 (plus pending D-076, D-079) and faro steps 2, 4–14.

Both recent multi-round churns had the same root cause: correctness depended on every path remembering a guard across a split boundary rather than removing the boundary by construction — async worker reads vs. single writer in hostres step 4 (`reviews/0012`–`0017`, fixed by D-097), and duplicated validation across schemas, core, and DDL in faro step 3 (`reviews/0010`–`0015`, fixed by D-111/D-113).

Below are **12 concrete design-level hazards** already present in the ADRs, contracts, DDL, SQL queries, and step plans, ranked by expected cost (review-round churn likelihood × blast radius), followed by **the three changes to make before those steps start**.

---

## Summary Table (Ranked by Expected Cost)

| Rank | Repo | Steps | Hazard | Class | Churn Likelihood |
|---:|---|---|---|---|---|
| 1 | faro | 7, 8, 14 | Concurrent `start_job`/`stop_job`/`leases` races over `lease.json`, `sessions_file`, and `ResetHostresHistory` | 1, 2, 3 | **High** |
| 2 | faro | 4–6, 9, 11–12 | Duplicated validation & contract/DDL drift (`cost_usd REAL`, `agent_slots` 0 vs 1, NUL-truncated `CHECK`s, ungenerated `x-faro-*`) | 5 | **High** |
| 3 | faro | 4, 6, 12 | Stale multi-decision `Schedule` batches, un-rechecked global invariants, split `Job` assembly, duplicated wait-reason logic | 1, 5, 6 | **High** |
| 4 | faro | 4, 6, 13 | `outbox` `dispatched` state overloaded (`LIMIT` starvation + accidental re-claim `stale_attempt`); `send_notification`/`run_maintenance` retry gaps | 2, 3, 4, 6 | **High** |
| 5 | hostres | 4j, 5 | Remaining read-outside-writer & finality traps (`confirm` `/proc`, `bind_peer` pidfd & Phase A bypass, `writer_stall` vs D-096, `MemAvailable` lag) | 1, 2, 3, 4 | **High** |
| 6 | faro | 4–6, 12, 13 | Mixed-precision RFC 3339 `TEXT` comparisons across all 7 SQLite queries (`queue.sql` & `read_api.sql`), not just `NextDeadline` | 4, 5 | **High** |
| 7 | faro | 7, 13 | Literal bugs in `queue.sql` (`OpenLeases` infinite `unknown` reset loop, unfenced `AdvanceHostresCursor`, `SettleLease` dropping pre-`started` views) | 1, 2, 3 | **High** |
| 8 | faro | 8, 9, 10, 14 | Worker `Recover`/`Collect` ambiguities (crash before `exec.json`, `--collect`, killed repair turns) and `FR-58` `live_path` false positives / lost baseline | 2, 3, 4 | **High** |
| 9 | faro | 4, 5, 6, 8, 11 | In-memory config edits stranding pinned retries; impossible `job.paths.temp_root` contract in pure core; unowned `faro-contract.toml` errors | 2, 3, 5 | **Medium–High** |
| 10 | faro | 6 | Non-intake `EventByIdempotencyKey` replay ignores payload conflicts and `event.rejected` outcomes | 2, 6 | **Medium** |
| 11 | faro | 11, 14 | Vault `deliver` pushing paths > 471 chars before `delivery.v1` validation, unspecified `slug(title)` (Cyrillic), and `intent.json` overwrite on ambiguous push | 2, 3, 6 | **Medium** |
| 12 | faro / hostres | faro 12; hostres 5 | Torn multi-query reads in faro `/v1` read API (`read_api.sql` without `ReadTx` + dual `hostres_wait` source); `hostres run` exit/signal/env state machine | 1, 2, 6 | **Medium** |

*(Class legend: 1 = read outside owner / applied later; 2 = dual source of truth; 3 = restart/recovery reconstruction; 4 = deadlines/timers depending on in-memory state; 5 = duplicate validation; 6 = "every path must remember X".)*

---

## Ranked Hazards

### 1. Concurrent `start_job`, `stop_job`, and `leases` races over `lease.json`, `sessions_file`, and `ResetHostresHistory`
- **Repo / Steps / Refs:** `faro`, steps 7 (`0007-leases`), 8 (`0008-worker`), 14 (`0014-killmatrix`). `docs/adr/0001-faro-architecture.md` §3, §5, §9, §13; `docs/adr/0004-agent-runs.md` §1; `docs/acceptance-scenarios.md` G-1h, G-2b, G-2e, R-9; `core/task/apply.go:539-545`; `core/task/ended.go:855-860`.
- **Hazard class:** 1, 2, 3 — This is the exact mirror of hostres step 4, spread across two concurrent worker goroutines, two disk files (`lease.json`, `sessions_file`), SQLite, and hostres.
- **Concrete failures:**
  1. **Unserialized `start_job` vs. `stop_job` on `lease.json` and `StartTransientUnit`:** `stop_job` dispatches while `start_job` is in flight (X-2). If `stop_job` runs *before* the already-claimed `start_job` writes `lease.json`, `stop_job` sees no `lease.json`, records `stage_run.started(hostres_lease: null)` and `stage_run.ended(stopped)`. Then the in-flight `start_job` writes `lease.json {S, C}` and submits `C` to hostres — leaking a **live, granted hostres lease for a terminal `stopped` run** that faro rejects any observation for (`core/task/ended.go:859`) and never releases until session TTL expiry.
  2. **Unit spawned after `stage_run.ended(stopped)`:** In G-2b, `stop_job` resolves `L`, releases `L`, calls `StopUnit` (sees no unit yet), and emits `stage_run.ended(stopped)` — *then* the racing `start_job` calls `StartTransientUnit`. That violates ADR-0001 §5 ("`stage_run.ended` sent only once the unit is inactive") and leaves an untracked unit behind.
  3. **Premature retiring-session secret deletion:** ADR-0001 §9 drops a retiring session `S` from `sessions_file` once no `OpenLeases` row and no active run's `lease.json` names `S` without a lease id. If `Prepare` reads `current = S`, then `heartbeat` gets `session_ended` and rotates `S` to `retiring`, then the retirement scan checks `runs/*/lease.json` (not written yet) and deletes `S`'s secret, and *then* `Prepare` writes `lease.json {S, C}` and submits, the submit intent is permanently orphaned without `S`'s secret (breaking G-2e/V-4).
  4. **Double `ResetHostresHistory`:** Both the SSE event subscriber (`410 cursor_unknown`) and any per-lease long-poller (lower `rev` or `404`) can trigger `ResetHostresHistory` concurrently, bumping `history_gen` from `0 → 1 → 2` so `gen=1` baseline re-reads are silently ignored or raced against `gen=2`.
- **Likelihood:** **High.** Steps 7 and 8 are already flagged in `phase-3-slice.md` as the largest steps; without a single owner, reviews will find new worker/watcher/rotation interleavings every round.
- **Structural alternative:**
  1. **Per-`stage_run_id` in-process cancellation barrier in `dispatch`:** `dispatch` holds a `{cancel, done}` handle for each locally running `start_job` goroutine. Before `stop_job` touches `lease.json`, hostres, or systemd, it calls `cancel()` and awaits `<-done` so the local `start_job` has fully unwound. Combined with `ClaimCommandAttempt` (V-10, which forbids any *new* `start_job` claim once `stop_job` exists), `start_job` and `stop_job` become **strictly serialized** on `lease.json`, submit, and `StartTransientUnit` (and after a crash there is no local goroutine to wait for).
  2. **Single coordinator goroutine in `leases`:** One serialized owner owns `sessions_file`, `current -> retiring` rotation, pending submit-intent refcounts, and `history_gen`. `Prepare` obtains a lease-submit handle `(S, token)` from the coordinator (incrementing `S`'s active-intent refcount *before* returning `S`), writes `lease.json`, submits, and releases the handle only after `lease_id` is durably recorded; `retiring` never drops `S` while its refcount > 0. History resets carry `(observed_gen)` and are idempotent inside the same coordinator, which cancels all `observed_gen` long-pollers/subscribers via a per-generation context before running one unconditional re-read.

---

### 2. Duplicated validation & contract/DDL drift across steps 4–12 (the faro step 3 rounds 0010–0015 class)
- **Repo / Steps / Refs:** `faro`, steps 4 (`0004-core-queue-ops`), 5 (`0005-store-config-roles`), 6 (`0006-engine-intake`), 9 (`0009-claude-runner`), 11 (`0011-vault`), 12 (`0012-read-api-cli`). `db/migrations/0001_init.sql:82,196,242,246,251,260`; `contracts/config.v1.json:157,687-690`; `contracts/api-write.v1.json:40,84-88`; `contracts/event.v1.json:714`; `contracts/task-spec.v1.json:19,25`; `contracts/repo-contract.v1.json:19`; `docs/adr/0005-codegen.md` §2; `docs/decisions.md` D-085, D-111.
- **Hazard class:** 5 — Duplicate validation of one rule across JSON Schema, `contract/decode`, pure `core/*`, loaders, `api`, and SQLite `CHECK` constraints.
- **Concrete failures (already present in the repo):**
  1. **`invocations.cost_usd REAL` silently violates D-085:** `0001_init.sql:196` stores `cost_usd` as `REAL` (`float64`), and `read_api.sql:47,83` computes `sum(i.cost_usd)` in SQLite float64. Under D-085 (`ADR-0005`), `contract.Decimal` guarantees exact decimal preservation (including `2^53+1` and `1e400`). Persisting a schema-valid `1e400` or high-precision decimal either fails SQLite `STRICT` / becomes `Inf` or silently rounds, making `TaskTotals`/`InsightCost` disagree with `events.payload_json`.
  2. **Contradictory `agent_slots` lower bound (`0` vs `1`):** `config.v1.json:157` sets `agent_slots minimum: 1`, while `api-write.v1.json:40`, `event.v1.json:714`, and `0001_init.sql:242` all allow `value = 0` (`BETWEEN 0 AND 64`). If `api`, `core/ops`, and `core/queue` disagree on whether `agent_slots = 0` is valid (an effective pause) or rejected, step 4 and step 6 will churn immediately.
  3. **SQLite `length()` NUL-truncation traps beyond `gates.question`:** Review 0012 caught `"\u0000Proceed"` passing `core/task` and failing `tasks.title` `CHECK (length(title) BETWEEN 1 AND 200)` (`0001_init.sql:82`). The exact same SQLite NUL-truncation applies to `switches.reason` (`0001_init.sql:246`), `alerts.subject` (`0001_init.sql:260`), and `task.cancelled`/`gate.answered` reasons — and under D-107 crash-only, a `CHECK` failure after `core/ops.Apply` accepts an input will **crash the daemon** instead of rejecting the input cleanly.
  4. **Un-generated `x-faro-*` rules:** `config.v1.json` `x-faro-loader-rules`, `api-write.v1.json` `x-faro-http-status` (18 codes vs. 9 `reject_reason` codes), `task-spec.v1.json` semantic rules (`acceptance` contiguous `1..k`, single `primary` repo), and `repo-contract.v1.json` (`env[].name` byte loop, `rel_path`) are prose today. Hand-writing them separately in `core/ops`, `config`, `intake`, `api`, and `worker` will replay step 3's rounds 0010–0015.
- **Likelihood:** **High.** This is literally the class that cost faro step 3 five review rounds.
- **Structural alternative:**
  1. **Generate zero-stdlib shared primitive validators (`contract/check_gen.go`) and `x-faro-http-status` map from `internal/contractgen`:** Extend D-111's one-table generation so `Key`, `UUID`, `SHA256`, `GitSHA`, `AbsPath`, `RelPath`, `AgentText` (UTF-8, no NUL/C0/C1), `Timestamp`, enum checks, and HTTP error mappings have **one generated source** callable by both `contract/decode` and pure `core/*` (`core/task`, `core/ops`, `core/queue`).
  2. **Store `invocations.cost_usd` as exact canonical decimal `TEXT`** in `0001_init.sql` (summing exact decimals in Go in `read_api`, never SQLite `REAL`), and pin `agent_slots` bounds identically across `config.v1`, `api-write.v1`, `event.v1`, and `0001_init.sql` before step 4.
  3. **Mandatory SQLite persistence property test in step 5:** Every accepted `core/task` and `core/ops` output (including fuzzed/boundary strings) is inserted into an in-memory `0001_init.sql` DB automatically, catching any core-vs-DDL `CHECK` mismatch on run 1.

---

### 3. Stale multi-decision `Schedule` batches, un-rechecked global invariants, split `Job` assembly, and duplicated wait-reason logic
- **Repo / Steps / Refs:** `faro`, steps 4 (`0004-core-queue-ops`), 6 (`0006-engine-intake`), 12 (`0012-read-api-cli`). `docs/adr/0001-faro-architecture.md` §2; `docs/adr/0002-task-store.md` §3, §5; `core/task/apply.go:119-184,368-444,625-666`; `docs/work-types.md` §1.4; `docs/status.md` Next item 3.
- **Hazard class:** 1, 5, 6.
- **Concrete failures:**
  1. **Global invariants (`pause`, `agent_slots`, `account.max_concurrent`) are NOT re-checked by `core/task.Apply`:** `core/task` only loads one task aggregate (`applyClaimed`, `applyAdmitted`). There is no SQLite `CHECK` or unique index enforcing `pause == 0`, `agent_slots`, or `account.max_concurrent` (only `repo_lease` has a partial unique index). If `Schedule(snap)` returns a slice of decisions and the engine submits them in separate transactions — or if an operator `switch.set(pause=1)` or `task.cancelled` interleaves between reading `snap` and applying decision `k` — `core/task.Apply` happily claims a task while paused or over-commits `agent_slots` / `account.max_concurrent`.
  2. **`reject_if_paused` TOCTOU:** `core/task.Apply(task.submitted)` (`apply.go:119-148`) does not see `switches`. If `api` checks `pause` on a read connection before submitting `task.submitted` to the engine, a concurrent `switch.set(pause=1)` commits in the gap and queues a task that requested `reject_if_paused: true`.
  3. **Split-brain `Job` assembly:** `core/task/apply.go:641-652` currently emits a stub `contract.Job` with empty `Paths`, `Repos`, `WorkspaceKind`, `LeaseRequest`, and `Spec`, because `agent`/`light` resource numbers (`1 / 3072 MiB`, `1 / 512 MiB`) live only in `docs/work-types.md` §1.4 prose (`status.md` Next item 3). If step 4 or step 6 patches the remaining `Job` fields in `engine` outside `core/task.Apply`, `start_job` has two writers and replay determinism (FR-27) breaks.
  4. **Duplicate scheduling vs. read-time wait reasons:** `core/queue.Schedule` (step 4) evaluates `paused`, `priority`, `agent_slots`, `account_busy`, `retry_backoff`, `repo_lease`, `hostres_unavailable`; `api` (step 12, FR-26) computes `waits[]` for `GET /v1/queue` and `GET /v1/tasks/{id}`. Implementing them in two places guarantees drift (e.g., `/v1/queue` shows empty `waits` for a task `Schedule` refuses to claim).
- **Likelihood:** **High.** Directly affects the core engine loop in steps 4, 6, and 12.
- **Structural alternative:**
  1. **One `BEGIN IMMEDIATE` transaction wraps `readSnapshot → core/queue.Evaluate(snap) → apply decisions[0]`:** The engine never buffers scheduler decisions across transactions or puts them behind external API inputs. It loops in-place until `Evaluate` yields no decision, then computes `NextDeadline(now)`. Nothing can interleave between snapshot and apply; global invariants hold by construction.
  2. **Single pure `core/queue.Evaluate(snap) → (nextDecision, waitsByEntity)`:** Both the engine loop and the read API (`GET /v1/queue`, `GET /v1/tasks/{id}`, inside one `ReadTx`) invoke the exact same pure function.
  3. **Single pure `intake.Validate(spec, snap)` inside the engine's `BEGIN IMMEDIATE` transaction** (handling aliases, repo/role rules, and `reject_if_paused` atomically against current `switches`), and move `agent`/`light` resource profile specs into `contracts/config.v1.json` (or a contract-generated table) so `core/task.Apply` builds the complete, schema-valid `job.v1` in one place.

---

### 4. `outbox` `dispatched` state overloaded (`LIMIT` starvation & `stale_attempt` stranding) + `run_maintenance`/`send_notification` retry gaps
- **Repo / Steps / Refs:** `faro`, steps 4 (`0004-core-queue-ops`), 5 (`0005-store-config-roles`), 6 (`0006-engine-intake`), 13 (`0013-ops`). `db/queries/queue.sql:45-67,78-82`; `db/migrations/0001_init.sql:40-60`; `contracts/event.v1.json:1270-1416`; `contracts/config.v1.json:492-496,578`; `docs/adr/0001-faro-architecture.md` §3.
- **Hazard class:** 2, 3, 4, 6.
- **Concrete failures:**
  1. **`DispatchableCommands` `LIMIT` starvation & accidental re-claim (`queue.sql:51,57`):** `DispatchableCommands` selects `WHERE o.state IN ('pending', 'dispatched') ORDER BY o.seq LIMIT max_rows` so crashed `dispatched` rows recover after restart. During normal operation, however, a running `start_job` stays `state = 'dispatched'` for 10–60 minutes! Once `max_rows` runs are active, `DispatchableCommands` returns **only** those already-running rows (lowest `seq`s) and **starves every newer `pending` command (`stop_job`, `start_job`, `send_notification`) forever**. Worse, `dispatch` must track an in-memory running set to avoid re-claiming those rows; any bug or race in that filter causes `ClaimCommandAttempt` to increment `attempts` for a live worker, so the live worker's eventual `stage_run.ended` is rejected as `stale_attempt`, silently stranding the task!
  2. **`send_notification` cannot back off durably (`0001_init.sql:58`):** `CHECK (not_before IS NULL OR kind = 'run_maintenance')` forbids `not_before` on `send_notification`. When Discord returns 429/5xx (`retryable: true`), `dispatch` has no durable backoff slot: leaving the row open causes a tight retry spin on every poll; marking it `failed` drops gate notifications on a transient blip; keeping backoff in memory loses it on restart and disagrees with `HealthCounts.outbox_due`.
  3. **`notify.per_kind_min_interval_s` has no durable store:** `config.v1.json:492` configures per-kind notification rate-limiting, while `notify.For(input, derived)` is pure and `0001_init.sql` has no table/column for last-notified timestamps.
  4. **Fragile `run_maintenance` self-rescheduling chain:** `ADR-0001 §3` says `command.finished` emits the next `run_maintenance` with `not_before = ts + interval` (contradicting `config.v1.json:578`, which says `created_at + interval`). There is no partial unique index preventing duplicate open scheduled `gc`/`backup` rows (e.g. `trigger: operator` + `trigger: schedule`), and if a failed `run_maintenance` (`ok: false`) closes the row without scheduling the next one, **GC and backups stop permanently** until restart.
- **Likelihood:** **High.** The `DispatchableCommands` query as written in `queue.sql` is guaranteed to break in step 6.
- **Structural alternative:**
  1. **Startup requeue instead of overloading `dispatched`:** In one transaction at daemon startup (after taking `lock_file`, before `dispatch` starts), execute `UPDATE outbox SET state = 'pending' WHERE state = 'dispatched'` (preserving `attempts >= 1` so `Recover` still runs on the next claim!). Then change `DispatchableCommands` to `WHERE o.state = 'pending'`. Actively running commands are never re-selected, `LIMIT` can never starve, and no in-memory running-set filter is needed for correctness.
  2. **Widen `0001_init.sql:58`** to `CHECK (not_before IS NULL OR kind IN ('run_maintenance', 'send_notification'))` so `send_notification` uses durable `not_before` backoff (bounded attempts → `failed` + `notification_failed` alert).
  3. **Make `core/ops` unconditionally emit the next scheduled `run_maintenance`** on every `command.finished` for a `trigger = 'schedule'` row (whether `ok: true` or `ok: false`, using `ts + interval` and updating `config.v1.json:578` to match), backed by a partial unique index for open scheduled rows per maintenance kind. Decide explicitly whether `per_kind_min_interval_s` reads `max(created_at)` from `outbox` in `notify` input or suppresses in `notifyout` with `command.finished(ok: true, message_ref: null)`.

---

### 5. Hostres remaining read-outside-writer & finality traps (`confirm`, `bind_peer`, `writer_stall`, `MemAvailable` lag)
- **Repo / Steps / Refs:** `hostres`, step 4j (`plan/f2-04j-writer-reads.md`, `docs/reviews/0017-f2-step4-design-options.md`) and step 5 (`docs/status.md` Next items 2–4; `docs/adr/0001-hostres-architecture.md` §2, §5.2, §7.2, §8; `docs/adr/0005-daemon.md`; `daemon/http.go:227-233,858-891`; `daemon/sys_linux.go:89-138`; `adapters/pidfd/pidfd.go:64-92`; `daemon/writer.go:967-1000,1996-2028`; `docs/decisions.md` D-070, D-076, D-077, D-095, D-096, D-097).
- **Hazard class:** 1, 2, 3, 4.
- **Concrete failures:**
  1. **`httpConfirmLease` reads `/proc/<pid>/cgroup` outside the writer (`http.go:874`):** 0017 flagged this as "still open" under Option B. Between `httpConfirmLease` reading `callerCgroup` and `handleConfirmLease` running in the writer, the peer can exit (leaving the slice empty) or slice verification can be invalidated; the writer receives only a stale `string`.
  2. **`readMemForCmd()` reads `/proc/meminfo` outside the writer (`http.go:228`) before D-076 (`MemAvailable` lag):** Under concurrent submits/releases, HTTP handler A reads `MemAvailable` before B grants; A then enters the writer with a stale `mem` snapshot. Combined with `ADR-0005 §4` ("failed timer `meminfo` preserves last valid sample"), D-076's `MemAvailable - recent_grants` check can both under- and over-admit.
  3. **`bind_peer=true` in step 5 (`FR-5`, `pidfd.go:64-79`, `writer.go:967-993`):**
     - `adapters/pidfd/pidfd.go:68-79` calls `PidfdOpen(pid)` then reads `/proc/<pid>/stat` without checking `pidfdAlive` *after* the stat read (unlike `sys_linux.go:100-109`). On a new `POST /v1/sessions {bind_peer: true}`, calling `PidfdOpen(pid)` re-introduces a PID-reuse window when the socket already gave us `SO_PEERPIDFD`!
     - `writer.go:967-993` expires a dead peer-bound session's `granted` leases to terminal `expired` **inside Phase A, before Phase B runs**, using a pre-transaction `peerProbe.leaseState`. That directly bypasses D-095's recovery gate ("nothing reaches a terminal transition before Phase B commits") — risking wrong counters/throttles on replaced slices.
  4. **In-memory `sessionExpiredPending` + `writer_stall` (FR-8, D-077) vs. D-096 deadline finality:**
     - `writer.go:1996-2013` keeps `sessionExpiredPending` only in memory (0016 finding #4: a second restart before Phase B finishes reverses a `410 ttl_elapsed` and gives the session a fresh TTL!).
     - In `writer.go:2028`, `evaluateElapsedSessionDeadlines(nowBootMs)` runs **at the very top** of `handleWriterCmd`. When step 5 implements FR-8 (`writer_stall > 1 s` extends every active session's expiry so **no session expires because of the stall**), running `evaluateElapsedSessionDeadlines` first will mark the session expired *before* the stall extension runs! Furthermore, measuring stall across idle sleeps will falsely trigger `writer_stall` whenever a deterministic test steps the fake boot clock by > 1 s.
- **Likelihood:** **High.** Every one of these sits directly in the scope of step 4j and step 5.
- **Structural alternative:**
  1. **Apply D-097 to all cheap procfs reads consumed by the writer:** Read `/proc/meminfo` (for D-076) and `peerPin.readCgroup` (re-checking `pidfdAlive` + slice `populated`) synchronously inside the consuming writer turn.
  2. **Persist `sessions.pending_end_reason` in `0001_init.sql`:** Any elapsed TTL or Phase A dead-peer detection persists `pending_end_reason` on the session row; Phase A *never* renews a session with `pending_end_reason != NULL` and *never* terminates a cgroup-mode `granted` lease before Phase B finishes reconciling slices. On `POST /v1/sessions {bind_peer: true}`, `dup()` the accepted `SO_PEERPIDFD` directly into `PidWatcher` instead of calling `PidfdOpen(pid)`.
  3. **Measure `writer_stall` strictly around active writer-turn + write-lock duration** (never across idle channel/timer waits), and apply the stall extension **before** `evaluateElapsedSessionDeadlines` inside the writer turn.

---

### 6. Mixed-precision RFC 3339 `TEXT` comparisons across all 7 SQLite queries (`queue.sql` & `read_api.sql`)
- **Repo / Steps / Refs:** `faro`, steps 4, 5, 6, 12, 13. `db/queries/queue.sql:23,38-43,52`; `db/queries/read_api.sql:70-72,86,93,105,110`; `core/task/apply.go:878` (`time.RFC3339Nano`); `docs/status.md` Next item 4.
- **Hazard class:** 4, 5.
- **Concrete failures:**
  - `docs/status.md` Next item 4 queues a fix *only* for `NextDeadline` (`queue.sql:38-43`). Because `time.RFC3339Nano` drops `.000000000` on whole seconds and ASCII `'.' (46) < 'Z' (90)`, `'2026-11-28T10:00:00.5Z' < '2026-11-28T10:00:00Z'` in SQLite!
  - Six **other** queries in `queue.sql` and `read_api.sql` have the exact same bug:
    - `queue.sql:23` (`SwitchRows`): `s.superseded_at > since` silently omits pause intervals superseded in the first fractional second of `since`, corrupting `paused_s` (FR-91).
    - `queue.sql:52` (`DispatchableCommands`): `o.not_before <= now` dispatches `run_maintenance` **early** when `now` is whole-second and `not_before` is fractional in the same second.
    - `read_api.sql:70-72` (`HealthCounts`): miscounts `outbox_due`, `outbox_oldest_due_at`, and `hostres_warnings_24h`.
    - `read_api.sql:86,93,105,110` (`InsightCost`, `InsightRunTimes`, `InsightWaits`, `InsightFailureRate`): `BETWEEN from_ts AND to_ts` silently drops/includes boundary rows.
- **Likelihood:** **High.** Already caught once in review 0012 (R5-9) and currently scoped too narrowly as a point fix in `status.md`.
- **Structural alternative:**
  - **Canonical fixed-width 30-char UTC storage format (`"2006-01-02T15:04:05.000000000Z"`) enforced by DDL `CHECK` and one `store.CanonicalTS` helper** (and `core/task.formatUTC`). Every stored timestamp and every SQL query timestamp parameter has identical length (30) and identical punctuation positions, making SQLite lexical comparison and `min()`/`max()`/`BETWEEN`/indexes **mathematically exact** across `0001..9999` with zero JSON Schema breakage (it is valid RFC 3339 UTC).

---

### 7. Literal bugs already sitting in `queue.sql` for `hostres_cursor`, `OpenLeases`, and `SettleLease`
- **Repo / Steps / Refs:** `faro`, steps 7 (`0007-leases`), 13 (`0013-ops`). `db/queries/queue.sql:83-112`; `db/migrations/0001_init.sql:178,271-277`; `core/task/ended.go:805-820,855-860`; `docs/acceptance-scenarios.md` L-6, R-9.
- **Hazard class:** 1, 2, 3.
- **Concrete failures:**
  1. **Infinite `ResetHostresHistory` loop on `404 unknown_lease` (R-9b):** `OpenLeases` (`queue.sql:96`) selects `json_extract(lease_json, '$.state') IN ('queued', 'granted', 'draining', 'unknown')`. After a hostres restore returns `404` for lease `M` and faro records `state = 'unknown'`, `OpenLeases` keeps returning `M` forever — so the next poll gets `404` again, which triggers `ResetHostresHistory` again in an infinite loop!
  2. **Unfenced `AdvanceHostresCursor` (`queue.sql:104-105`):** `ON CONFLICT (host_id) DO UPDATE SET instance_id = excluded.instance_id, seq = excluded.seq` has **no `history_gen` or monotonic `seq` predicate**. An in-flight SSE event from the pre-reset stream can overwrite `hostres_cursor` *after* `ResetHostresHistory` bumped `history_gen` and reset `seq = 0`, silently corrupting the cursor back to the old instance/seq.
  3. **`SettleLease` silently updates 0 rows before `stage_run.started` (`queue.sql:86-88`):** `SettleLease` requires `WHERE id = ? AND hostres_lease_id = ?`. Yet `core/task` explicitly allows `stage_run.lease_observed` *before* `stage_run.started` (`ended.go:859`, e.g. while `Prepare` queues in hostres for hours). While `stage_runs.hostres_lease_id` is still `NULL`, `core/task.Apply` accepts the observation and `SettleLease` silently updates **0 rows**, losing the projection and hiding the queued lease from `/v1/queue` and `OpenLeases`!
  4. **Useless partial index (`0001_init.sql:178`):** `stage_runs_open_lease` has `WHERE hostres_lease_id IS NOT NULL AND ended_at IS NULL`, which does not cover `OpenLeases` (which rightly scans already-ended runs whose leases are still `draining`).
- **Likelihood:** **High.** These are literal SQL bugs already committed in `db/queries/queue.sql`.
- **Structural alternative:**
  1. Remove `'unknown'` from `OpenLeases` (once a lease is settled as `unknown` in the current `history_gen`, stop polling it).
  2. Fence `AdvanceHostresCursor` with `WHERE host_id = ? AND history_gen = ? AND (instance_id <> ? OR seq < ?)` (`:execrows`), returning `0` rows on a stale generation so the old subscriber cleanly exits.
  3. Persist `stage_runs` from the full aggregate returned by `core/task.Apply` (one `UpdateStageRun` writer query, no second `WHERE` guard in `SettleLease` that can disagree with `core/task`), and populate `hostres_lease_id` / `hostres_session_id` on the first accepted `lease_observed` as well as on `stage_run.started`.

---

### 8. Worker `Recover`/`Collect` ambiguities and `FR-58` `live_path` false positives / lost baseline
- **Repo / Steps / Refs:** `faro`, steps 8 (`0008-worker`), 9 (`0009-claude-runner`), 10 (`0010-permissions-realproc`), 14 (`0014-killmatrix`). `docs/adr/0004-agent-runs.md` §1, §3, §4, §7; `docs/acceptance-scenarios.md` G-1a–d, L-3, L-4, L-5, R-3; `hostres/docs/open-questions.md` #10.
- **Hazard class:** 2, 3, 4.
- **Concrete failures:**
  1. **Unmapped failure modes between `hostres exec` and `worker exec`:** `ADR-0004 §1` classifies exit codes `77`/`69`/`2`/`timeout` when `exec.json` is absent, and uses `exit.json` when `exec.json` is present. It leaves three gaps: (a) `hostres exec` succeeds (`confirmed_at != null`) and execs `faro worker exec`, which is killed (OOM/SIGKILL 137) or exits 1/2 *before* writing `exec.json` — no row in the table covers it; (b) `worker exec` writes `result.json` (or `inv-1.stdout` finishes with a terminal event) and is SIGKILLed at stop-grace expiry *before* writing `exit.json` — `Collect` is unspecified on whether `result.json` wins or `lost` wins; (c) a repair turn (`inv-2`) is killed mid-stream while `inv-1.stdout` had a terminal event — naive `Collect` either misclassifies from `inv-1` or drops `inv-1`'s token usage.
  2. **Transient unit `--collect` vs. restart recovery:** If units are started with `--collect`, systemd immediately garbage-collects an exited unit (`ExecMainStatus`, `Result`) while faro is down, so `Recover` cannot read `ExecMainStatus = 69/77/2` or `Result = timeout` after restart (G-1a, L-4, R-3)!
  3. **`FR-58` `live_path` check loses baseline on restart and false-fires on human edits:** `ADR-0004 §7` checks that `live_path` checkouts' HEAD and status are unchanged after a `ro` stage, else `permission_violation`. First, the pre-run baseline of `live_path` is not in `job.json`, `stage_runs`, or `ADR-0004 §1`'s run-dir file table, so a faro restart during the run (G-1b) loses it. Second, `live_path` is Dima's live working tree (`~/dev/faro`, etc.) — if Dima edits or commits a file while a 20-minute research task runs in its isolated `ro-main` worktree, `Collect` falsely fails the research run with `permission_violation`!
- **Likelihood:** **High** across steps 8–10 and step 14's kill-matrix.
- **Structural alternative:**
  1. **Do not set `--collect` on faro units** (explicitly `ResetFailedUnit` only after `stage_run.ended` commits), and have `worker exec` write per-invocation `inv-<n>.meta.json` (temp+rename+fsync) on invocation start and exit. Define **one deterministic `Collect` precedence function**: (a) valid `result.json` → `succeeded` (summing all `inv-*` usage even if `exit.json` is missing); (b) else last `inv-<n>.stdout` has a terminal event → run the same pure classifier as `worker exec`; (c) else `exec.json` absent **and** hostres lease view has `confirmed_at == null` → `hostres exec` exit table (77 → `lease_lost`, 69/2/other → `spawn_error`, `Result=timeout` → `budget_exhausted`); (d) else → `exit.json` watchdog cause if present, else `lost`.
  2. **Enforce `live_path` isolation via `InaccessiblePaths=` (or `ReadOnlyPaths=`) in the systemd unit**, and restrict the post-run `FR-58` diff check to faro-owned `ro-main` / `ro-main-set` worktrees (which no human edits). Only in `sandbox: degraded` mode snapshot `live_path` to `run_dir/ro-baseline.json` before unit start so restarts never lose it.

---

### 9. Mutable in-memory config & git `faro-contract.toml` vs. durable active tasks and pure core
- **Repo / Steps / Refs:** `faro`, steps 4, 5 (`0005-store-config-roles`), 6, 8, 11. `docs/db.md:9`; `contracts/job.v1.json:5,76-79`; `contracts/repo-contract.v1.json:5,24,32`; `core/task/apply.go:426`.
- **Hazard class:** 2, 3, 5.
- **Concrete failures:**
  1. **Config edit across restart strands pinned retries or crash-loops the engine:** Accounts, repos, and roles live only in memory (`config.toml`). If Dima disables/removes an account `A` that a waiting retry is route-pinned to (D-102), `core/task.Apply` rejects any other account (`apply.go:426`), `Schedule` never admits it, and no failure gate opens — the task sits in `waiting` silently forever. If a referenced `role` or `repo_id` is removed from `config.toml`, building `start_job` returns a Go error on every tick (crash-looping under D-107).
  2. **Contradictory `job.paths.temp_root` contract (`job.v1.json:78` vs. `ADR-0001 §1`):** `job.v1.json:78` states `paths.temp_root` is `"Config temp_root, or the repo contract's"` and `job.v1.json:5` states core resolves every job input without IO. Yet `faro-contract.toml` lives only on `origin/main` in git (never in `config.applied`), so pure `core` cannot read it!
  3. **Unmapped `faro-contract.toml` errors:** `repo-contract.v1.json:5` says unknown keys are an error, but no failure/rejection mapping exists for a malformed `faro-contract.toml` on `origin/main` during step 8 (`execute`) or step 11 (`deliver`).
- **Likelihood:** **Medium–High.** Step 4/5 immediately hits `temp_root` and role-loading design; step 6/8 hits restart-with-changed-config tests.
- **Structural alternative:**
  1. **Startup referential-integrity check (mirroring hostres D-085):** At startup, before serving or scheduling, verify every non-terminal task's `role`, `repos[]`, and pinned retry `account_id` exist in the loaded config (refuse startup naming the conflicting tasks if removed; if an account is merely `enabled: false`, expose `account_disabled` wait reason or open a failure gate rather than stranding silently).
  2. **Make the worker the sole reader of `origin/main:faro-contract.toml`:** `job.paths.temp_root` is always `config.server.temp_root` (the base root); the worker validates `faro-contract.toml` once after fetch using `contract/decode` and maps any invalid repo contract explicitly to `failed(protocol_error)` (execute) or `delivery.v1 rejected` (deliver). Build one immutable `RoleRegistry` at startup at `agent_skills_commit` shared by intake and worker.

---

### 10. Non-intake `EventByIdempotencyKey` replay ignores payload conflicts and `event.rejected` outcomes
- **Repo / Steps / Refs:** `faro`, step 6 (`0006-engine-intake`). `db/migrations/0001_init.sql:32`; `db/queries/queue.sql:119-121`; `contracts/api-write.v1.json:5,47-58`; `core/task/apply.go:575-582`; `docs/adr/0001-faro-architecture.md` §2.
- **Hazard class:** 2, 6.
- **Concrete failures:**
  1. **Silent wrong-payload replay:** `tasks` stores `submit_sha256` to detect `409 idempotency_conflict` on `POST /v1/tasks`. For the other three write endpoints (`cancel`, `gate answer`, `switch set`), `EventByIdempotencyKey` (`queue.sql:120`) selects only `id, seq, kind` (no hash, no `task_id`, no `payload_json`). Reusing an `idempotency_key` for a different task, gate option, or switch value silently returns `200 accepted {replayed: true}` instead of `409 idempotency_conflict`.
  2. **Rejected write replays as `200 accepted`:** Because `core/task.reject()` sets `event.rejected.causation_id = input.id`, the rejected input event is stored in `events` with the caller's `idempotency_key`. On retry, `EventByIdempotencyKey` finds that input row and returns `200 accepted {replayed: true}` even though the original call failed with `409 gate_closed` / `409 invalid_transition`!
- **Likelihood:** **Medium.** Very likely to be hit by step 6 acceptance tests (D-091 negative-input checklist).
- **Structural alternative:**
  - In `EventByIdempotencyKey`, return `(id, seq, kind, task_id, payload_json)` PLUS any derived `event.rejected` row (`causation_id = e.id AND kind = 'event.rejected'`) in one SQL query. Compare canonicalized `(kind, task_id, payload_json)` (returning `409 idempotency_conflict` on mismatch) and replay the recorded rejection HTTP error if an `event.rejected` derived row exists.

---

### 11. Vault delivery pushing > 471-char paths before validation, unspecified `slug(title)`, and `intent.json` overwrite on ambiguous push
- **Repo / Steps / Refs:** `faro`, steps 11 (`0011-vault`), 14 (`0014-killmatrix`). `docs/work-types.md` §1.5; `docs/acceptance-scenarios.md` G-1e, G-3a–g; `contracts/job.v1.json:424`; `contracts/delivery.v1.json`; `docs/decisions.md` D-110.
- **Hazard class:** 2, 3, 6.
- **Concrete failures:**
  1. **Committed remote push followed by `invalid_output`:** D-110 caps `delivery.v1` `ref` at 471 UTF-8 characters so `path@sha` fits `outcome.delivery_ref` (512 chars). If `notes_dir + date + slug(title) + task_seq` exceeds 471 characters (or contains disallowed control chars), the vault worker pushes the commit to `origin/main` first, and *then* `core/task` rejects `delivery.v1` as `invalid_output` — leaving the note live on `origin/main` while the task opens a `failure` gate!
  2. **Unspecified `slug(title)` with Russian/Cyrillic titles:** Dima reads Russian (`AGENTS.md`), so real research tasks will have Cyrillic titles. Neither `work-types.md` nor `job.v1.json` defines `slug(title)` (transliteration vs. ASCII strip vs. Unicode + length cap); an ASCII-only stripper produces an empty slug (`2026-11-28--42.md`), while an uncapped Unicode slug risks hitting the 471-char limit.
  3. **`intent.json` overwritten after an ambiguous push inside the 3-try `push_raced` loop:** If try 1's `git push` returns an ambiguous transport error rather than a clean `--porcelain` non-fast-forward rejection, overwriting `intent.json` with a new commit `C2` without first fetching and checking `merge-base --is-ancestor C1 origin/main` can fail `path_exists` against its own already-landed commit `C1`.
- **Likelihood:** **Medium.** Localized to step 11, but causes irreversible remote git side effects.
- **Structural alternative:**
  1. Validate the candidate `delivery.v1` payload (including `<= 471` UTF-8 chars and `contract.CheckAgentText`) **before** writing `intent.json` or running `git push`; fail locally with `delivery.v1 rejected(...)` before any remote mutation.
  2. Define `slug(title)` as one pure, bounded, zero-regex byte/rune function (e.g. max 64 chars, deterministic non-empty fallback `"note"`) in spec `0011-vault` before tests are written.
  3. Enforce **probe-before-every-push**: only a clean `--porcelain` `rejected (non-fast-forward)` may advance the retry loop, and every retry fetches and probes any existing `intent.json` commit/blob before committing anew.

---

### 12. Torn multi-query reads in faro `/v1` read API and `hostres run` CLI exit/signal/env state machine
- **Repo / Steps / Refs:** `faro` step 12 (`0012-read-api-cli`): `db/queries/read_api.sql:14-58`, `contracts/api-read.v1.json:346-549,790-800`. `hostres` step 5: `docs/PROJECT_SPEC.md` FR-19, FR-45–FR-47; `docs/client-integration.md` §0; `docs/open-questions.md` #10.
- **Hazard class:** 1, 2, 6.
- **Concrete failures:**
  1. **Torn `GET /v1/tasks/{id}` and `GET /v1/queue` snapshots (faro step 12):** `GET /v1/tasks/{id}` runs 6+ queries (`GetTask`, `TaskStageRuns`, `TaskInvocations`, `TaskGates`, `TaskTimelineEvents`, `TaskTotals` plus queue snapshot for `waits`). Running them directly against a `*sql.DB` pool without a single `BEGIN DEFERRED` read transaction lets a concurrent engine commit produce a torn response (`task.state = done` while `stage_runs[last].state = running`, or `totals != sum(invocations)`). Likewise, serving `hostres_queued` in `/v1/queue` from an in-memory map in `leases` instead of `stage_runs.lease_json` mixes two different points in time.
  2. **`hostres run` exit-code / signal / env edge cases (hostres step 5):** `systemd-run --wait` forwards exit codes `69`/`77`/`2` identically whether they came from `hostres exec` (cmd never ran) or from `cmd` itself; `hostres run` must consult the lease view's `confirmed_at` before mapping exit 69/77/2 or choosing release outcome `abandoned` vs. `failure`. On `SIGINT`/`SIGTERM`, failing to cancel-by-request while queued or racing `Session.Close` against `bind_peer` exit can misattribute end reasons; and lenient parsing of `HOSTRES_*` env vars can silently bypass FR-19's exit 65 check.
- **Likelihood:** **Medium.** Both are well-contained in their own steps (faro step 12, hostres step 5) and easy to prevent upfront.
- **Structural alternative:**
  1. Expose **only** `store.ReadTx(ctx, func(q *Queries) error)` on faro's `store` (matching hostres ADR-0004), so every multi-query read endpoint automatically executes against one WAL snapshot; read `hostres_wait` in `/v1/queue` exclusively from `stage_runs.lease_json`.
  2. Model `hostres run` as one explicit state machine (`init → acquiring → running → releasing`) sharing `cli.Exec`'s strict fail-closed `HOSTRES_*` env parser (exit 2 on malformed inherited env) and a single `confirmed_at`-gated exit-code classifier.

---

## The Three Changes to Make Before Those Steps Start

1. **One pre-step-4 contract, DDL, and `queue.sql` hardening commit in `faro` (closes Hazards #2, #4, #6, #7, #9):**
   Before step 4 (`0004-core-queue-ops`) and step 5 (`0005-store-config-roles`) write any new tests or code:
   - Canonicalize all SQLite timestamps to fixed 30-char UTC (`2006-01-02T15:04:05.000000000Z`) with DDL `CHECK`s so all 7 queries in `queue.sql` and `read_api.sql` compare chronologically.
   - Adopt startup `outbox` requeue (`dispatched → pending` on boot) so `DispatchableCommands` selects `state = 'pending'` only; allow `not_before` on `send_notification`; add a partial unique index for open scheduled `run_maintenance`.
   - Fix `queue.sql`'s hostres queries now: drop `'unknown'` from `OpenLeases`, fence `AdvanceHostresCursor` by `history_gen`, and remove `SettleLease`'s partial `WHERE hostres_lease_id = ?` in favor of aggregate-driven `UpdateStageRun`.
   - Change `invocations.cost_usd` from `REAL` to exact decimal `TEXT`; align `agent_slots` bounds (`0` vs `1`); add `agent`/`light` resource profile specs to `contracts/` (or `config.v1.json`) and remove the pure-core `repo-contract.toml` `temp_root` contradiction from `job.v1.json`; extend `internal/contractgen` to generate zero-stdlib primitive validators (`contract/check_gen.go`) and the `x-faro-http-status` table.

2. **Lock in three single-owner execution invariants in `faro` ADR-0001 / ADR-0004 (closes Hazards #1, #3, #8, #12):**
   Before step 4, 6, 7, and 8 acceptance briefs are authored:
   - **Engine/Queue:** One pure `core/queue.Evaluate(snap) → (nextDecision, waitsByEntity)` drives both the engine (executing **one decision inside the same `BEGIN IMMEDIATE` transaction that read `snap`**, looping until idle) and the read API (inside one `store.ReadTx`). Intake validation + `reject_if_paused` run inside that same write transaction.
   - **Worker/Leases:** `dispatch` cancels and awaits any local in-flight `start_job` goroutine before `stop_job` touches `lease.json`, hostres, or systemd; one serialized `leases` coordinator owns `sessions_file`, submit-intent refcounts, and per-generation `ResetHostresHistory`.
   - **Collect/Sandbox:** Drop `--collect` on faro units, write per-invocation `inv-<n>.meta.json`, pin one deterministic `Collect` precedence table (`result.json` → last stdout terminal event → `confirmed_at == null` exit table → `exit.json` / `lost`), and scope `FR-58` post-run diff checks to faro-owned worktrees (with kernel `ReadOnlyPaths=`/`InaccessiblePaths=` protecting `live_path`).

3. **Finish `hostres` writer-ownership and durable finality inside step 4j before step 5 begins (closes Hazard #5):**
   - Bring `/proc/meminfo` (for D-076) and `confirm`'s pinned `peerPin.readCgroup` under D-097's writer-owned cheap local reads.
   - Persist `sessions.pending_end_reason` in `0001_init.sql` so elapsed-deadline `410` survives a second restart and Phase A dead-peer expiry defers cgroup lease termination until Phase B commits (D-095).
   - For step 5, `dup()` `SO_PEERPIDFD` directly into `PidWatcher` for `bind_peer=true` (eliminating `PidfdOpen(pid)` reuse races) and define `writer_stall` (FR-8) strictly around active writer-turn / write-lock time, applied *before* `evaluateElapsedSessionDeadlines`.
