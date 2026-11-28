> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/status.md.

# faro Ф3 step 3i-tests: acceptance amendment for review 0010 (test-author role)

Worktree: the current directory, branch `f3-step3-fix` off `main`. You are the **acceptance-test author**. Change only `acceptance/step3/`. Do not change implementation code. Gemini 4 Neon implements next and cannot see your reasoning, so the tests and `acceptance/step3/README.md` must state the rules.

Input: `docs/reviews/0010-f3-step3-postmerge-review.md` (your family's review: R5-1…R5-13). The orchestrator closes it with principles, not one-by-one patches. Pin each principle with the review's counterexamples plus boundary and negative cases (see D-096: an inconsistent variant for every builder, a null case for every nullable field, boundaries from the schema, an oracle derived from before-state and input, and no aliasing).

## Principles (add them to the README as pinned rules 6–10)
6. **Persistable output.** Everything core returns for persisting satisfies the same constraints the store and the contracts enforce. That covers the result body against its declared result contract (R5-1), terminal metadata uniqueness (R5-6), text that the store's CHECKs reject, e.g. NUL (R5-7), and length bounds counted the way the contract counts them, in characters, not bytes (R5-12). An input that would make the output unpersistable is rejected or takes `invalid_output`. Core never returns an output that the store cannot commit.
7. **Guards check identity, not presence.** A lease admits a delivery only for its own target repo (R5-2). A route-pinned retry with an unknown or null predecessor route fails closed instead of skipping the pin (R5-3). A run's hostres identity (lease and session) is fixed at first observation, and a different one is rejected (R5-4).
8. **Gate policy comes from the generated table only.** The agent default must be one of the offered options (R5-5). The decision gates use the generated default policy (R5-10). Duplicate JSON members are rejected at schema ingestion (R5-13), with a raw-JSON fixture.
9. **Order and time are exact.** A gate resume re-enqueues at its resume sequence (R5-8). Timestamp comparisons use the full precision the decoder accepts, or the decoder rejects precision beyond what core compares; pick one and pin it (R5-9). Typed in-process bodies are deep-copied (R5-11).
10. **Loaded spec obeys the shared key rule.** Every stage id, entry and edge endpoint in a work-type declaration satisfies the `common.v1` key rule, or the loader rejects it. Found by a second review on gpt-6.2-sol: renaming `execute` to `"ex ec"` in `research.json` is accepted today.

## Finish
`go clean -testcache`, then `make check`. The new tests must fail only where the implementation does not follow yet; list them in the REPORT amendment section. Commit with the message `acceptance(step3): 3i amendment for review 0010`. Do not push. Your final message lists the open questions with your defaults.

## Part 2: implementer run (Gemini 4 Neon). Codex: ignore this part.
If you are the agy/Gemini run, do only this part.
- Implement the principles 6–10 that the acceptance amendment above pins. Do not edit `acceptance/`.
- Follow D-107: odd inputs are rejected at the boundary by general validation, not with case-by-case recovery.
- Add one row per finding (R5-n of reviews 0010 and 0011) to `plan/f3-03i-fix-log.md`. Add any new exotic case to `docs/exotic-failures.md`.
- Run `go clean -testcache`, then `make check` three times in a row. Commit and push `f3-step3-fix`.
