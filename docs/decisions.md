# Decision log

Active decisions in Faro (**what, when, by whom, why**), newest first, 2–3 lines each. Chronological IDs (`D-001` oldest); wholly superseded entries (`D-002`, `D-041`, `D-051`, `D-064`, `D-076`) live in archived history. Every new decision gets a `D-NNN` entry here in the same commit (`AGENTS.md`). Plan of record: `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md` ("Журнал решений").

## Ф3 implementation (2026-11-27–29)

### D-134 A reset cancels admitted requests; each lease view names its broker instance
- **2026-11-29 · claude-sonnet-5-5 (step 7f, review 0032 findings 2–3):** Every submit, lookup, release and lease read carrying a session secret is sent under a context the history reset cancels before its transaction commits, so one paused after taking the secret cannot send it (the keeper's heartbeat cannot overlap the reset the keeper itself performs). Each stored lease view names the `instance_id` faro asked `/v1/health` for just before reading it (optional `hostres_lease.instance_id`); a lower `rev` is a rollback when the answering broker's instance differs from that one.
- **Applied:** the instance is asked first so it is never later than the answering broker (one extra local call per lease read); a view naming none falls back to the cursor's instance at start-up. Closes X-24. **Amends D-132** ("Restarted" no longer compares with the cursor's instance).
- **Status:** active (step 7, branch `f3-step7`).

### D-133 Migrations freeze at the first real deployment
- **2026-11-29 · Dima + orchestrator (step 7f, review 0032 finding 1):** Migrations freeze at the first real deployment (Ф5): until then only fresh databases are supported, `0001_init.sql` may be edited and startup refuses a database whose schema fingerprint (SQLite `user_version`, stamped at creation) differs or is missing; after it every schema change is a new numbered migration.
- **Status:** active.

