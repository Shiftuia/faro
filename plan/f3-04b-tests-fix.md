# Ф3 step 4b: close test gate 0019 (Codex, test author). Change only `acceptance/step4/`.

Input: `docs/reviews/0019-f3-04a-test-gate.md`. Use the simplest fix it gives for each item.
1. **AC-5:** follow the accepted docs, D-123 and FR-26. A missing or disabled pinned account is refused at startup or config load. There is no `account_disabled` wait value. Remove the wait expectation and pin the refusal instead.
2. **Shrink the stub API** to what the behaviour needs: no map of all open maintenance commands in `ops.State`, and no over-wide `notify.For`. Follow the review.
3. **R-11:** add the matching-seq early-expiry case, the independent due-time guard.
4. **Scheduler determinism:** use fixtures with at least two eligible choices, so that arbitrary map order fails. Add a pre-deadline retry fixture where the account is free, so that ignoring `retry_after` fails.
5. **Uncovered step-4 behaviour:**
   - pause attribution on claims and admissions;
   - gates with no deadline or with a non-stopping default;
   - alert clearing;
   - the notification path.
   
   Add a test only where status Next item 3 or the scenarios assign the behaviour to step 4. Otherwise list it for its owning step.
6. **D-113 boundary tests:**
   - keep R-11 and R-8;
   - for `TestFR25RepoLease`, apply the first proposal as the review says;
   - the transaction-isolation probes (FR-34/26/23/76 and H6) move to step 6 as one parameterized probe. Write them into `acceptance/step4/README.md` as step-6 obligations.

Run `go clean -testcache` and `make check`. `git commit` will fail in your sandbox; leave the changes uncommitted.
