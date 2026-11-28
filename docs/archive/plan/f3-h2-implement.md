> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3–§6 and docs/status.md.

# Ф3 hardening H2: implement the settled fixes (code)

Scope: ADR-0006's H2 acceptance cases as they stand after H1c, plus the step-3 carry-overs in status Next. The authority is D-122: the simplest fix first, and no new mechanism beyond what ADR-0006 specifies.

## Part 1: test author (Codex). Change only `acceptance/`.
- Add `acceptance/h2/`. Pin every H2 acceptance case with one test per case, and name each test after its case.
- Cover the literal SQL defects in `db/queries/queue.sql` with a reproduction each (OpenLeases `unknown`, SettleLease 0 rows, the text-timestamp comparisons in all listed queries).
- Cover the step-3 carry-overs: option-id uniqueness, default membership, and the length bounds as schema keywords.
- Keep the existing step 1 and step 3 tests green. Do not change them.
- Run `go clean -testcache` and `make check`. List the tests that fail against HEAD, which is expected.

## Part 2: implementer (Gemini 4 Neon). Do not edit `acceptance/`.
- Implement the cases. If a test looks wrong, stop and ask; do not edit it.
- Run `go clean -testcache` and `make check` three times. Commit and push `f3-hardening`.