### D-132 A hostres history rollback means every lease is lost (D-113 design change)
- **2026-11-29 · Dima (step 7e, reviews 0030–0031):** Reconciling across a restored hostres DB is removed. On `410 cursor_unknown`, a restarted broker answering a lower `rev`, or a lease or session reply contradicting the record, one transaction raises `history_gen`, makes every run holding or awaiting a lease or carrying an intent `lease_lost` (normal retry ladder), and raises one `hostres_history_reset` alert. All sessions are abandoned; old session, lease and request IDs are never used again.
- **Applied:** open leases are observed `unknown`; a `starting` run with only an intent ends `failed(lease_lost)` in that transaction (no grant, so no unit); a recorded cancel still wins. The alert's subject is `<host_id>:<history_gen>`, so each reset notifies. "Restarted" compares `/v1/health` with the cursor's instance at start-up (amended by D-134). The sessions file carries `history_gen`. One in-process owner serializes manifest writes, hostres alerts and the reset; the grant handoff checks and writes `lease.json` inside an engine writer transaction. `rescan_needed` and its two queries remain only because `acceptance/h2` pins them; the reset sets and clears it in one transaction.
- **Supersedes:** the rescan, cross-history reconciliation and history-only release rules of D-115, D-120, D-123 and D-131 (D-131's confirmed-current-answer rule stands).
- **Status:** active (step 7, branch `f3-step7`); step 13 owns clearing `hostres_history_reset`.

### D-131 `leases` decides only from confirmed, current answers (review 0030)
- **2026-11-29 · step 7d:** A reply is confirmed when it has the status the contract gives it and a decoded body, and it counts only in the history generation it was asked in. A decision is taken from such an answer and applied only if it still holds. An unreadable reply, a missing secret, a recorded alert or a view only stored decides nothing. A refusal can end a command as `rejected`, but proves neither absence nor an ending: it completes no rescan and clears no intent.
- **Applied:** a grant is handed off only after this process read it in the current history with no rescan due, from the current session, with the run re-checked after the alert is cleared; `lease.json` is written from that view, and no other view replaces a reference to the same lease (after a restart the handoff can take one 30 s long poll). A stop releases only a lease read in the current history; a release `404` resets the history. A rescan completes only after a pass in which every read, intent and release got a view, a confirmed `404` or a confirmed ending. A rejected intent stays until its run has ended and a rescan hears from hostres that nothing is held.
- **Amends D-129 and D-128:** failed reads of a recorded lease (watcher or rescan) also count toward the run's `hostres_unreachable` and show `hostres_unavailable`, and an answered read clears it. A rescan raises `hostres_contract` for a refusal or a missing secret and stays due. The cursor's fenced rebind now runs on every advance and compares the observed `(instance_id, seq)`.
- **Status:** amended by D-132 (step 7, branch `f3-step7`): rescan rules removed.

### D-130 Pin `hostres` `v0.6.0` (`397845d`) by tag
- **2026-11-29 · Dima:** Re-vendor `hostres.v1` at tag `v0.6.0` = `397845db22b7d20b1702f0225838380ba3aa39a5` (after hostres D-109: free tenant names, `clock_rebased` and `clock_monotonic` removed; no Faro code depended on them). `go.mod` requires the tag, and `PIN.json` keeps the commit next to the `tag` so drift and cache checks stay hash-based. Pin without waiting for hostres cross-family review (Dima expects no contract change). Supersedes D-081's commit; its explicit `wait_timeout_s: null` rule stands.
- **Status:** active (branch `f3-repin`).

### D-129 `leases` raises the two hostres alerts; a stop may end `terminal`
- **2026-11-29 · step 7c (amended by D-131):** `leases` raises `hostres_unreachable` (a command without a definitive answer for `alert_after_s`; cleared by its next definitive answer) and `hostres_contract` (a definitive refusal), both with the stage-run id as subject, through the engine and `core/ops`. A `stop_job` that finds its lease already ending or ended, or its session no longer current, returns `terminal` without a release.
- **Status:** active (step 7, branch `f3-step7`); step 13 owns clearing `hostres_contract`.

### D-128 The `leases` state port and its row types
- **2026-11-29 · step 7c:** `leases.State` is satisfied by `*engine.Engine`. The port's own rows (`HostresCursor`, `HostresRun`, `HostresIntentChange`) are hand-written in `contract`, since neither package may import the other. `leases` also imports the hostres `contractv1` decoder. The cursor's instance moves by a second fenced query in the advance transaction, so the step-1 DDL and the H2 queries stay unchanged.
- **Status:** active (step 7, branch `f3-step7`).

### D-127 Writer clock, writer turn, and what a report may change (review 0027)
- **2026-11-29 · step 6d:** Each scheduling decision, dispatch claim and unreadable-input rejection samples `now` inside its own write transaction (replaces FR-105's one `now` per drain). The engine runs its write transactions one at a time, so its own writers never meet `SQLITE_BUSY`. A successful maintenance result of another kind is refused like any mismatched report (D-126). Rejected inputs count in neither `LastMaintenance` nor `TaskTimelineEvents`.
- **Typed text:** `Submit` checks UTF-8 before the first marshal. A bad result body is emptied, so the run ends `invalid_output` and the text is never stored; bad text elsewhere is `schema_invalid`. Serialized size over 1 MiB is registered, not fixed (X-20).
- **Status:** active (step 6, branch `f3-step6`).

### D-126 Step-6 writer boundaries: accepted internal inputs, fenced command reports, loud scheduler rejects
- **2026-11-29 · step 6c:** `Submit` takes `stage_run.started`, `stage_run.ended` and `command.finished`; other kinds arrive with their owning steps. A report that does not match its command, or names an unclaimed attempt, is an error and writes nothing (a recorded one would mark that attempt seen); a superseded attempt records `event.rejected(stale_attempt)`. A rejected scheduler decision rolls back and stops `Run`. Startup resolves every execute stage of a queued task's pinned declaration. `write.sql` holds the writer queries; cores take the writer's `*DerivedIDs` cursor as their `task.IDSource`.
- **Status:** active (step 6, branch `f3-step6`).

### D-125 Store boundary and fail-closed gaps closed after review 0024; sqlc gets its own lint config
- **2026-11-28 · step 5d (origin: review 0024):** `store.Queries` keeps the sqlc handle private; every stage-declared role needs a bridge listing that work type; client token digests are unique; startup checks active execute runs' persisted role and applies account rules to them only; stored specs need a `repos` array; claims re-check `not_before`; instruction entries must be regular files. The `(*sql.Rows).Close` errcheck exemption lives in `.golangci.sqlcgen.yml`, run on `store/internal/sqlcgen` only, because golangci-lint path exclusions are regexes (NFR-19).
- **Status:** active (step 5, branch `f3-step5`).

### D-124 Documentation consolidation, archive gates, and worktree-safe codegen check
- **2026-11-28 · Dima:** Consolidate current docs into `docs/SPEC.md`, `docs/ARCHITECTURE.md`, `docs/INVARIANTS.md` (≤ 4 KB), compact `docs/decisions.md`, `AGENTS.md` (≤ 4 KB), `docs/exotic-failures.md`, and `docs/status.md`; move historical ADRs, reviews, plans, and superseded decisions to archived history with a mechanical header line. `make check` fails if SPEC/ARCHITECTURE/INVARIANTS/AGENTS reference the archive or if INVARIANTS/AGENTS exceeds 4 KB; `scripts/check.sh` also compares tracked generated diffs before vs. after `make contracts` (from H2c/H2e).
- **Status:** active (landed on `f3-docs`).

### D-123 H1c simplification: SQLite submit intent, unbounded `reconcileIntent`, and D-122(1) removals
- **2026-11-28 · H1c (origin: ADR-0006 §1.1–§1.3, D-122):** Persist `(hostres_session_id, hostres_request_id)` in SQLite `stage_runs` before first send; one unbounded `reconcileIntent` resolves lost/ambiguous replies via hostres FR-10/FR-27 (keeping run in `starting`/`stopping` with `hostres_unavailable` wait + alert, no `failed(unreconciled)` bound). Session refs hold until terminal or confirmed `404` in current `history_gen` and while open in `OpenLeases`.
- **Removed:** leases-coordinator transfer, `unresolved_intents[]`, terminal-run `lease.json` scans, `observation_kind`/`lease_terminal` (replaced by excluding `'unknown'` from `OpenLeases`), and `api-read.v1` `account_disabled` (replaced by fail-closed startup config check).
- **Status:** H2 DDL/SQL/core landed (`e22642b`); runtime wiring pending steps 4–8, 12–14.

### D-122 Simplest fix first; two-round review cap per step
- **2026-11-28 · Dima:** Before adding machinery, verify whether an existing primitive (idempotent retry, crash-only restart, fail-closed boundary, existing lookup) closes the finding; a new mechanism is allowed only when none does, with the reason written down; reviewers propose the simplest fix and remove redundant machinery. Every step gets at most two review rounds (one review + one verification; design-only rounds count toward the cap); remaining material risk goes to the exotic register, `status.md` Next, or Dima. Reviewers rank their findings.
- **Status:** active (Faro paper hardening ended at H1c).

### D-121 Unified write-API request identity, matched live `hostres_wait`, startup integrity, and scenario dispositions
- **2026-11-28 · H1b (amended by D-123; origin: ADR-0006, review 0016):** All 4 write endpoints run the same `EventByIdempotencyKey` lookup inside `BEGIN IMMEDIATE` before admission rules (`reject_if_paused`) or replay selection (cross-endpoint reuse → `409`; `unknown_entity` → `404`). Read endpoints attach live `hostres_wait` only when queued and matching `(lease_id, history_gen)` (and `lease_gen` when set), else `null`. Aligns `command.v1` `not_before`, 30-char UTC in `core/task`, G-2b in step 8 (late external job), and R-11 at step-4 `core/ops` boundary.
- **Status:** H2 contract/SQL/core landed (`e22642b`); runtime wiring pending steps 4–6, 8, 12.

### D-120 Unbounded submit reconciliation, systemd job reconciliation, and session/OpenLeases lifetime
- **2026-11-28 · H1b (simplified by D-123; origin: ADR-0006 §1.2–§1.3):** Reconcile lost hostres submit replies (`G-1i`) via unbounded `reconcileIntent` and reconcile timed-out `StartTransientUnit` D-Bus replies (`G-2g`, `ListJobs`/`CancelJob`/`StopUnit`/`GetUnit`) until no job is in flight and unit is inactive before `stage_run.ended` (exit 77 alone does not prove inactivity). Retain session refs across restarts until terminal or confirmed `404`; exclude `'unknown'` from `OpenLeases`.
- **Status:** H2 SQL/DDL landed (`e22642b`); runtime wiring pending steps 5–8, 12–14.

### D-119 Durable write replay and bounded Cyrillic delivery slug with pre-push ref validation
- **2026-11-28 · H1 (amended by D-121; origin: ADR-0006 H-7/H-8):** Non-intake domain rejections commit input + derived `event.rejected` atomically so matched replays reproduce mapped HTTP errors (ignoring server-generated fields like `switch_id`); pre-persist intake rejections consume no key. Vault `slug(title)` is zero-regex Cyrillic-aware (≤ 64 ASCII chars, fallback `"note"`); worker validates candidate `ref` (≤ 471 UTF-8 chars) and front-matter before writing `intent.json` or pushing.
- **Status:** H2 query/contract landed (`e22642b`); runtime wiring pending steps 5, 6, 11.

### D-118 Startup outbox requeue, pending-only dispatch/claim, and finish-anchored maintenance cadence
- **2026-11-28 · H1 (amended by D-121; origin: ADR-0006 H-5/H-6):** Startup runs `RequeueDispatchedCommands` (`dispatched → pending`, keeping `attempts >= 1`); `DispatchableCommands`, `ClaimCommandAttempt`, and `HealthCounts` select `pending` only (per-run serialization still checks `pending`/`dispatched`, `stop_job` exempt). Scheduled `run_maintenance` anchors `not_before` on `command.finished.ts` unconditionally on both `ok: true` and `ok: false`, guarded by unique index `outbox_open_scheduled_maint`; `not_before` also permitted on `send_notification`.
- **Status:** H2 DDL/SQL/contract landed (`e22642b`); runtime wiring pending steps 4–6, 13.

### D-117 `agent_slots` drain-down override, schema-generated resource profiles, and worker-owned `temp_root`
- **2026-11-28 · H1 (origin: ADR-0006 H-3/H-4, FR-23):** Runtime `agent_slots` switch allows `0..64` (`null` = config `1..64`); lowering below active usage drains naturally (blocks claims/admissions, no preempt; non-agent `deliver` continues at `0`). Resource profiles (`agent`: `work`/1 CPU/3,072 MiB; `light`: `work`/1 CPU/512 MiB; both GPU `none`) live in `work-type.v1` `x-faro-resource-profiles` → zero-stdlib `contract/resource_profiles_gen.go` so `core/task` builds complete `job.v1`. Worker alone reads/validates `origin/main:faro-contract.toml` for repo `temp_root` overrides.
- **Status:** H2 contract/codegen/`core/task` landed (`e22642b`); runtime enforcement pending steps 4–6, 8, 11–12.

### D-116 Canonical 30-char UTC SQLite timestamps and exact `TEXT` decimal `cost_usd`
- **2026-11-28 · H1 (amended by D-121; origin: ADR-0006 H-1/H-2):** All 22 SQLite timestamp columns and all 9 timestamp-comparing queries use fixed-width 30-char UTC (`2006-01-02T15:04:05.000000000Z`) so lexical ordering is exact at 1 ns; wire inputs accept 0..9 fractional digits and canonicalise. `invocations.cost_usd` is nullable `TEXT` decimal (no SQLite `SUM`), summed in Go with exact decimal arithmetic (`all NULL → null`).
- **Status:** H2 DDL/SQL/`core/task` landed (`e22642b`); `store.CanonicalTS` & Go exact adder pending steps 5, 12.

### D-115 X-2 worker stop interruption, aggregate lease persistence, and crash-final history reset
- **2026-11-28 · H1 (partly superseded by D-120/D-123; origin: ADR-0006 §1.2–§1.4):** `stop_job` cancels local `start_job` context immediately and fences only the bounded local spawn section; engine fences `lease_observed` by `history_gen` and persists `core/task`'s aggregate via `UpdateStageRunLease`; `hostres_cursor.rescan_needed` persists unfinished resets across crashes; collector precedence and FR-58 attribution stay deferred to steps 8–10. (Coordinator ownership transfer, `lease_terminal`, and filesystem scans retired by D-123.)
- **Status:** H2 DDL/SQL landed (`e22642b`); runtime wiring pending steps 5–10, 12–14.

### D-114 Single-owner scheduling, transactional intake, and unified wait evaluation
- **2026-11-28 · H1 (amended by D-121/D-123; origin: ADR-0006 §1.1):** Each scheduling iteration runs `readSnapshot(now) → core/queue.Evaluate(snap) → apply decision` in one `BEGIN IMMEDIATE` tx until idle before `NextDeadline(now)`. Fresh intake checks run atomically inside `task.submitted`'s tx after replay lookup. `/v1` reads call the same `Evaluate` over one `store.ReadTx` snapshot. Startup fails closed on missing/disabled active config references.
- **Status:** pending implementation (steps 4–6, 12).

### D-113 Audit every read/apply boundary in design and reviews
- **2026-11-28 · Dima:** Every design, spec, and test-gate review audits every boundary where state is read in one place and applied in another, preferring designs where nothing can change between read and apply by construction. Repeated findings of one class trigger design escalation (subject to D-122's two-round cap). Concretely: the same class of finding in two consecutive review rounds stops fix rounds; the step gets a design review before any further patch.
- **Status:** active.

### D-112 Stopping rule for review rounds; critical merges and cross-family roles
- **2026-11-28 · Dima:** Verification finding only `exotic` defects (no silent corruption) records them in `docs/exotic-failures.md` and merges. Critical steps merge only after Codex `accept` or Dima's explicit acceptance; roles: Codex writes tests and reviews, Gemini writes code (or Codex when Gemini is unavailable), and Codex never reviews code Codex wrote (subject to D-122's two-round cap).
- **Status:** active.

### D-111 Single-table agent constraint parity (core validators and wire descriptions)
- **2026-11-27 · orchestrator (extended in H2c/H2e; origin: review 0014):** `internal/contractgen/agent_constraints.go` is the sole table for non-enum agent-supplied fields of `result.research.v1`, generating both `core/task/research_constraints_gen.go` (incl. option-ID uniqueness and default membership) and wire descriptions in `contracts/wire/result.research.v1.json`, cross-checked against full-schema length keywords (`1..4000`, `1..64`, `1..200`) and rejecting unbacked length keywords.
- **Status:** active (landed on `main` in step 3l and H2e).

### D-110 Schema-exact validators, signed-zero canonicalisation, 471-char delivery ref, contiguous attempts
- **2026-11-27 · verification 0013 (origin: step 3k):** Hand-written validators match schema exactly; signed zero (`-0`, `-0.000e+2`) canonicalises to `0`. `delivery.v1` bounds `ref` to 471 UTF-8 chars so `path@sha` always fits 512-char `outcome.delivery_ref` (oversized fails `invalid_output`; supersedes D-108 null-ref fallback). Corrupt non-contiguous attempt sequences (`1..N`) fail closed in `validateState`; `requiredRetryRoute` inspects `attempt - 1` only for `limit`/`transient` backoff retries, while session resumes follow `resumed_from` (intended predecessor is `attempt - 1`, with corrupt-pointer risk accepted as `X-12`); `contractgen` derives `decision_auto_default` fixed-`cancel` rules from `gate.v1` + `common.v1`.
- **Status:** active (landed on `main` in step 3k).

### D-109 Per-component metadata preservation, unified `validAgentText`, stopping-only timed defaults
- **2026-11-27 · review 0012 (origin: step 3j):** `sanitizeTerminalMetadata` preserves independently valid unambiguous invocations and transcript while dropping every invocation for a duplicated `n` and settling malformed metadata as `failed(protocol_error)`. `validAgentText` rejects invalid UTF-8, NUL, disallowed C0, DEL, and C1 controls across results, stored records, and intake. `contractgen` and `core/task` allow only stopping (`cancel`) `auto_default_option` values requiring no human-supplied fields; under `agent_default: true`, setting `default_option = "cancel"` outside agent options requires `decision_auto_default: true` (shipped `research` sets it `false`).
- **Status:** active (landed on `main` in step 3j).

### D-108 Step 3i boundary validation, identity guards, nanosecond UTC cap, and deep copies
- **2026-11-27 · acceptance 3i (partly superseded by D-109/D-110; origin: reviews 0010–0011):** `core/task` validates incoming results (`invalid_output`) and stored aggregates (fail-closed error); pins deliver repo lease `second-brain` + null route, execute route, and hostres `(lease_id, session_id)` identity; enforces 0..9 fractional UTC digits, duplicate JSON key rejection during schema load, deep-copied typed slices, and `common.v1` keys in `core/graph`; under non-shipped `agent_default: false`, core still substitutes the fixed table's options and default (`X-13`). (Blanket metadata stripping, null-ref fallback, and requiring `agent_default: true` defaults inside agent options when `decision_auto_default` is enabled are superseded by D-109/D-110.)
- **Status:** active (landed on `main` in step 3i).

### D-107 Fix by consequence, not rarity; exotic failures register (`X-1`–`X-18`)
- **2026-11-27 · Dima + orchestrator:** Silent corruption is always fixed; exotic environment failures use generic crash-only restart; odd boundary inputs use one general fail-closed check. Known exotics live in `docs/exotic-failures.md` (`X-1`–`X-18`), preserving dispositions: bespoke fixes deferred (`not fixed now`) for `X-12` (corrupted `resumed_from` route), `X-13` (non-shipped `agent_default: false` wire gap), and `X-14` (duplicate-invocation acceptance oracle gap); loud rejection on reload for `X-15` (legacy whitespace option IDs on non-shipped graphs); plus `X-16` (step-3 fixture unknown `account_id`), `X-17` (non-regex DDL CHECK blind spots closed by Go codecs), and `X-18` (step-12 huge exponent guard). Reviewers tag every finding `realistic` or `exotic`.
- **Status:** active.

### D-106 Temporary model roles until 2026-12-03 Claude reset
- **2026-11-27 · Dima + orchestrator:** Through 2026-12-03 (to spare Claude quota), Codex (`sasha`) authors acceptance tests and reviews/verifies, while Gemini 4 Neon runs spec-and-tests gate and implementation, keeping every pair cross-family (governed alongside D-112/D-122).
- **Status:** active until 2026-12-03, then revert to D-055 unless ledger shows otherwise.

### D-105 Deterministic smallest `(instance path, keyword)` loader diagnostics
- **2026-11-27 · claude-opus-5-5 (origin: review 0007 R3-16):** `contract/decode` and `worktype.Load` report the lexicographically smallest `(instance path, keyword)` error, independent of Go map iteration order.
- **Status:** active (landed in step 3).

### D-104 Generated gate-kind table from `x-faro-gate-kinds`
- **2026-11-27 · claude-opus-5-5 (origin: review 0007 R3-11):** `internal/contractgen` generates `contract/gate_kinds_gen.go` directly from `gate.v1` `x-faro-gate-kinds`; no hand-written file in `core/` may hold a gate option ID or effect string literal.
- **Status:** active (landed in step 3).

### D-103 Only `end_reason = client_release` is Faro's own lease release
- **2026-11-27 · claude-opus-5-5 (origin: review 0007 R3-3):** In `starting` or `running`, a lease view stops the run (`stopping(lease_lost)` + `stop_job`) iff state is `unknown` or outside `{queued, granted}` with `end_reason != client_release` (`client_cancel` is not exempt).
- **Status:** active (landed in step 3).

### D-102 Route identity pinned on `limit`/`transient` retries and `resumed_from` runs
- **2026-11-27 · claude-opus-5-5 (origin: review 0007 R3-6):** `limit`/`transient` ladder retries and any `resumed_from` run must admit with predecessor `(cli, model, effort, account_id)` (`route.source` may differ); fresh session-loss retries and post-gate resumes are not pinned.
- **Status:** active (landed in step 3).

### D-101 Reject reasons: `schema_invalid` for mispaired gate answers, `invalid_transition` for ref/route mismatches
- **2026-11-27 · claude-opus-5-5 (origin: review 0007):** Mispaired `extend_budget_s` on `gate.answered` rejects with `schema_invalid` (gate stays open); foreign or `null` `hostres_lease` on `stage_run.started` once a lease identity is known (from an observed view or recorded ref), an unfenced deliver admit, or a wrong retry route rejects with `invalid_transition`.
- **Status:** active (landed in step 3).

### D-100 Checked timestamp arithmetic returns empty output and error on overflow
- **2026-11-27 · claude-opus-5-5 (origin: review 0007 R3-14):** Computed timestamps in `core/task` (deadlines, `retry_after`) outside `0001-01-01T00:00:00Z`..`9999-12-31T23:59:59Z` or overflowing return `(task.Output{}, err)` without wrapping or clamping.
- **Status:** active (landed in step 3).

### D-099 `limit` failure without `resets_at` settles as `protocol_error`
- **2026-11-27 · claude-opus-5-5 (origin: review 0007 R3-5):** `stage_run.ended(failed, limit)` with `resets_at = null` stores `protocol_error` and opens a `failure` gate immediately with no retry, preventing spin on an exhausted account.
- **Status:** active (landed in step 3).

### D-098 Invalid typed `succeeded` reports take `invalid_output` failure path
- **2026-11-27 · claude-opus-5-5 (origin: review 0007 R3-4/R3-10):** A `succeeded` report with wrong `result.schema`, illegal `routing_key`, body/routing mismatch, or invalid decision question settles as `failed(invalid_output)` with `CloseRun` and opens a `failure` gate (unless recorded cancel wins).
- **Status:** active (landed in step 3).

### D-097 `dev.repo` pipeline: hard role invariants plus tier presets
- **2026-11-27 · Dima + orchestrator:** Enforce cross-family test-author/implementer/reviewer separation, untouched `acceptance/`, and the pre-implementation spec-and-tests gate (for `standard` and `critical`) in code; select models via config tier presets (`mechanical` with no cross-family review, `standard`, `critical`) tuned from recorded review rounds/findings.
- **Status:** active direction for Ф4 (needs Ф4 design step for `result.review.v1` and preset config).

### D-096 Spec-and-tests review gate and negative-input checklist
- **2026-11-27 · Dima + orchestrator:** Before implementation, a cross-family reviewer audits spec + acceptance tests for unpinned/wrong behavior; every acceptance brief includes inconsistent variants, null cases, schema boundaries, before-state oracles, and no-aliasing checks.
- **Status:** active from step 4.

### D-095 Nightly native Go fuzzing (deferred)
- **2026-11-27 · Dima:** Run `go test -fuzz` for decoders, config, and pure-core transitions in a separate nightly idle-weight job, committing discovered inputs to `testdata/fuzz/` for `make check`.
- **Status:** deferred until scheduled by Dima.

### D-094 One `make check` level; warning-only time budget until 3 minutes
- **2026-11-27 · Dima:** Run the full suite in `make check` with a WARNING (never fail) above 60 s/package or 3 min total; record wall time in `docs/status.md` at merge and reconsider a pre-merge split only past 3 min.
- **Status:** active (warning script pending next step; split is a trigger).

### D-093 Isolate test git repos from host global config and hooks
- **2026-11-27 · Dima:** Every git-creating test runs with `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, and an empty `core.hooksPath` via one shared helper, pinned by an acceptance test.
- **Status:** active, pending first git-committing test step (step 11).

### D-092 Decision log and status update workflow
- **2026-11-27 · orchestrator:** Record every new decision (`D-NNN`) in `docs/decisions.md` in the same commit; update `docs/status.md` on every merge to `main`.
- **Status:** active.

### D-091 `worktype` loader outside core; step-3 settle and gate-answer rules
- **2026-11-27 · claude-opus-5-5:** `worktype` performs strict byte decoding outside `core/` and passes `contract.WorkType` to `core/graph.New`; terminal lease views are preserved on settle; unknown inputs return Go errors; `gate.v1` carries `answer.extend_budget_s`.
- **Status:** active (landed in step 3).

### D-090 Keep `staticcheck` QF1001 enabled
- **2026-11-27 · orchestrator:** Removed the temporary `-QF1001` lint exclusion and fixed hits in code and step-3 tests.
- **Status:** active (landed in step 3).

### D-089 `hostres` is Linux-only; future macOS Faro workers use Faro slots
- **2026-11-27 · Dima:** `hostres` Ф2 supports Linux only; a future macOS Faro worker uses Faro's own slots without `hostres` (overrides FR-88's broker assumption for macOS).
- **Status:** active (Ф6 remote workers).

### D-088 No regex-valued lint exclusions
- **2026-11-27 · claude-opus-5-5 (origin: review 0006 R2-2):** `.golangci.yml` forbids `exclusions.rules` with `path`/`text` regexes (NFR-19); switches stay exhaustive instead.
- **Status:** active (landed in step 1).

### D-087 On-disk `faro-endpoint` format without in-memory schema rewrite
- **2026-11-27 · claude-opus-5-5 (origin: reviews 0005–0006):** `common.v1#/$defs/endpoint` declares `"format": "faro-endpoint"` on disk (`unix:///abs/path` or `http://host:port`); `contract/decode` compiles on-disk schemas verbatim and exposes `decode.SchemaDocuments()`.
- **Status:** active (landed in step 1).

### D-086 Core `time` allowlist excludes `Local` timezone
- **2026-11-27 · gpt-6.2-astra + claude-opus-5-5 (origin: reviews 0005–0006):** `core/` forbids `LoadLocation`, `Unix*`, `Parse`, and `.Local`, allowing `Date`/`ParseInLocation` with `time.UTC` only (checked symbol by symbol).
- **Status:** active (landed in step 1).

### D-085 Exact `contract.Decimal` for every schema `number`
- **2026-11-27 · gpt-6.2-astra (origin: review 0005 R1-1):** Every `"type": "number"` maps by schema type to named string `contract.Decimal`, preserving validated literals (`2^53+1`, `1e400`) verbatim without `float64` rounding.
- **Status:** active (landed in step 1).

### D-084 Strict lint, generated payload registry, YAML OpenAPI check, and codegen diff gate
- **2026-11-27 · gpt-6.2-astra (refined H2c; origin: review 0005):** `exhaustive` sets `default-signifies-exhaustive: false`; kind→payload registry is generated and fails on mismatch; `api.v1.yaml` parses with `yaml.v3`; `exit_code` uses one signed `int64` def; `scripts/check.sh` compares before/after tracked diffs and rejects untracked generated files (`*_test.go` exempt).
- **Status:** active (landed in step 1 and H2c).

### D-083 UTC wire `date-time` rules and config defaults
- **2026-11-27 · claude-opus-5-5 (origin: review 0005 R1-14):** `date-time` requires uppercase `T`/`Z` and years `0001..9999`; `hostres.session_ttl_s` is optional defaulting to `300`; no required property carries a `default`.
- **Status:** active (landed in step 1).

### D-082 Offline pin verification plus skip-on-HEAD checkout drift
- **2026-11-27 · orchestrator (origin: review 0005 R1-12):** Offline pin tests fail on any mismatch against pinned `hostres` module; `TestHostresCheckoutDrift` fails if pinned commit differs and skips with a message on unrelated local `~/dev/hostres` HEAD drift.
- **Status:** active (landed in step 1).

### D-081 Pin `hostres` `9b0b43d` with explicit `wait_timeout_s: null`
- **2026-11-27 · gpt-6.2-astra (origin: review 0005 R1-3):** `hostres_lease_request` retains `required: ["wait_timeout_s"]` (`type: "null"`); Faro pins `hostres` `9b0b43db72c2b6e896b37ca4d0a9b3bd39f87d40` where `LeaseRequest` marshals explicit `null` (supersedes D-076 and D-078 pins).
- **Status:** commit superseded by D-130 (`v0.6.0`); the explicit `wait_timeout_s: null` rule stays active.

### D-080 Reuse `hostres` codegen and strict decoding architecture
- **2026-11-27 · gemini-4-neon (origin: ADR-0005):** Use `go-jsonschema --only-models` via Go `tool` directive and `jsonschema/v6` compiled at `init()` with strict single-pass decoding, splitting validator-free `contract` models from `contract/decode`.
- **Status:** active (landed in step 1).

### D-079 Exclude `fmt` and `encoding/json` from `contract` and `core/`
- **2026-11-27 · claude-opus-5-5:** Transitive dependency closures of `contract` and `core/...` exclude `fmt`, `encoding/json`, `reflect`, `os`, `io/fs`, `net`, `regexp`, and `rand` (NFR-6).
- **Status:** active (landed in step 1).

### D-078 Map hostres `$id`s to validator-free `contractv1/types` leaf
- **2026-11-27 · orchestrator:** Generated Faro models reference `github.com/Shiftuia/hostres/contractv1/types` (closure `{enum, types}`, zero stdlib); only `contract/decode` may import `contractv1`. (Pin superseded by D-081.)
- **Status:** active (landed in step 1).

### D-077 Step-local acceptance branches and isolated git worktrees
- **2026-11-27 · orchestrator:** Acceptance tests commit on the step branch and merge to `main` only with the implementation; parallel runs use separate git worktrees.
- **Status:** active.

### D-075 Schema-driven strict decoding, never hand-written rules
- **2026-11-27 · orchestrator (origin: ADR-0005):** Validate inputs via `jsonschema/v6` (refusing regexp engine), one `UseNumber` token tree, duplicate-key/UTF-8 checks, lowerable 1 MiB cap, 32-byte number literals, 256-byte errors, integer `maximum`s, and `format: uuidv7`.
- **Status:** active (landed in step 1).

## Ф1 design, steps 01–07 (2026-11-26)

### D-074 Ф3 is 14 one-run steps gated per `hostres` capability
- **2026-11-26 · orchestrator (supersedes D-051, D-064):** 14 implementation runs + 14 acceptance runs + HQ read-only panel + 10 real research tasks; gated per hostres step (H1, H3, H4, H5); one owner per scenario; step 14 reruns all integrated.
- **Status:** active.

### D-073 Recorded cancel wins at the task boundary
- **2026-11-26 · orchestrator (origin: V-11):** On `stage_run.ended`, a run with `stop_cause = cancel` or `pending_intent = cancel` stores its valid late result for inspection, then transitions the task to `cancelled` with no successor, retry, or gate.
- **Status:** active (core landed in step 3; worker/engine wiring pending steps 6, 8).

### D-072 Atomic `start_job` claim re-checks run state and stop absence
- **2026-11-26 · claude-opus-5-5 (amended by D-118; origin: V-10):** `ClaimCommandAttempt` on `start_job` atomically requires `state = 'pending'`, run in `starting`/`running`, and no `stop_job` for the run.
- **Status:** SQL landed (H2); engine wiring pending step 6.

### D-071 Deliver job carries validated research result directly
- **2026-11-26 · claude-opus-5-5 (origin: V-9):** `job.v1` deliver embeds `source_stage_run_id` and `research` from `stage_runs.result_json` so GC of the execute run dir never breaks pending delivery.
- **Status:** contract/core landed; vault worker pending step 11.

### D-070 One durable push intent per logical delivery
- **2026-11-26 · orchestrator (origin: V-14):** `intent.json` lives in a per-task `delivery_dir` shared across all deliver attempts and retries; the first resolved note path is never re-derived.
- **Status:** pending implementation (step 11).

### D-069 Resolve lease before reporting `stage_run.started`
- **2026-11-26 · claude-opus-5-5 (partly superseded by D-123; origin: V-3/V-4):** Recover and stop resolve any pending submit intent (replaying in current `S` or looking up by `(S, request_id)` in ended `S`, never replaying in a newer session without confirmed `404`) before emitting `stage_run.started`. (SQLite replaces unresolved `lease.json` per D-123.)
- **Status:** pending implementation (steps 7–8).

### D-068 Hostres history loss increments `history_gen` and forces rescan
- **2026-11-26 · orchestrator (amended by D-115/D-123; origin: V-5):** `410 cursor_unknown`, lower `rev`, or confirmed `404` on a recorded lease runs fenced `ResetHostresHistory` (`history_gen + 1`, `rescan_needed = 1`) and unconditionally re-reads all affected leases; `(history_gen, rev)` orders views.
- **Status:** SQL/core landed (step 3, H2); `leases` wiring pending step 7.

### D-067 Step 07 ended the original design phase; fault-injection tests verify recovery
- **2026-11-26 · orchestrator:** Original design findings closed as acceptance scenarios verified by fault-injection tests; H1c later closed pre-step-4 paper hardening under D-122.
- **Status:** active.

### D-066 No full paper design-review rounds after step 06
- **2026-11-26 · Dima:** Original design phase closed with diff verification and Dima review before code; later review caps follow D-112/D-113/D-122.
- **Status:** active.

### D-065 Three durable wait attribution buckets plus broker waits
- **2026-11-26 · orchestrator (origin: G-14):** Claim/admit decisions split `waited_s` into `paused_s`, `retry_backoff_s`, and `contention_s` computed from durable rows only; `hostres` provides its own per-reason queue split.
- **Status:** pending implementation (step 4).

### D-063 Ф4 deploy constraints recorded without speculative schemas
- **2026-11-26 · orchestrator (origin: G-7):** Ф4 must prevent stale deploys from downgrading production (`superseded`; repo lease spans deploy + verify) and solve stopped-daemon self-deploy verification without a marker Catch-22.
- **Status:** active, Ф4 design constraint.

### D-062 Review 0003 run fixes: atomic retry, exit 69, envelope fence, `.faro-owner` GC
- **2026-11-26 · gemini-4-neon (origin: G-5/G-6/G-8/G-9):** Ladder retry derives successor in the failure transaction; `hostres exec` exit 69 maps to `spawn_error` (never `lost`); repo-lease fencing token = admitting envelope `seq`; GC reclaims temp/workspace dirs by terminal `.faro-owner`.
- **Status:** core landed (step 3); worker/GC pending steps 8, 13.

### D-061 Persist lease views only; SSE events trigger `GET`; receipts never stored
- **2026-11-26 · gemini-4-neon (origin: G-10, V-2):** `hostres_lease` view projection by `(history_gen, rev)` is the sole stored lease state; release receipts are acted on without storage; SSE lease events only trigger `GET /v1/leases/{id}`.
- **Status:** core landed (step 3); `leases` pending step 7.

### D-060 Ф3 scope cuts to exit gate
- **2026-11-26 · orchestrator (origin: step 06):** Deferred drafts/edits, dependencies, gate reminders, Faro-facing SSE stream (distinct from hostres SSE subscriber), `/v1/routing`, and `/v1/gates` to Ф4; folded `artifacts`/`repo_leases`/`task_repos` into columns; merged terminal/switch events.
- **Status:** active.

### D-059 Defer workspaces/comments/`report`; manifest embeds `stage-run.v1`
- **2026-11-26 · orchestrator:** Deferred `workspaces`, `remove_workspace`, `task_comments`, and `report` to Ф4; `run-manifest.v1` embeds `stage-run.v1` + `faro_revision`, `written_at`, `cli_home`.
- **Status:** active.

### D-058 Deadlines live on their owners (no timer table)
- **2026-11-26 · orchestrator (origin: G-5):** Removed `timers` and `timer.fired`; deadlines live on `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after`, and `outbox.not_before`.
- **Status:** active (DDL/SQL landed).

### D-057 Current-phase contracts and migrations only
- **2026-11-26 · Dima (supersedes D-041; origin: G-16):** Deleted `contracts/next/`, migrations `0002`–`0004`, `db/queries/next/`, and `config/work-types/next/`; each later phase designs its contracts and one migration when it starts (NFR-23).
- **Status:** active.

### D-056 Agent CLI versions pinned in automation Ansible
- **2026-11-26 · Dima:** Automation Ansible owns CLI version pins (initial Codex pin recorded at `0.172.0`; Claude, agy, opencode managed as later tasks); Faro raises `cli_untested_version` alert on drift.
- **Status:** active.

### D-055 Baseline implementation model roles
- **2026-11-26 · Dima (supersedes D-002):** Baseline allocation: Opus 5.5 acceptance tests, Gemini 4 Neon code, Opus/Codex cross-family reviews, Sonnet 5.5 mechanics (temporarily overridden by D-106 through 2026-12-03 and governed by D-112).
- **Status:** active (baseline).

### D-054 Mandatory cross-family review
- **2026-11-26 · orchestrator:** Reviewers must belong to a different model family than the author; Faro's Ф4 review stage enforces this (extended by D-097).
- **Status:** active.

### D-053 Derived UUIDv7 IDs, unit-owned watchdogs, and leasing every payload
- **2026-11-26 · Dima (amended by D-117/D-123):** IDs are derived deterministically from input ID; watchdogs run inside `faro worker exec` (stop causes only `cancel`, `lease_lost`); every stage payload runs under a `hostres` lease (`execute` = `agent`, `deliver` = `light` per D-117; submit intent in SQLite per D-123).
- **Status:** active.

### D-052 Stopped-daemon self-deploy window and idempotent deploy entrypoints
- **2026-11-26 · Dima:** Ф4 self-deploy stops Faro for backup/migration/verify; repo deploy entrypoints must be idempotent per revision.
- **Status:** active, Ф4.

### D-050 Recovery contract: durable intent, probe, one event
- **2026-11-26 · orchestrator:** Every side effect writes durable intent before acting, probes ambiguity, and emits one resulting event (hostres-specific settlement refined by D-123).
- **Status:** active (runtime wiring pending steps 6–14).

### D-049 Vendor `hostres` contracts byte for byte, never mirror
- **2026-11-26 · gpt-6.2-astra (origin: review 0002 X-10):** Vendor `contracts/hostres/v1/` verbatim at `PIN.json`; `$ref` outbound schemas and explicitly project inbound daemon-sent enums to `unknown`.
- **Status:** active (landed in step 1).

### D-048 Align with `hostres`: whole-need leases, `hostres exec`, cancel-by-request, cursors
- **2026-11-26 · orchestrator:** No child leases; every payload enters via `hostres exec` (exit 77 denied); cancel-by-request replays/looks up per D-123 then releases; events keyed by `(host_id, event_id)` with cursor committed per import.
- **Status:** active (pending steps 7–8).

### D-047 `invocations` is the sole usage record
- **2026-11-26 · orchestrator (origin: X-19):** Store tokens and exact `cost_usd` only on `invocations`; stage-run and task totals are sums.
- **Status:** active (DDL/SQL landed).

### D-046 Quota-aware routing waits for Ф4
- **2026-11-26 · orchestrator:** Ф3 runs one Claude account with no quota pools; `limit` waits on `retry_after` until reset.
- **Status:** active.

### D-045 Verified rollback ends `done(rolled_back)`
- **2026-11-26 · orchestrator:** In Ф4, a verified rollback marks the task `done(rolled_back)` so dependent children can proceed.
- **Status:** active, Ф4.

### D-044 Discord notifications and wall budget stay in Ф3
- **2026-11-26 · orchestrator:** Gates and alerts notify Discord, and per-tier wall budget (FR-38) runs in Ф3.
- **Status:** active (pending steps 9, 13).

### D-043 Lost lease stops active run
- **2026-11-26 · orchestrator:** Active run whose lease is lost stops (`lease_lost`) and resumes under a new lease (own `client_release` exception defined by D-103).
- **Status:** active (core landed in step 3; worker pending step 8).

### D-042 `regexp` ban covers Faro module packages and tests
- **2026-11-26 · orchestrator:** Lint forbids `regexp` across all packages in `github.com/Shiftuia/faro` (tests included); third-party dependencies are exempt since zero schemas use `pattern`.
- **Status:** active (landed in step 1).

### D-040 Every enum column has a schema-checked `CHECK`
- **2026-11-26 · orchestrator:** Every enum column carries `CHECK (col IN (...))` with an `-- enum:` marker verified against `contracts/`; later phases widen via SQLite table rebuild.
- **Status:** active (landed in step 1).

### D-039 Pure core: disjoint input vs. derived events and single column owners
- **2026-11-26 · claude-opus-5-5 (amended by D-114; origin: review 0001 F-17):** `x-faro-origin` partitions input and derived event kinds; each column group has one owner; scheduling uses unified `core/queue.Evaluate` (D-114).
- **Status:** active (`core/task` landed in step 3; `core/queue`/`core/ops` pending step 4).

### D-038 Claude CLI and user-unit sandbox spikes with recorded fallbacks
- **2026-11-26 · orchestrator:** Ф3 step 2 verifies `stream-json` + `--json-schema` + `--resume` (fallback: `--output-format json`) and user-unit sandbox properties (fallback: allowlist + docker shim + post-run checks + `sandbox: degraded`), harvesting rate-limit shapes read-only from v1 logs.
- **Status:** active, pending step 2.

### D-037 One `research` work-type declaration with three aliases
- **2026-11-26 · orchestrator:** Single `research` declaration; `research.repo`, `research.multi`, and `research.web` are intake aliases.
- **Status:** active (landed in step 1).

### D-036 Worker owns hostres lease acquisition
- **2026-11-26 · orchestrator:** `Worker.Prepare` acquires the lease (persisting SQLite intent first per D-123) and reports it in `stage_run.started`; core emits no lease commands.
- **Status:** active (pending step 8).

### D-035 Hostres client integration settings
- **2026-11-26 · orchestrator (narrowed by D-081/D-123):** Session TTL 300 s, 0600 secret file, lease `seq` fence, `hostres.v1` pin `9b0b43d`, FIFO by lease seq within class, hostres alerts imported via `/v1/events`.
- **Status:** active (pending step 7).

### D-034 Agent session capture hooks in Ф3 (no unified format yet)
- **2026-11-26 · Dima:** Store raw per-invocation stdout/stderr (≥ 30 days, `0600`), native transcript pointer (never copied), `run-manifest.v1` (forever), and per-invocation usage; never serve raw streams/transcripts.
- **Status:** active (pending steps 8–9).

### D-033 First-class observability and retention
- **2026-11-26 · Dima:** Structured JSON logs, tokens/cost, run and wait time per reason, lease telemetry, `/health`, and typed alerts built on the event log and read queries.
- **Status:** active (pending steps 12–13).

### D-032 No borrow, no GPU yield, no 5-minute interactive start guarantee
- **2026-11-26 · Dima + orchestrator:** Hostres classes order queues only; borrow, GPU yield, and bounded interactive starts are deferred.
- **Status:** active.

### D-031 UUIDv7 identity, writer `seq` order, hex unit names
- **2026-11-26 · Dima:** Identity IDs are UUIDv7 (`format: uuidv7`, generated outside core); order, cursors, and fencing use writer integer `seq`; systemd unit names use 32 hex digits (no dashed UUIDs).
- **Status:** active.

### D-030 No regex anywhere (NFR-19)
- **2026-11-26 · Dima:** Zero `regexp` imports in Go module/tests and zero `pattern`/`patternProperties` in any JSON Schema (earlier id-format allowance withdrawn same day); any exception requires Dima's ADR approval.
- **Status:** active (enforced in step 1).

### D-029 Per-model quota pools (`applies_to`)
- **2026-11-26 · Dima:** Pools declare `applies_to` models/families; candidates require every applicable pool above reserve, shown in `/v1/routing` and HQ.
- **Status:** active, Ф4.

### D-028 Repo contract filename `faro-contract.toml`
- **2026-11-26 · claude-opus-5-5:** Per-repo config uses `faro-contract.toml` (keeping v1 `repo-contract.toml` untouched). (Step-02 Ф4 gate sketches deferred for redesign under D-057.)
- **Status:** active.

### D-027 Two schema profiles and committed generated code
- **2026-11-26 · claude-opus-5-5 (refined by ADR-0005/H2):** Full draft 2020-12 for records/events/API; Claude ∩ OpenAI subset + stripped wire copies for agent outputs; `go-jsonschema`, `jsonschema/v6`, `json-schema-to-typescript`; committed generated code.
- **Status:** active (landed in step 1 / H2).

### D-026 HQ Agents tab migrates wholly to Faro `/v1` in Ф5
- **2026-11-26 · orchestrator:** Remove Kanban/shuffler UI from HQ Agents tab once ported to Faro `/v1` in Ф5.
- **Status:** active, Ф5.

### D-025 Opaque stable usage-pool IDs
- **2026-11-26 · orchestrator:** Automation's usage collector adds stable per-window IDs in Ф4; Faro models `pool_id` as an opaque string.
- **Status:** active, Ф4.

### D-024 Minimal read-only HQ tasks panel in Ф3
- **2026-11-26 · Dima:** Build a read-only HQ tasks panel on `/v1` after Ф3 step 12 so Dima reviews the 10 exit research tasks in HQ.
- **Status:** active (pending after step 12).

### D-023 `[roles.<id>]` config bridge ahead of `role.yaml` extensions
- **2026-11-26 · orchestrator:** Permission ceiling, default model, and compatible work types come from `[roles.<id>]` until `agent-skills` `role.yaml` adds them (plus `researcher` role) before Ф4.
- **Status:** active (pending step 5).

### D-022 Paused intake queues by default; replay beats opt-out
- **2026-11-26 · orchestrator (amended by D-121):** Paused Faro queues incoming tasks (`paused` wait); `reject_if_paused` opts out on fresh keys only (replays resolve first per D-121).
- **Status:** active (pending step 6).

### D-021 Self-deploy requires zero active runs
- **2026-11-26 · orchestrator:** Ф4 self-deploy starts only once active stage runs reach zero.
- **Status:** active, Ф4.

### D-020 Ф4 ships `claude` and `codex`; `agy` gated by fixtures
- **2026-11-26 · orchestrator:** Ф4 runs `claude` and `codex`; `agy` uses native `--json-schema` if its fixtures pass, else file mode.
- **Status:** active, Ф4.

### D-019 Gate answers via CLI and Discord; HQ answers later
- **2026-11-26 · Dima:** Gates are answered via CLI and Discord through `POST /v1/gates/{id}/answer` with typed actor; HQ write support follows later.
- **Status:** active (pending step 12).

### D-018 Only stopping gate defaults apply automatically
- **2026-11-26 · orchestrator (tightened for Ф3 by FR-66/D-109):** Approvals never auto-approve at a deadline; in Ф3, only `cancel` auto-applies at a deadline.
- **Status:** active (core landed in step 3; scheduler pending step 4).

### D-017 Multi-account ordering by weekly headroom, then config order
- **2026-11-26 · orchestrator:** Among eligible accounts in Ф4, highest remaining weekly headroom % wins; ties break by config order.
- **Status:** active, Ф4.

### D-016 Park v1 and other work until migration
- **2026-11-26 · Dima:** v1 takes no work while Faro is built; no `reserved_external` capacity modeling needed.
- **Status:** active.

### D-015 Separate task/run lifecycles, typed waits/gates, single retry ladder
- **2026-11-26 · claude-opus-5-5:** Separate task vs. stage-run states; waits are live typed reasons, not states; one retry ladder; typed gates only; no `triage` or auto-reclaim.
- **Status:** active (core landed in step 3).

## Plan of record (2026-11-26)

### D-014 Go + SQLite WAL + `sqlc` + `goose` + enforced boundaries
- **2026-11-26 · Dima + claude-opus-5-5:** One static Go binary, single-writer SQLite WAL, `sqlc`, `goose`, JSON Schema codegen, `exhaustive`, `depguard`, `forbidigo`, `go-arch-lint`.
- **Status:** active (landed in step 1).

### D-013 Single writer, transactional outbox, pure core
- **2026-11-26 · claude-opus-5-5:** One engine write loop commits each input with its derived events and outbox rows; idempotent adapters; zero IO/clock/fs in `core/`.
- **Status:** active (`core/task` landed; engine pending step 6).

### D-012 Structured outcomes, spec-lite, contracts first, separate acceptance
- **2026-11-26 · orchestrator (multi-model roles per D-055/D-106/D-112):** Step runs follow briefs returning structured JSON; spec-lite and contracts precede logic; acceptance tests come from a separate run; v1 is not used to build Faro.
- **Status:** active.

### D-011 Name and separate repos (`faro`, `hostres`)
- **2026-11-26 · orchestrator:** v2 is named **faro** (deterministic riffle shuffle); separate private repos `~/dev/faro` and `~/dev/hostres`.
- **Status:** active.

### D-010 Remote workers on any available machine
- **2026-11-26 · Dima:** Ф6 remote workers may run on any available machine (starting with command stages; macOS uses Faro slots per D-089).
- **Status:** active, Ф6.

### D-009 Roles are first-class
- **2026-11-26 · Dima:** Roles compose with work types; effective stage permission = stage permission ∩ role ceiling.
- **Status:** active (core landed; manifest loader pending step 5).

### D-008 Ordered multi-CLI, multi-subscription routing
- **2026-11-26 · Dima:** Keep multi-CLI/multi-account routing as an ordered most-specific `(work_type × stage × tier) → candidates` table (one account in Ф3, full pools in Ф4).
- **Status:** active (Ф3 single account; Ф4 full).

### D-007 v1 stays read-only and untouched
- **2026-11-26 · Dima:** Never modify `~/dev/shuffler` or `~/.hermes/kanban.db`; product cards migrate per repo, shuffler-core cards archive.
- **Status:** active.

### D-006 No preempt or yield
- **2026-11-26 · Dima:** Preemption and GPU yield are not carried over into Faro.
- **Status:** active.

### D-005 `hostres` is a separate, mandatory Linux broker
- **2026-11-26 · Dima:** `hostres` is its own daemon/repo; Faro has no off mode on Linux (without cgroups, `hostres` runs slots mode; future macOS workers use Faro slots per D-089).
- **Status:** active.

### D-004 Own SQLite task store; Hermes Kanban becomes archive
- **2026-11-26 · Dima:** Faro owns tasks, gates, and events in SQLite; no hand-moved board; HQ is the sole UI (Hermes read-only import in Ф5).
- **Status:** active (Ф3 store; Ф5 import).

### D-003 Direct migration to v2 (no waves or shadow mode)
- **2026-11-26 · Dima (reconciled with D-016):** Build v2 directly without refactoring Python v1 or running a shadow mode; v1 stays parked until repos migrate (D-016).
- **Status:** active.

### D-001 Fabro for ideas only
- **2026-11-26 · Dima + orchestrator:** Do not fork Fabro; borrow design ideas only.
- **Status:** active.
