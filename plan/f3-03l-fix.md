# Ф3 step 3l: schemas carry every constraint core enforces

Input: `docs/reviews/0014-f3-step3k-verify-sol.md`.

1. **Rule 1, done generally (realistic major).** Every constraint that core enforces on agent-supplied values is also present in the JSON Schema the agent sees. The key rule for option ids is one example. Both are generated from the same source in `internal/contractgen`, so they cannot drift. A value the schema accepts is never rejected by core for a reason the schema could express. Add a generator test that fails on any core-only constraint in the enumerated agent-supplied fields.
2. **Register.** Add the 0014 exotic findings to `docs/exotic-failures.md` and do not fix them now (D-107):
   - wrong-account admission through a stale `resumed_from` with a contiguous sequence;
   - rule 4 parity in `agent_default:false` mode;
   - the invocation-conflict oracle gap.
3. **Not in this step.** The realistic `NextDeadline` sub-second issue in `db/queries/queue.sql` belongs to the store and engine (step 4). Add it to `docs/status.md` under Next for step 4. Do not fix it here.

## Part 1: test author (Codex). Change only `acceptance/step3/`.
Pin rule 1, including the shipped `continue research` case: either the schema rejects it, or core accepts it.

## Part 2: implementer (Gemini 4 Neon). Do not edit `acceptance/`.
Implement items 1–3. Add fix-log rows. Run `go clean -testcache`, then `make check` three times. Commit and push.
