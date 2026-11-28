> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3–§6 and docs/status.md.

# Ф3 H2e: close review 0017. Round 2 of 2 (D-122); after this, merge or Dima.

Input: `docs/reviews/0017-f3-h2-review.md`. Use the simplest fix given there for each item.

## Part 1: test author (Codex). Change only `acceptance/`.
- **Finding 1:** pin `TaskTotals` for a task whose stage run has `running_s > 0` and zero invocations.
- **Finding 2:** pin that a role missing from `Config.Roles` fails closed. Job assembly returns an error; it never returns unclamped permissions.
- **Finding 3:** pin that an unknown `account_id` is an assembly error, but only if no step-3 test or `config.example.json` depends on the permissive behaviour. Otherwise skip it and say so.
- **Finding 4:** tighten `wireDiff` so that a dropped `minLength`/`maxLength` is allowed only on fields with a `BoundRef` in `researchAgentFieldConstraints`.

## Part 2: implementer (Gemini 4 Neon). Do not edit `acceptance/`.
- Fix findings 1–3 exactly as the review proposes.
- Record the exotic items in finding 3 (the blind spots of the DDL CHECK and the scientific-notation sum) in `docs/exotic-failures.md`. The step-12 decimal-adder guard goes to status Next.
- Run `make check` three times. Commit and push `f3-hardening`.
