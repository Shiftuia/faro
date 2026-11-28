> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 07 report: close the step-06 verification (review 0004)

## What was done
This was the last design step. Each faro finding of review 0004 got a fix **and** a step-by-step acceptance scenario. From here, fault-injection tests verify those scenarios, and no paper review follows. Each row of `plan/07-fix-log.md` gives the fix and its scenario.

| finding | fix in one line | scenario |
|---|---|---|
| V-2 (consumer) | A lease event triggers `GET /v1/leases/{id}`. The event payload is never the projection. | L-8 |
| V-3 | Resolve L and write it to `lease.json` **before** `started`; no new writer operation | G-2b |
| V-4 | Lookup by `(session_id, request_id)` in an ended session. The retiring secret is kept until every durable submit intent is resolved. | G-2e (e2–e4), G-1h |
| V-5 | `history_gen` (cursor row) plus `lease_gen` (run). The projection is ordered by `(gen, rev)`, the key is `lease:<gen>:<id>:<rev>`, and affected leases are re-read unconditionally after a reset. | R-9, R-4 |
| V-6 | `NextDeadline(now)` returns future deadlines only, after a Schedule fixed point with the same `now`. `retry_after` is kept. | R-10 |
| V-7 | Expiry names its row (`expires_set_seq`) and applies only while that row is active and due | R-11 |
| V-9 | The deliver job carries the stored research result. It does not read the execute run dir. | G-3f |
| V-10 | The start_job claim re-checks run state and the absence of a stop in the same statement | G-2f |
| V-11 | A recorded cancel wins at `ended`. The actual result is stored and the task is cancelled, with no successor or retry. | L-3, L-3b |
| V-14 | `intent.json` lives in a per-task `delivery_dir`. Its first path is reused by every attempt. | G-3g |
| V-15, V-16 | The slice is re-ordered with per-step hostres gates and one owner per scenario. Step 9 is split, giving 14 runs. | P-1, P-2 |

- **hostres re-pinned at `a7876d2`:** 21 files; `event`, `lease-request`, `lease` and `usage-summary` changed. The new hostres invalid fixtures `invalid-holding-terminal-without-usage` and `invalid-usage-without-grant` are now rejected by the pin.
- **SQL probes.** A scratch script (`$TMPDIR`, not committed) ran the review's sequences against the new queries in in-memory SQLite. All 16 checks passed:
  - V-10: the stale claim updates 0 rows, and so does the dispatched variant; a re-attach without a stop updates 1 row.
  - V-6: at 00:01 the next wake-up is 00:30.
  - V-5: `expired@4` updates 0 rows in gen 0 (the review's result) and 1 row in gen 1; a late gen-0 view and a replay are ignored; a reset with no cursor row starts gen 1.
  - Step 5 turns these probes into Go tests.
- **Slice (V-15, V-16).** `docs/phase-3-slice.md` has a hostres gate table, an "owns" column and 14 steps. Role loading moved to step 5. The old step 9 is now 9 (runner and capture) and 10 (permissions and every real-process run, including the leases `realproc` run moved from step 7). The integrated rerun is step 14.

## Sizes
| file | lines | bytes |
|---|---|---|
| ADR-0001 | 172 → 174 (+1 %) | +9.8 % |
| ADR-0002 | 100 → 100 | +2.2 % |
| ADR-0003 | 44 → 44 | 0 % (two step numbers corrected) |
| ADR-0004 | 89 → 89 | +7.5 % |

The schema change added one field per fix and no new kinds, tables or commands:
- `expires_set_seq`, `history_gen`, `research`, `delivery_dir`;
- `source_run_dir` became `source_stage_run_id`;
- 2 DDL columns, 0 new queries (one renamed).

Counts are unchanged: 10 tables, 19 event kinds, 4 commands, 11 API operations, 35 queries. There are 2 new invalid examples, for 75 in all.

## Acceptance
- **AC-1:** `plan/07-fix-log.md` has one row each for V-2 (consumer), V-3, V-4, V-5, V-6, V-7, V-9, V-10, V-11, V-14, V-15 and V-16. Each row names its scenario: L-8, G-2b, G-2e/G-1h, R-9, R-10, R-11, G-3f, G-2f, L-3/L-3b, G-3g, P-1 and P-2. All of these are in `docs/acceptance-scenarios.md`.
- **AC-2:** `python3 -I scripts/validate_contracts.py` ends with `ALL CHECKS PASSED`, and its output includes:
  - `15 schemas … regex keywords: 0`;
  - `0001_init.sql: Up loads (sqlite 3.53.1); 10 tables` and `0001 Down drops everything`;
  - `35 sqlc queries compile`;
  - `hostres pin: 21 vendored schemas equal /home/shiftuia/dev/hostres/contracts/v1 (pin a7876d2)`;
  - `105 hostres fixtures strict against the pin; outbound 10 faro lease requests valid … inbound 6 wait, 13 lease view (4 terminal with usage), 2 event projections`.

  `grep -rlE '"pattern(Properties)?"' contracts config` finds 0 files.
- **AC-3:** `docs/phase-3-slice.md` has the H1/H3/H4/H5 prerequisite table, a per-step "needs (faro / hostres)" column, an "owns" column and 14 steps. Its honest total is **14 implementation runs + 14 acceptance runs + 1 HQ panel run + 10 real tasks**, with hostres not counted. That becomes 15–16 runs if step 7 or 8 overruns (OQ Q16).
- **AC-4:**
  - Commits `100b169` (contracts, pin, DDL, queries) and the docs/plan commit are pushed to `origin main`.
  - `git ls-files '*.go'` returns 0, and `acceptance/` does not exist.
  - `~/dev/hostres` (at `a7876d2`, clean) and `~/dev/shuffler` (clean) were only read.
  - Scratch scripts lived under `$TMPDIR`.

## Decisions taken here (defaults, in the result's `questions`)
- **V-3:** resolve before `started`, rather than adding a writer operation that binds the lease later. The rule is one ordering, and the schema gains nothing.
- **V-9:** carry the result in the job, rather than having GC retain the file. The validated result is already stored forever, so GC needs no look-ahead to pending deliveries.
- **V-10:** an atomic re-check in the claim, rather than a cancel in the same transaction. Only the claim also covers a `dispatched` start_job re-claimed after a crash.
- **V-5:** a faro-side history generation, rather than hostres `instance_id`. `instance_id` changes on every daemon start, while revisions survive a restart. After a restore, a still-held lease of a terminal run is released `abandoned`, and faro keeps its own stored terminal view.
- **V-11:** cancel beats a result in grace (OQ Q18 records the alternative).
- **V-16:** 14 runs (OQ Q16 updated). Steps 7 and 8 are split only if they overrun.
- As in steps 01–06, this step writes no code, so the brief's AC-1–AC-4 serve as its acceptance criteria in place of a spec-lite.
