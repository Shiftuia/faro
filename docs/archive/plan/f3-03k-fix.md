> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3k: close verification 0013 with generic rules only

Input: `docs/reviews/0013-f3-step3j-verify-sol.md`. Do not add case-by-case handling. Each finding is closed by one of these general rules (D-107):

1. **Validators accept exactly what the schema accepts.** A hand-written check may never be stricter or looser than the contract schema. Numbers are canonicalised at decode (`-0` becomes `0`). This closes the `cost_usd:-0` finding.
2. **A success is never recorded with a value it cannot represent.** If a delivery reference cannot be stored, the result is `invalid_output`, never `delivered` with `delivery_ref:null`. The schema bounds the path so that the `path@sha` join always fits (path ≤ 471 characters), and the acceptance fixture that expects the null outcome is changed accordingly.
3. **A loaded aggregate with a gap in its attempt sequence is corrupt.** Apply fails closed with an aggregate error and never searches further back for a predecessor. This closes the wrong-account retry.
4. **The agent-facing contract is generated from the same rule core enforces.** For `decision_auto_default`, the generated `result.*` contract states the fixed-`cancel` exception exactly as core does, and acceptance checks it through the contract, not with a core-only fixture. Realistic major.

Add the new exotic cases to `docs/exotic-failures.md`.

## Part 1: test author (Codex). Change only `acceptance/step3/`.
Pin rules 1–4. List the tests that fail against the current HEAD.

## Part 2: implementer (Gemini 4 Neon). Do not edit `acceptance/`.
Implement rules 1–4. Add fix-log rows. Run `go clean -testcache`, then `make check` three times. Commit and push.
