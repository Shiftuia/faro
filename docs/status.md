# Implementation status

As of 2026-11-28, branch `f3-hardening` after H1c design simplification (last design round under D-122; main at step 3 acceptance, `e49c097`). Updated on every merge to main (AGENTS.md). Plan source: [phase-3-slice.md](phase-3-slice.md) (Ф3, 14 steps). Decisions: [decisions.md](decisions.md).

Design (Ф1, steps 01–07, 2026-11-26): **done**. That took 7 runs, 3 design reviews (0001–0003) and 1 diff verification (0004). The last design commit is `b082dae`.

## Ф3 steps

"Agent runs" counts the `plan/f3-NN*` briefs of a step plus its reviews. Steps start with a test-author run, which a separate implementation run then answers.

| step | name | state | merged commit | agent runs so far | reviews |
|---|---|---|---|---|---|
| 1 | `0001-module-contracts` | done | `9d2f5ef` (fast-forward) | 9: briefs 1a, 1a-2, 1b, 1c, 1d, 1e, 1f + 2 reviews | [0005](reviews/0005-f3-step1-code-review.md) (codex: fix needed), [0006](reviews/0006-f3-step1-fix-verification.md) (opus: fix needed; closed by 1f) |
| 2 | `0002-spikes` | not started | — | 0 | — |
| 3 | `0003-core-task` | done | merge of `f3-step3` (27.11) | 12: briefs 3a, 3b, 3c, 3d, 3e, 3f, 3g, 3h + 3 reviews | [0007](reviews/0007-f3-step3-code-review.md) (codex: 0/15/1, fix needed), [0008](reviews/0008-f3-step3-fix-verification.md) (opus: 1 major), [0009](reviews/0009-f3-step3h-verification.md) (opus: accept) |
| 4 | `0004-core-queue-ops` | not started | — | 0 | — |
| 5 | `0005-store-config-roles` | not started | — | 0 | — |
| 6 | `0006-engine-intake` | not started | — | 0 | — |
| 7 | `0007-leases` | not started | — | 0 | — |
| 8 | `0008-worker` | not started | — | 0 | — |
| 9 | `0009-claude-runner` | not started | — | 0 | — |
| 10 | `0010-permissions-realproc` | not started | — | 0 | — |
| 11 | `0011-vault` | not started | — | 0 | — |
| 12 | `0012-read-api-cli` | not started | — | 0 | — |
| 13 | `0013-ops` | not started | — | 0 | — |
| 14 | `0014-killmatrix` | not started | — | 0 | — |

Outside the 14 steps: the HQ read-only tasks panel (HQ repo, after step 12) and the 10 real research tasks (the Ф3 exit, after step 14). Both are not started.

## Now
- **Hardening H1 + H1b + H1c design done (28.11, `f3-hardening`, last design round under D-122):** [ADR-0006](adr/0006-f3-hardening-and-ownership.md) and decisions D-114–D-123 settle all single-owner rules using existing primitives wherever possible: scheduling/intake/reads (with replay preceding `reject_if_paused`, matched `(lease_id, history_gen)` live `hostres_wait` or omitted, and fail-closed startup config checks for missing or disabled pinned accounts preserving `config.v1` loader rules), SQLite-persisted `request_id` submit intent + one unbounded `reconcileIntent` over hostres FR-10/FR-27 (run stays in current state showing `hostres_unavailable` wait and raising `hostres_unreachable` alert after a fixed time; stop/cancel interrupts and calls `reconcileIntent` before release; `G-1i`, `G-2g`), session references held until `reconcileIntent` returns terminal or confirmed `404` in current `history_gen`, `OpenLeases` excluding `'unknown'`, unified `EventByIdempotencyKey` request identity across all 4 write endpoints (`unknown_entity` → `404`), G-2b (step 8 late external job) and R-11 (step 4 core boundary) dispositions, eight pre-step-4 hardening rules (`H-1`–`H-8`), and all 10 literal SQL/DDL defects (`SQL-1`–`SQL-10`). Collector precedence and `FR-58` sandbox attribution stay deferred to steps 8–10.
- **Step 3 accepted (28.11):** merged and accepted by Dima under D-112 after `3i`–`3l` (D-107–D-113); carry-overs fold into H2 below.
- `make check` takes 12–15 s on a cold cache.
- hostres prerequisites: H1 is done, and step 1 is pinned to hostres `9b0b43d`. H3 gates step 7, H4 gates step 8, and H5 gates steps 10 and 14. hostres tracks their state in its own `f2-step4` / 4j review.

