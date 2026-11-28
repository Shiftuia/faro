> Historical, not authoritative. Step-4 round-2 verification by Codex gpt-6.2-sol (sasha), 28.11: accept.

**Round 2 of 2 · `1430326` (`f3-step4`)** closes findings 1–5. I found no new realistic blocker, major defect, or silent corruption in step 4.

1. **Closed — Retry route.** A waiting `execute` run with `RetryAfter` and a nil route fails validation before ordinary routing, both before and at the deadline. The snapshot builder still owns loading the predecessor route for backoffs and session resumes. [Validation](core/queue/evaluate.go:325) · [Snapshot contract](acceptance/step4/README.md:115)
2. **Closed — Ambiguous routing.** A tie at the highest specificity returns an error in either row order. A unique stronger match wins. Config-load rejection is recorded for step 5. [Matcher](core/queue/routing.go:36) · [Step 5](docs/status.md:39)
3. **Closed — Derived IDs.** `engine.NewDerivedIDs` encodes the input timestamp in Unix milliseconds and fills the UUIDv7 random fields with the first 74 SHA-256 bits from the input UUID and one-based cursor. An independent calculation matched all nine acceptance vectors. Step 6 owns sharing the cursor between Apply and `notify.For`. [Implementation](engine/derived_ids.go:25) · [Vectors](acceptance/step4/derived_ids_test.go:13)
4. **Closed — Backdated replacement.** `ops.Apply` emits `event.rejected(invalid_transition)` before changing switch history. A replacement at the same timestamp remains valid. [Guard](core/ops/ops.go:131)
5. **Closed — Replay diagnostics.** Run IDs are sorted before field validation, so the first malformed run reported is stable. [Validation order](core/queue/evaluate.go:277)

**Remaining risks, ranked**

1. **Realistic integration gap · step 5.** `OpenGateDeadlines` still returns four columns. The planned fix is recorded in `Next`: add `g.kind, e.seq AS opened_seq` to the existing projection. [Query](db/queries/queue.sql:26) · [Step 5](docs/status.md:39)
2. **Exotic · non-blocking.** If an operator sets an already-due expiry and the clock then rolls back between `expires_at` and `created_at`, the queue proposes an expiry that Apply rejects. A drain pass holding `now` fixed could keep selecting it. Use `max(expires_at, created_at)` for both expiry selection and `NextDeadline`. [Selection](core/queue/evaluate.go:683) · [Apply guard](core/ops/ops.go:131) · [Wake query](db/queries/queue.sql:33)

`git diff --check c9ce4cd..HEAD` passed. Verification used source inspection, independent UUID calculations, and in-memory SQLite. The Go suite and the plan’s three `make check` runs remain unverified in this read-only review.

accept