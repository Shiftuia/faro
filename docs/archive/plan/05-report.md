> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 05 report: cross-model review 0002 applied (design fix, no Go code)

## Summary
- All 16 faro findings named in the brief are applied, none rejected. X-5 is the client side, X-8 and X-9 are Ф4, X-15 is Ф6 and X-16 is Ф4. The rows are in [`05-fix-log.md`](05-fix-log.md), which also covers the hostres-only findings and brief decisions 2–4.
- **Recovery contracts** are in [ADR-0001 §15](../docs/adr/0001-faro-architecture.md): for each side effect, the durable intent written before it, the probe run after an ambiguous outcome, and the single resulting event. The side effects are unit start, cancel while starting, lease loss, vault push, integrate push, deploy/rollback, self-deploy and notification.
- [`docs/acceptance-scenarios.md`](../docs/acceptance-scenarios.md) is new. It holds:
  - the three release-gate outcomes as step-by-step cases (G-1 uncertain start, G-2 cancel while queued, G-3 vault push with its original SHA), with variants;
  - L-1–L-5 for X-3;
  - D-1–D-3 for X-8.
- **hostres alignment (step 05):**
  - hostres `contracts/v1` is vendored byte for byte at `1455c85` (`contracts/hostres/`, `PIN.json`), and faro's mirror is deleted;
  - the sent request is the pinned schema narrowed by faro's rules;
  - received data is stored only as explicit projections with `unknown`;
  - every unit runs `hostres exec` (exit 77 = `lease_lost`);
  - cancel is by request;
  - there are no child leases (gpu `exclusive` is declared up front);
  - hostres events are keyed `hostres:<host_id>:<event_id>`, and the cursor commits with the import.
- **Validator §10** now checks the pin in both directions against the real hostres fixtures (see AC-2).
- **Deleted machinery:**
  - the hostres mirror types;
  - the stop causes `stall` and `budget` (watchdogs run inside the unit, so no engine timers are needed);
  - run-level usage (11 `stage_runs` columns and 3 payload fields; invocations are the only source);
  - `command_result/stop_job`;
  - the flat receipt columns.
- **Added:**
  - one input kind (`stage_run.lease_observed`);
  - failure class `unreconciled` (the explicit gate);
  - reject reason `stale_attempt`;
  - columns `temp_dir`, `lease_receipt_json`, and `timers.created_seq`/`ordinal`;
  - `delivery.v1` `blob`/`recovered`;
  - the hostres projections.
- [`docs/phase-3-slice.md`](../docs/phase-3-slice.md) now has 8 runs in the review's order. The hostres Ф2 broker and Go client are an explicit prerequisite of step 5. The kill matrix (release gate) runs in step 8. Acceptance runs, the HQ panel and the 10 real tasks are tracked separately.

## Counts (before = `0645499`, after = this step)
| | before | after |
|---|---|---|
| Ф3 tables | 16 | 16 |
| Ф3 event kinds (input / derived) | 33 (24 / 9) | 34 (25 / 9) |
| total event kinds (Ф3–Ф6) | 41 | 42 |
| command kinds (Ф3 / total) | 5 / 8 | 5 / 8 |
| command result shapes (Ф3) | 4 | 3 |
| `stage_runs` columns (Ф3) | 59 | 50 |
| terminal payloads with run-level `usage` | 3 | 0 |
| failure classes / stop causes / reject reasons | 11 / 4 / 9 | 12 / 2 / 10 |
| `common.v1` hostres defs | 8 (mirrors: request, receipt, wait) | 14 (narrowing + projections; no mirrored field) |
| faro JSON Schemas (live + next) | 21 + 11 | 21 + 11, plus 23 vendored hostres files |
| examples | 65 | 72 |
| sqlc queries (Ф3 / later) | 41 / 8 | 45 / 9 |
| hostres fixtures checked by the validator | 0 (enum compare and 1 request) | 91 strict, plus outbound and inbound projections |
| Ф3 implementation runs | 7 | 8 |
| JSON Schema regex keywords | 0 | 0 |

ADR sizes against the brief's ±15 %:

| ADR | lines | characters |
|---|---|---|
| 0001 | 185 → 190 | +14.8 % (words +17 %, since identifiers are short tokens) |
| 0002 | 124 → 124 | +1.0 % |
| 0003 | 41 → 42 | +9.7 % |
| 0004 | 90 → 93 | +14.7 % |

To stay inside the limit, ADR-0001 dropped the inline `/v1/routing` JSON (the full copy stays in `contracts/next/examples/api.routing-status.ac5.json`), and its sections were tightened.

