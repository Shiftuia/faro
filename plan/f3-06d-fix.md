# faro step 6d: close review 0027. Round 2 of 2 (D-122); after this round we merge, or Dima decides.

Input: `docs/archive/reviews/0027-f3-06-review.md`. Use the simplest fix the review gives for each item.

Fix:
1. **Finding 1.** Sample `now` inside each write reservation. Never carry it across transactions. A competing `BEGIN IMMEDIATE` waits (busy timeout) or uses one serialized writer connection; it never stops `Run`.
2. **Finding 2.** A success report's `result.kind` must equal the stored command's maintenance kind; otherwise reject it.
3. **Finding 3.** `LastMaintenance` excludes inputs that have a derived rejection.
4. **Finding 4.** Validate the original typed strings, including invalid UTF-8, before the first marshal. Never accept text altered by marshalling.
5. **Finding 6.** Claim takes its own clock sample inside the claim transaction.
6. **D-122 simplification.** Pass `ids` directly and remove `task.IDFunc`.

Record, don't fix: finding 5 (serialized size over 1 MiB) goes to `docs/exotic-failures.md` as the next X id. It fails loudly and corrupts no data.

## Part 1: test author (Codex). Change only `acceptance/`.
- Pin findings 1–4 and 6 with real SQLite transactions. Finding 1 needs an intake committed between the sample and the claim, and a concurrent writer that must not stop `Run`.
- `git commit` will fail in your sandbox; leave the changes uncommitted.

## Part 2: implementer (Claude Sonnet). Do not edit `acceptance/`.
- Fix items 1–6.
- Add the X entry for finding 5.
- Do not use regex. Do not spawn other agents.
- Environment: `TMPDIR=/home/shiftuia/.hermes/cache/scratch GOFLAGS=-count=1`.
- Run `make check` three times, then commit and push `f3-step6`.
