> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 06: cut first, then fix (design, no Go code)

**Inputs:**
- `docs/reviews/0003-gemini-review.md`, the third-family review by Gemini 4 Neon. It found 6 blockers again.
- The fixed hostres package: `~/dev/hostres` at step 06 (commits 962ec15, 48f7f75 and 9a66d09). Read `plan/06-fix-log.md`, `docs/client-integration.md` §0–§1 and `contracts/README.md`.

Dima's standing rule for this outcome: **cut scope, do not keep patching.** Cuts come first. Fixes are then applied to the smaller surface.

## 1. Cuts (binding; G-16 and G-17)
- **Delete all speculative future-phase machinery:**
  - `contracts/next/` (including `vocabulary.json`);
  - migrations `0002`–`0004`;
  - `db/queries/next/`;
  - `config/work-types/next/`;
  - the validator's phase-patch logic.

  Ф4–Ф6 stay as **prose and tables** in the ADRs (a "Later" section per ADR) and in `PROJECT_SPEC.md`, tagged by phase. Each later phase designs its own contracts and migration when it starts. `contracts/` and `0001_init.sql` cover Ф3 only.
- **Delete the `timers` table and `timer.fired`.** Deadlines live on their owners: `gates.deadline`, `switches.expires_at`, and `stage_runs.retry_after`. The writer scans the owners in seq order, and the backup and GC intervals come from config.
- **Defer to Ф4:** the `workspaces` table, `remove_workspace`, `task_comments` and the `report` work type. Ф3 GC cleans worktrees through `run_maintenance(gc)`.
- **`run-manifest.v1` embeds `stage-run.v1`** and adds only `faro_revision`, `written_at` and `cli_home`. It does not duplicate fields.
- **Cut anything else** that the Ф3 exit gate (10 real `research` tasks plus the read-only HQ panel) does not need. Prefer cutting API endpoints and events.

## 2. Fixes on the reduced surface
- **G-1 (blocker):** when `start_job` wins over `stop_job`, the outbox closes cleanly. `stop_job` in `starting` never leaves `stage_runs` metadata NULL.
- **G-2 (blocker):** cancel-by-request and reconciliation of an ended session work across more than 300 s of faro downtime before `stage_run.started`. Use the hostres 06 semantics: the `(instance_id, seq)` cursor, the 410 tombstone, the terminal lease view.
- **G-5 (blocker):** a `running` task in `retry_backoff` is visible in the API, and `task.cancelled` works on it. Non-interruptible waiting does not reuse `pending_intent`.
- **G-10 (faro side):** final usage comes from the hostres terminal lease view on every ending, through `stage_run.lease_observed`, with no race.
- **G-6 (faro side):** map hostres exit codes exactly from hostres `client-integration.md` §0. Exit 69 is not `lost`.
- **G-8:** `stage_run.admitted` does not need its own seq before it is inserted. Take the fencing token from the repo lease seq or from the writer's allocation inside the same transaction.
- **G-9:** `event.rejected` can record an unknown kind. A `temp_dir` created before `job.json` exists can be garbage-collected.
- **G-13 (faro side):** imported hostres alerts clear. The cursor is `(instance_id, seq)`, and a hostres restore triggers a resync.
- **G-14:** the pure core gets `vault.note_path` and `created` as inputs, not by computing them. Wait attribution has no hidden state. `InsightWaits` is correct.
- **G-15:** `job.v1` carries everything the runner needs. `config.applied` stores a hash plus a snapshot, with no duplicated lists.
- **G-7 (Ф4 deploy and self-deploy):** do not design it now. Record the two problems in the Ф4 "Later" prose so that Ф4 has to solve them.
- **G-17:** rewrite `docs/phase-3-slice.md`:
  - the hostres Ф2 step 1 (Go module plus `contractv1`) is a hard prerequisite of faro step 1;
  - config and role loading, and the write queries, sit in the steps that first need them;
  - the Claude rate-limit fixture is harvested from v1 logs under `~/dev/shuffler/data/logs`;
  - each step is sized to **one** agent run;
  - give the honest run count after the cuts.

## Rules
Same as before:
- no regex or `pattern`;
- UUIDv7 ids plus integer seq;
- no yield or borrow;
- deleting beats adding.

Fix log goes in `plan/06-fix-log.md`. Real decisions for Dima go in `docs/open-questions.md` with defaults. Mark the five faro 05 questions as decided there: Dima accepted all five defaults on 26.11.

## Acceptance
- **AC-1:** fix-log rows for G-1, G-2, G-5, G-6, G-7, G-8, G-9, G-10, G-13, G-14, G-15, G-16 and G-17.
- **AC-2:** the validator passes, including the two-way hostres pin, now re-pinned to hostres 9a66d09. There are zero `pattern`, `contracts/next` and `0002`+ migrations no longer exist, and `0001_init.sql` loads. Show all of this.
- **AC-3:** `plan/06-report.md` has before/after counts for tables, events, commands, contracts, contract lines, DDL lines, API endpoints and queries. **Every count goes down a lot.** Target: about 30 % fewer lines overall.
- **AC-4:** `docs/phase-3-slice.md` has one-run steps and an honest total.
- **AC-5:** committed and pushed, no Go code, nothing outside the repo changed.
