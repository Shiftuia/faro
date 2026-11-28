# faro: docs cleanup (documentation only)

Follow `plan/docs-cleanup-plan.md` exactly. The input is `plan/docs-inventory.md`, which covers faro and the hostres handoff. It was written before H2e merged, so check its status lines against the current main, where H2 is landed.

- Build `docs/SPEC.md` from PROJECT_SPEC, keeping the FR/NFR ids.
- Build `docs/ARCHITECTURE.md` from ADR-0001…0006 and the other current docs. Resolve every contradiction in inventory §3 as stated there, and move every nuance in §4 to its target home.
- Write `docs/INVARIANTS.md` from the §5 draft plus §6 and the hostres handoff. Keep it to one page.
- Compact `docs/decisions.md` per §2, and move the superseded decisions to `docs/archive/decisions-superseded.md`.
- Rewrite `AGENTS.md` from the §5 draft.
- Move the ADRs, reviews, old plans and reports to `docs/archive/` with `git mv`, adding the header line to each. Keep `plan/docs-cleanup-*` and `plan/docs-inventory.md`.
- Add the archive-reference and size check to `make check`.
- Fix every reference in code comments, tests and READMEs that points at a moved file.
- Run `make check` three times. Commit and push branch `f3-docs`.
