# Ф3 step 4e: close review 0021. Round 2 of 2 (D-122); after this, merge or Dima.

Input: `docs/archive/reviews/0021-f3-04-review.md`. Use the simplest fix it gives for each finding.

## Part 1: test author (Codex). Change only `acceptance/step4/`.
- **Finding 1:** a backoff retry with `RetryAfter` set and a nil `Route` must not fall back to ordinary routing. Pin that the predecessor's route is required, failing closed.
- **Finding 2:** ambiguous routing rows, such as `research/*/*` against `*/execute/*`, must fail closed per FR-31.
- **Finding 3:** pin the production derived-ID source. It is a UUIDv7 derived from the input timestamp, the input id and the cursor, as the architecture specifies, and the same input must give the same ids.
- **Finding 4:** a replacement switch whose timestamp is earlier than the switch's `created_at` is rejected.

## Part 2: implementer (Gemini 4 Neon). Do not edit `acceptance/`.
- Fix findings 1–4.
- For finding 5, sort the run ids before validating them.
- Add the `OpenGateDeadlines` projection gap (`g.kind, e.seq AS opened_seq`) to status Next for step 5.
- Run `make check` three times. Commit and push `f3-step4`.
