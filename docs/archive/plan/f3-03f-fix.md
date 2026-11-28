> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3f: implement the review 0007 principles (implementation run)

Work on branch `f3-step3` in this worktree. **Do not edit `acceptance/`.** Inputs:
- `docs/reviews/0007-f3-step3-code-review.md` (R3-1…R3-16);
- the acceptance amendment 3e, which you can see in `acceptance/step3/README.md` (the five new pinned principles) and in the REPORT amendment section, which lists the failing tests and the decisions.

**The orchestrator has accepted all defaults in the 3e REPORT**, including these:
- timestamp overflow returns a Go error with `task.Output{}`;
- reject reasons: `schema_invalid` for a gate answer, `invalid_transition` for a ref or route mismatch;
- a route is pinned for ladder retries and `resumed_from`;
- only `client_release` counts as faro's own release;
- the gate-kind table is generated from `x-faro-gate-kinds`, with no hand-written option literals in core;
- loader diagnostics are reported in `(instance path, keyword)` order.

## Deliver
Implement the five principles: everything core emits satisfies its contract; a run's identity is fixed once observed; intents and own actions settle; inputs are fully validated and outputs never alias them; spec is data. Generate the gate-kind table in `internal/contractgen`. Use one RFC 8785 number serializer for the worktype hash.

Add one row per R3-n to `plan/f3-03f-fix-log.md`. Add D-NNN entries to `docs/decisions.md` for each decision listed above, with status `pending implementation (on f3-step3)`. Run `go clean -testcache`, then `make check` three times in a row. Commit and push `f3-step3`.