## Next
1. **Hardening H2 (before step 4):** implement the settled pre-step-4 contract, DDL, SQL query, and `core/task` fixes and pin `H2-AC-1`–`H2-AC-10` ([ADR-0006](adr/0006-f3-hardening-and-ownership.md)), keeping existing `acceptance/step1/` and `acceptance/step3/` tests green untouched:
   - canonical 30-char UTC DDL `CHECK`s, `core/task` canonicalising every emitted timestamp with a whole-second wire-input persistence probe (keeping `acceptance/step3/review0012_persistence_test.go` green), and sub-second tests across all 9 SQL queries (`SwitchRows`, `NextDeadline`, `DispatchableCommands`, `HealthCounts`, `LastMaintenance`, `InsightCost`, `InsightRunTimes`, `InsightWaits`, `InsightFailureRate`);
   - `invocations.cost_usd` `TEXT` storage (removing SQL `sum(i.cost_usd)`);
   - `x-faro-resource-profiles` (`agent`, `light`) → `contract/resource_profiles_gen.go`, `job.paths.temp_root` doc fix, and complete `core/task` `job.v1` assembly;
   - `RequeueDispatchedCommands`, pending-only `DispatchableCommands` / `ClaimCommandAttempt` / `HealthCounts`, `config.v1` maintenance anchor, `outbox_open_scheduled_maint` unique index, `OpenMaintenance` schedule filter, and `not_before` widening in both `outbox` `CHECK` and `contracts/command.v1.json`;
   - `OpenLeases` and `stage_runs_open_lease` excluding `'unknown'` and terminal states (including ended runs with draining leases), fenced `AdvanceHostresCursor` / `InitHostresCursor` / `ResetHostresHistory` + `rescan_needed` + `MarkHostresRescanComplete`, persisted submit intent `(hostres_session_id, hostres_request_id)` with `hostres_lease_id IS NULL`, and aggregate-driven `UpdateStageRunLease` + relaxed `hostres_lease_seq` `CHECK` (with R-9c preservation);
   - unified `EventByIdempotencyKey` lookup (payload/rejection join, cross-endpoint collision `switch.set` K → `task.submitted` K, `unknown_entity` → `404` mapping in `api-write.v1.json`);
   - targeted schema-to-SQL NUL boundary tests and step-3 contract carry-overs (verification 0015: option-id uniqueness and default membership in agent-constraint table, three length bounds as schema keywords in full `contracts/result.research.v1.json`, register the 0015 exotic; review 0009: lower `version` `maximum` to `9007199254740991` in `work-type.v1` and `common.v1` + DB `CHECK` + invalid example, nits N1–N4, failure-gate example labels).
   - **Removed from H2 in H1c (D-122, D-123):** no leases-coordinator ownership transfer, `owner` fields, `unresolved_intents[]`, or `hostres_intent_unreconciled` contracts; removed bounded hostres-submit `failed(unreconciled)` and H2-AC-8's unreconciled-terminal `core/task` observation clause (replaced by SQLite-persisted `request_id` intent + unbounded `reconcileIntent`); removed H2-AC-6's `event.v1` `observation_kind` / `stage_runs.lease_terminal` / `core/task` `LeaseTerminal` additions (replaced by excluding `'unknown'` from `OpenLeases`); removed `H2-AC-11` (`api-read.v1` `account_disabled` + `wait.account_id`, replaced by fail-closed startup config check).
2. **Step 2 (spikes)** can run in parallel at any time; it needs nothing.
3. **Step 4 (`0004-core-queue-ops`)** follows H2, implementing `core/queue.Evaluate` (single evaluator for scheduling and read waits, `agent_slots` drain-down FR-23) and `core/ops` (unconditional scheduled maintenance reschedule, NUL/control-char text checks, R-11 stale-input rejection). Step 4/5 own `account_id` existence at the config/queue boundary (`ADR-0006 §1.1`, review 0017 Finding 3, `X-16`), and step 5's `store.CanonicalTS` must be the sole timestamp parameter codec for the 9 timestamp-comparing SQL queries (review 0017 §4 #2).
4. **Step 12 (`0012-read-api-cli`)** exact decimal `cost_usd` summation in Go must guard scientific-notation exponent expansion against OOM/CPU blowup (e.g. `1e999999999`) and preserve `all NULL → null` vs `"0"` (review 0017 §4 #3, `X-18`).
