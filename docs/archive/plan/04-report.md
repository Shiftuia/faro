> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 04 report: review applied, decisions applied (design fix, no Go code)

## Summary
The design package is ready for Ф3 code, pending Dima's review together with hostres.
- All 36 review findings are dispositioned in [`04-fix-log.md`](04-fix-log.md): 35 applied, and F-32 applied in parts 1–2 with part 3 rejected. The same log covers decisions 1–8 and the addendum.
- The three blockers are answered on paper:
  - core API: inputs vs derived events, scheduler decisions, one owner per fact (ADR-0001 §2, db.md);
  - IO out of the write transaction: the worker builds the job in Prepare (ADR-0001 §1, ADR-0004 §1);
  - hostres client side: exactly hostres.v1 `client-integration.md` §1, pinned by the validator (ADR-0001 §9).
- `contracts/` now holds only the Ф3 vocabulary. Ф4–Ф6 live in `contracts/next/` (11 schemas plus `vocabulary.json`), `config/work-types/next/` (7 declarations) and the phase migrations `0002`–`0004`. The validator applies the phases in order and checks everything against each phase.
- No regex is left: 0 regex keywords, AC ids are integers, and the DDL has no LIKE or GLOB. The validator itself was rewritten without `re`. NFR-19 and AGENTS.md carry the rule.
- New: [ADR-0004](../docs/adr/0004-agent-runs.md) for agent runs (worker exec, structured-output spike and fallback, session capture, checkpoint, sandbox, steer, TMPDIR), `run-manifest.v1`, the `invocations` table, per-model quota pools, and an Observability section (ADR-0001 §14).
- [`docs/phase-3-slice.md`](../docs/phase-3-slice.md) lists the exact Ф3 vocabulary and 7 ordered steps, each with its spec-lite topic.

## Final counts
| | before (step 02) | after: total (Ф3–Ф6) | after: Ф3 |
|---|---|---|---|
| tables | 31 | **22** (Ф4 +5, Ф5 +1 FTS) | **16** |
| event kinds | 66 | **41** (Ф4 +8) | **33** (24 input, 9 derived) |
| command kinds | 12 | **8** (Ф4 +2, Ф6 +1) | **5** |
| contracts (JSON Schema) | 31 | **32** (21 live + 11 in `next/`; +`run-manifest`, −0) | **21** (+ `api.v1.yaml`, 17 paths) |
| work-type declarations | 11 | **9** | **2** (`research`, `report`) |
| task / stage-run states | 9 / 8 | 8 / 7 | 6 / 7 |
| stage kinds | 9 | 8 | 2 |
| JSON Schema regex keywords | 79 (+1 README mention) | 0 | 0 |

Extra relative to the review's estimate:
- Tables: `invocations` (decision 6) and `alerts` are in Ф3.
- Commands: `send_notification` is in Ф3.
- Events: `alert.raised/cleared` are in Ф3. In return, `workspace.*` and `artifact.recorded` were folded away.

## Acceptance
- **AC-1:** `plan/04-fix-log.md` has rows F-1 … F-36 (36) plus decisions 1–8 and the addendum.
- **AC-2:** `grep -rn '"pattern"\|patternProperties' contracts config | wc -l` → `0`. `python3 -I scripts/validate_contracts.py` → `ALL CHECKS PASSED`. Excerpt:
  ```
  ok   21 live + 11 next schemas checked against the 2020-12 meta-schema; regex keywords: 0
  ok   phase F3: 21 schemas, 660 $refs resolve … phase F6: 32 schemas, 824 $refs resolve
  ok   65 example documents          # 22 must-reject, each rejected for its stated reason
  ok   9 work-type declarations      # schema + graph rules of their phase
  ok   8 agent-facing schemas
  ok   0001_init.sql [F3]: Up loads in order (sqlite 3.53.1); 16 tables
  ok   0002_phase4.sql [F4]: … 21 tables ; 0003_phase5.sql [F5]: … 22 tables ; 0004_phase6.sql [F6]: … 22 tables
  ok   179 enum-like IN lists carry a marker and match their schema enum at the migration's phase
  ok   31 JSON columns name their schema; every enum column has a CHECK
  ok   41 sqlc queries compile against the Ф3 schema ; 8 against the final (Ф6) schema
  ok   api.v1.yaml: 17 paths, 39 schema refs resolve
  ok   hostres pin: mirror enums and lease requests agree with ~/dev/hostres/contracts/v1
  ALL CHECKS PASSED
  ```
  Mutation check (scratch copy): each of these makes the validator exit 1 with the expected FAIL line:
  - a `pattern` added to `common.v1`;
  - `held` dropped from the Ф4 `task_state` CHECK;
  - a missing `-- enum:` marker;
  - a broken `0003`;
  - a `landed → execute` path;
  - `interactive` added to the faro hostres class.
- **AC-3:** the validator runs every migration's Up part in order on one empty in-memory SQLite DB (Python `sqlite3`, SQLite 3.53.1) without error. It ends with `integrity_check` ok and `foreign_key_check` empty. Every enum-like `IN (…)` list carries an `-- enum:` marker matching its schema enum at the migration's `-- phase:`, and every column that is an enum anywhere has a CHECK in every table. Later phases widen CHECKs by the SQLite table rebuild (`goose NO TRANSACTION`, foreign keys off, one transaction).
- **AC-4:** `grep -rniE 'yield|borrow|loan' contracts config db` → 0 lines. `preempt` appears only in a schema description stating there is no preemption flag, and in the must-reject example `contracts/examples/hostres.lease-request.preemptible.invalid.json`, which proves the field is refused. Removed:
  - the `hostres_lease.yield_requested` event;
  - stop cause and reason `yield`;
  - `preemptible` on requests and repo-contract steps;
  - FR-47 (number kept as "removed");
  - GPU step bounds.

  The remaining mentions in docs are statements that yield and borrow are deferred in hostres.
- **AC-5:** ADR-0001 §7 "Worked example (AC-5)":
  - Pools `weekly-all` (no `applies_to`) and `weekly-fable` (`applies_to: {families: [claude-fable]}`, 4 % < 10 % reserve).
  - A table of the applicable pools per candidate shows Opus eligible and Fable not (`below_reserve`, `claude-max:weekly-fable`).
  - The `/v1/routing` response is shown inline, and in full in `contracts/next/examples/api.routing-status.ac5.json`, which validates against `api-read.v1#/$defs/routing_status`; the config is `routing.ac5-claude-pools.json`.
- **AC-6:**
  - No Go code: `git ls-files '*.go'` is empty.
  - Commits `f0963dd` (contracts, config, DB, validator) and the docs commit are pushed to `origin main`.
  - Nothing outside the repo was changed. hostres, v1, the vault and agent-skills were only read. Scratch generators and the mutation test lived under `$TMPDIR`.

## Notes for Dima (also in the result's `questions`)
Open decisions are Q9–Q13 in `docs/open-questions.md`:
- Q9: scope of the `regexp` lint for dependencies.
- Q10: lease lost while running: stop and resume, or finish.
- Q11: Discord notifications and the wall budget in Ф3.
- Q12: rollback outcome `done` or `failed`.
- Q13: quota-aware routing in Ф3.

Ф3 grows to 7 runs (plan §9 says 5–6) because observability and session capture are Ф3 work now. The Ф3 tag moved for FR-25 (repo lease for the vault lane), FR-38 (wall budget), FR-68, FR-76 and FR-81 (global pause, notifications and alerts in Ф3). The step method asks for a spec-lite before code; this step writes no code, so the brief's AC-1–AC-6 serve as its acceptance criteria, as in steps 01–02.
