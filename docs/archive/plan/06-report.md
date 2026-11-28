> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 06 report: cut first, then fix review 0003

## What was done
- **Cuts first (G-16).** Deleted all speculative future-phase machinery: `contracts/next/` (with `vocabulary.json`), migrations `0002`–`0004`, `db/queries/next/`, `config/work-types/next/` and the validator's phase patching. Ф4–Ф6 now exist only as "Later" prose and tables in each ADR, in `work-types.md`, and as FR tags in `PROJECT_SPEC.md` (new NFR-23).
  - Removed the `timers` table and `timer.fired`. Deadlines live on their owners: `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after`, and `outbox.not_before` for GC and backup.
  - Deferred `workspaces`, `remove_workspace`, `task_comments` and `report` to Ф4.
  - `run-manifest.v1` now embeds `stage-run.v1` and adds only three fields.
  - Also cut what the exit gate does not need: drafts and edits, dependencies, gate reminders, `/v1/routing`, `/v1/gates`, the SSE stream, and five write endpoints.
  - Merged events with the same shape: `stage_run.ended`, `command.finished`, `gate.closed`, and `switch.set` (which now covers clear and expiry).
  - Folded `repo_leases`, `artifacts` and `task_repos` into columns, and folded five small schema files into the files that use them.
- **Fixes on the smaller surface.** All 13 rows are in `plan/06-fix-log.md`. G-7 is recorded as a Ф4 problem statement.
- **hostres re-pinned** at `9a66d09`: 21 vendored files, checked both ways against the hostres fixtures.
- **Ф3 slice rewritten (G-17):** 13 steps of one run each, with the hostres prerequisites explicit.

## Counts, before (step 05, `69c4b6a`) → after
Measured with the same script over the repo, excluding vendored hostres, `docs/reviews/` and `plan/`.

| count | before | after | change |
|---|---|---|---|
| tables, Ф3 (`0001`) | 16 | 10 | −38 % |
| tables, all migrations | 22 | 10 | −55 % |
| event kinds, Ф3 | 34 | 19 | −44 % |
| event kinds, all phases | 42 | 19 | −55 % |
| command kinds, Ф3 / all phases | 5 / 8 | 4 / 4 | −20 % / −50 % |
| contract files (live + next) | 21 + 12 = 33 | 15 | −55 % |
| contract lines (schemas, excl. examples) | 5,721 | 2,115 | −63 % |
| example lines | 2,768 | 1,850 | −33 % (73 files; invalid cases are merge-patch variants) |
| DDL lines (all migrations) | 1,301 | 284 | −78 % |
| API operations | 19 | 11 | −42 % |
| API lines (yaml + read + write) | 868 | 511 | −41 % |
| queries / query lines | 54 / 337 | 35 / 220 | −35 % / −35 % |
| work-type declarations / lines | 9 / 800 | 1 / 50 | −89 % / −94 % |
| validator lines | 881 | 654 | −26 % |
| docs lines (`docs/`, excl. reviews) | 1,058 | 931 | −12 % |
| **total design lines** | **13,216** | **6,338** | **−52 %** (target about −30 %) |

Ф3 commands fell least, by one: `start_job`, `stop_job`, `run_maintenance` and `send_notification` are each needed by the exit gate. Docs fell least of the line counts, because the Later sections, the 13-step slice and the R-1–R-8 scenarios are new text. ADR sizes: 0001 190 → 172, 0002 124 → 100, 0003 42 → 44, 0004 93 → 89 lines.

## Acceptance
- **AC-1:** `plan/06-fix-log.md` has one row each for G-1, G-2, G-5, G-6, G-7, G-8, G-9, G-10, G-13, G-14, G-15, G-16 (five cut rows) and G-17. It also has a row for the hostres-only findings G-3, G-4, G-11 and G-12, and one for the step-05 questions.
- **AC-2:** `python3 -I scripts/validate_contracts.py` ends with `ALL CHECKS PASSED`. Its output shows:
  - `15 schemas … regex keywords: 0; future-phase files: 0`. The check scans `contracts/` (vendored files included) and `config/`, and fails if `contracts/next`, `db/queries/next`, `config/work-types/next` or a migration other than `0001` exists.
  - `0001_init.sql: Up loads (sqlite 3.53.1); 10 tables …` and `0001 Down drops everything`.
  - `hostres pin: 21 vendored schemas equal /home/shiftuia/dev/hostres/contracts/v1 (pin 9a66d09)`.
  - `101 hostres fixtures strict against the pin; outbound 9 faro lease requests valid …; inbound 6 wait, 12 lease view (3 terminal with usage), 2 event projections`.
  - `ls contracts/next db/queries/next config/work-types/next` fails, and `db/migrations/` holds only `0001_init.sql`.
- **AC-3:** see the table above. Every count goes down, and total lines fall by 52 %.
- **AC-4:** `docs/phase-3-slice.md` lists 13 steps. Each has one spec-lite, its prerequisites, what it builds and its done-criteria. The honest total is 13 implementation runs plus 13 acceptance runs, the HQ panel run and the 10 real tasks, plus the hostres prerequisites.
- **AC-5:**
  - Commits `3727ead` (contracts, DB, validator) and the docs/plan commit, both pushed to `origin main`.
  - `git ls-files '*.go'` returns 0.
  - `~/dev/hostres` (at `9a66d09`, clean) and `~/dev/shuffler` (clean) were only read.
  - Scratch scripts (metrics, example generator) lived under `$TMPDIR`.

## Decisions taken here (defaults, in the result's `questions`)
- **Q15, extra cuts:** drafts, deps, gate reminders, SSE, `/v1/routing` and `/v1/gates` are cut, and three tables are folded into columns.
- **Q16:** Ф3 is 13 one-run steps, not 8.
- **Q17:** the wait split has three buckets computed from durable rows (`paused`, `retry_backoff`, `contention`). hostres keeps its own per-reason split.
- **GC and backup cadence:** `run_maintenance` carries `not_before`, and core/ops keeps one open row per kind. This replaces a scheduler decision kind, so no new event kind was needed.
- **G-14 reading:** "core gets `note_path` and `created` as inputs" is applied as follows. Core copies `task_seq`, `title` and `created` (the `task.submitted` ts) into the job. The worker builds the path from those and `notes_dir`, so core computes nothing that needs git or the clock.
- This step writes no code. As in steps 01–05, the brief's AC-1–AC-5 serve as its acceptance criteria, in place of a spec-lite.
