> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3j: close review 0012

Input: `docs/reviews/0012-f3-step3i-review.md`. It found 3 new majors, all tagged `exotic` but with silent effects, so D-107 says fix them. It also left partials R5-1, R5-3 and R5-4 with realistic residuals. Fix by principle, not per example.

1. **A bad part never destroys a good part.** When one component of an agent report is invalid (transcript, metadata field), only that component is discarded. Components that are valid on their own, above all invocation rows with their tokens and cost, are kept, and the run still settles as `protocol_error`.
2. **One boundary validator for every agent-supplied string**, delivery ref components included. NUL and control characters go to `invalid_output` before any success is recorded. A success never carries `delivery_ref:null` when its components were present.
3. **A timed default stops; it never resumes.** The generator rejects a gate whose timeout default lacks the `cancel` effect or needs a human-supplied value.
4. Close the realistic residuals of R5-1, R5-3 and R5-4 exactly as 0012 describes them.
5. **Oracles assert per field.** One malformed field must not skip the comparison of the others. Separate the invocation and transcript assertions. Exercise the relative-path fixture against the migration.

## Part 1: test author (Codex). Change only `acceptance/step3/`.
Pin 1–5. List the tests that must fail against `94c7354`.

## Part 2: implementer (Gemini 4 Neon). Do not edit `acceptance/`.
Implement 1–5. Add one row per 0012 finding to `plan/f3-03i-fix-log.md`, and new exotic rows to `docs/exotic-failures.md`. Run `go clean -testcache`, then `make check` three times. Commit and push.
