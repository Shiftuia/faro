# faro step 7d: close review 0030. Round 2 of 2 (D-122); after this round we merge, or Dima decides.

Input: `docs/archive/reviews/0030-f3-07-review.md`. For each finding, use the simplest fix the review gives.
1. Write `lease.json` from the accepted granted view, after the identity and generation check. Also apply the extra `releaseEnded` fix: release the exact verified (session, lease) pair.
2. At recovery handoff, accept only a grant from the current session and current history. Check run eligibility after the alert is cleared.
3. After a release `404`, re-enter reconciliation instead of reporting `absent`.
4. A rescan stays pending until every required read or release has a confirmed disposition. An alert write is not a disposition.
5. Keep the original intent, or persist the rejected view, until the rejection is durably recorded with the run outcome. Absence and tombstone decisions require the expected HTTP status and a decoded error body.
6. Feed watcher failure and recovery into the existing per-run wait and outage-alert handling.
7. SSE: compare against the sequence the subscriber observed. This is a one-line SQL predicate.

Also review the D-129 defaults from 7c. Change them only if a fix above requires it.

If findings 2–5 turn out to share one missing rule, state the rule once in `docs/decisions.md` as the next D id. An example is "recovery decides only from current-generation confirmed reads". Then apply that single rule; do not patch each case separately.

## Part 1: test author (Codex). Change only `acceptance/`.
Pin every interleaving the review describes, holding the replies across the reset or rotation. Pin finding 1 as queued → granted, with the slice present. `git commit` will fail in your sandbox; leave the changes uncommitted.

## Part 2: implementer (Claude Sonnet). Do not edit `acceptance/`.
Fix items 1–7. Do not use regex, and do not spawn other agents. Use `TMPDIR=/home/shiftuia/.hermes/cache/scratch GOFLAGS=-count=1`. Run `make check` three times, then commit and push `f3-step7`.
