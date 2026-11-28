> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 07: close the step-06 verification findings (last design step, no Go code)

Inputs:
- `docs/reviews/0004-step06-diff-verification.md`;
- the fixed hostres at `a7876d2` (step 07). Read its `plan/07-fix-log.md`, `docs/client-integration.md` §0–§1 and `docs/acceptance-scenarios.md` S-8 and S-11…S-16. Re-vendor the pin to `a7876d2`.

**This is the last design step. No review round follows.** Every finding becomes a fix **and** a step-by-step acceptance scenario in `docs/acceptance-scenarios.md`. From here on these are verified by fault-injection tests, not by further paper review.

## faro findings
- **V-3 (blocker):** stop learns the lease id too late. Resolve L and attach it durably before reporting `started`, or add an idempotent writer operation that binds the lease independently of `started`.
- **V-4 (faro side):** after a lost submit reply and an expired session, use the new hostres lookup by `(session_id, request_id)`. Keep the retiring secret until every durable submit intent is resolved. The terminal waits and usage are not lost.
- **V-5 (blocker):** when hostres history is lost, a restore invalidates lease revisions. Re-read the affected leases unconditionally, set a new revision baseline and a new dedupe namespace, then resume.
- **V-6:** `NextDeadline` selects the earliest **future** wake-up after processing due work with the same `now`. The original retry timestamp is kept for attribution.
- **V-7:** a switch expiry names its predecessor (the row seq). It applies only while that row is still active and due.
- **V-9:** the deliver job carries the validated research result from the retained stage row. It does not read `source_run_dir/result.json`. Alternatively, GC keeps that file while a delivery can still need it. Pick one and justify it.
- **V-10 (blocker):** a stale dispatch selection must not start cancelled work. Either cancel a pending start in the same writer transaction as the cancel, or make the claim re-check run state and the absence of a stop atomically.
- **V-11 (blocker):** a recorded cancel cause takes precedence at the task boundary. Store the actual run result, cancel the task, and emit no successor and no retry. L-3 asserts the task outcome.
- **V-14:** persist the first resolved vault path and the push intent for the logical delivery, and pass them to every retry.
- **V-15 and V-16:** reorder and re-size `docs/phase-3-slice.md`:
  - gate each faro step on the exact hostres Ф2 step that delivers what it needs (see hostres S-16 and its implementation order: `hostres exec` is now in hostres step 4);
  - role-manifest validation and commit resolution go to faro step 5;
  - each complete scenario is owned by the step that delivers its last piece, and earlier steps claim only their component boundary;
  - the integrated rerun of all scenarios is the last step;
  - split step 9 (runner and capture vs. permissions and real-process verification) if it is more than one run.

  Give the honest total.
- **V-2 consumer side:** a hostres transition event is only a trigger. faro GETs the lease view to update its projection.

## Rules
- Same as before: no regex or `pattern`; UUIDv7 ids plus seq; no yield or borrow; deleting beats adding.
- ADR sizes stay within +10 %.
- Fix log goes in `plan/07-fix-log.md`, one row per V-n with its scenario id.
- Real decisions for Dima go in `docs/open-questions.md`, each with a default.

## Acceptance
- **AC-1:** there are fix-log rows for V-2 (consumer), V-3, V-4, V-5, V-6, V-7, V-9, V-10, V-11, V-14, V-15 and V-16, each with a scenario id.
- **AC-2:** the validator passes with the two-way pin at hostres `a7876d2`, there are zero `pattern`, and `0001_init.sql` loads. Show the output.
- **AC-3:** `docs/phase-3-slice.md` is re-ordered, with the honest total and per-step hostres prerequisites.
- **AC-4:** committed and pushed, no Go code, and nothing outside the repo changed.
