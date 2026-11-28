# Cross-family test gate for faro step 6 (D-096). Read-only.

Do not modify, commit or push anything. Your final message is the review.

The Codex-authored tests are in `acceptance/step6/`, and their brief is `plan/f3-06a-acceptance.md`. Specs are the same as in that brief.

## Answer
1. Missing step-6 behaviour.
2. Tests that contradict the specs, or that force more API or mechanism than needed (D-122).
3. False passes: tests that can pass with a wrong implementation.
4. Whether each transaction probe really forces the interleaving with real transactions.
5. Whether the stub API is the simplest one that fits.

Rank the findings and give the simplest fix for each. End with "accept" or "fix step needed".
