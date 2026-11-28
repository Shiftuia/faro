> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# Ф3 step 3e: acceptance amendment from review 0007 (test author run)

Change only `acceptance/` (step 3) on branch `f3-step3`. Input: `docs/reviews/0007-f3-step3-code-review.md`, which lists 15 majors. Several of them exist because the tests pin the wrong thing. Do not patch the findings one at a time. Pin these **five principles** as numbered README rules, then add tests for them. The cited findings are examples of each principle, not the full list.

1. **Everything core emits satisfies its contract** (R3-4, R3-9, R3-10, R3-14, R3-5).
   - Every record core produces is checked against its schema's constraints before `Apply` accepts the input: runs, gates, `start_job`/`stop_job` commands, deadlines.
   - If the check fails, the input is either rejected or routed to the defined failure path, never accepted half-way.
   - Typed results must match the stage's declared output contract and the routing key.
   - Timestamp arithmetic is checked and fails closed outside the contract range.
   - A gate answer must pair each option with its value as `x-faro-gate-kinds` requires.
   - A `limit` failure without `resets_at` counts as a protocol failure.
   - Add boundary tests (200/201 characters, MaxInt64 seconds) and deliberately mismatched builders.
2. **A run's identity is fixed once observed** (R3-1, R3-2, R3-6).
   - A vault deliver needs its repo lease, and the fenced admit is pinned.
   - Once a lease ref has been observed or started, a different ref or a null is rejected.
   - A retry keeps its predecessor's route (cli, model, effort, account) as ADR-0001 §6 says; admission with a different route is rejected.
   - Fix `table_test.go:238`.
3. **Intents and own actions settle** (R3-3, R3-7).
   - A consumed `pending_intent` is cleared. Remove the exemption at `oracle_test.go:235`.
   - faro's own `released(client_release)` before `ended` settles the projection without issuing `stop_job`, while a genuine expiry still issues one.
   - The README "neither queued nor granted" rule must be amended to match ADR-0001 §9 and `event.v1`.
4. **Inputs are fully validated and outputs never alias them** (R3-8, R3-12).
   - Nested enums in stored state are validated: `failure_class`, gate option effects, tier.
   - Mutating any returned value *after* `Apply` changes neither input. This needs a deep-copy test that covers nullable usage counters.
   - An error returns exactly `task.Output{}`.
5. **Spec is data, and the oracle derives its expectations** (R3-11, R3-13, R3-15, R3-16).
   - Gate option effects, defaults and actors come from `x-faro-gate-kinds`. The loader rejects a gate edge whose source outcome does not provide the context its gate kind needs.
   - The worktype content hash is RFC 8785 JCS, with a known-answer test where `1000000` and `1000000.0` give the same digest.
   - The lease oracle computes the expected settle result from the before-state and the input, then compares the full view and the generation.
   - Loader diagnostics come out in a stable `(instance path, keyword)` order.

Write up README and REPORT: list which tests fail until the implementation follows, and give your questions with defaults. Then run `go clean -testcache` and `make check`, commit, and push `f3-step3`.