## Acceptance
- **AC-1:** `plan/05-fix-log.md` has rows for X-1, X-2, X-3, X-5, X-7, X-8, X-9, X-10, X-13, X-14, X-15, X-16, X-17, X-18, X-19 and X-20 (16, all applied). It also has rows for the hostres findings X-4, X-6, X-11, X-12 and for brief decisions 1–4.
- **AC-2:** `python3 -I scripts/validate_contracts.py` → `ALL CHECKS PASSED` (summary lines):
  ```
  ok   21 live + 11 next schemas checked against the 2020-12 meta-schema; regex keywords: 0
  ok   phase F3: 21 schemas, 677 $refs resolve … phase F6: 32 schemas, 849 $refs resolve
  ok   72 example documents
  ok   0001_init.sql [F3]: Up loads in order (sqlite 3.53.1); 16 tables
  ok   0002_phase4.sql [F4]: … 21 tables ; 0003_phase5.sql [F5]: … 22 tables ; 0004_phase6.sql [F6]: … 22 tables
  ok   179 enum-like IN lists carry a marker and match their schema enum at the migration's phase
  ok   45 sqlc queries compile against the Ф3 schema ; 9 against the final (Ф6) schema
  ok   hostres pin: 23 vendored schemas equal /home/shiftuia/dev/hostres/contracts/v1 (pin 1455c85)
  ok   hostres pin: 91 hostres fixtures strict against the pin; outbound 6 faro lease requests checked,
       hostres lease-request fixtures accepted/rejected by faro as hostres does; inbound projections
       5 wait, 8 receipt, 11 lease view, 2 event
  ALL CHECKS PASSED
  ```
  `grep -rn '"pattern"\|patternProperties' contracts config` → 0.

  Mutation check on scratch copies under `$TMPDIR`: each mutation below makes the validator exit 1 with the expected FAIL lines.
  1. The old mirror is used instead of the pinned request. This hits the X-10 `{0, 0, none}` case: `hostres.lease-request.zero.invalid.json` and hostres `invalid-zero-resources-faro.json` are accepted.
  2. The wait projection forbids `eligible_wait_ms`, `wait_deadline_at` and `wait_ms_by_reason` again (the X-10 inbound case).
  3. `unknown` is dropped from the lease-state projection.
  4. A vendored file is edited.
  5. The hostres checkout moves past the pin.
  6. The receipt `usage` is not nullable (the draining receipt).
  7. `interactive` is allowed for faro.
- **AC-3:** `docs/acceptance-scenarios.md` covers:
  - G-1 (a–f): uncertain start → one execution or a `failure` gate;
  - G-2 (a–d): cancel while queued → no runnable work;
  - G-3 (a–e): vault push recovered with its original SHA;
  - L-1–L-5 (X-3): lease lost while faro is down, crash after SIGTERM, result during grace, watchdog while faro is down, exit 77;
  - D-1–D-3 (X-8): retry after activation, a newer deploy then a stale rollback, serial per target.
- **AC-4:** `docs/phase-3-slice.md` has the 8-run table with a prerequisite column. Step 5 requires the hostres Ф2 broker and Go client. Step 8 holds the release gate. The before/after counts are above.
- **AC-5:**
  - Commits: `1f9b51a` (contracts, DB, validator) and the docs commit, both pushed to `origin main`.
  - `git ls-files '*.go'` → 0.
  - `~/dev/hostres` (still at `1455c85`, clean) and `~/dev/shuffler` were only read.
  - Scratch scripts and the mutation copies lived under `$TMPDIR`.

## Decisions taken here (defaults, in the result's `questions`)
- **Deterministic ids (X-17):** ids are derived from the input id, not recorded allocations. A UUIDv7's random bits come from `sha256(input id ‖ k)`.
- **Watchdogs (X-3):** watchdogs moved into `faro worker exec`. This removes the stop causes `stall` and `budget`. It is the smaller answer to "no input requests the kill".
- **Worker intents (X-7, X-8):** they live in the run dir (`intent.json`), not in engine events. Recover reads them before any relaunch.
- **Self-deploy (X-9):** the daemon is stopped for the window (new open question Q14), not put into an online quiesce.
- **Deliver stages:** they also run as `hostres exec` units under a `light` lease, so every payload is fenced.
- This step writes no code. As in steps 01–04, the brief's AC-1–AC-5 serve as its acceptance criteria, in place of a spec-lite.
