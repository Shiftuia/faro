# 0014 Agent-docs layout checked by doccheck

## Context
An archive, a 130-entry decision log, three overlapping design documents and step reports competed with the current spec in every search, and code comments cited section numbers that silently broke.

## Decision
Keep one desired-state `docs/SPEC.md` with stable ids, short ADRs for decisions that are in force and non-obvious, `docs/status.md` with only Next, Known defects and Not verified, and on-demand skills in `.agents/skills` (linked as `.claude/skills`). Git history is the archive (tag `docs-pre-migration`); working briefs live in untracked `plan/`. Code comments carry only why and cite only `INV-n`, scenario ids, `X-n` or an ADR. `tools/doccheck` enforces the allowlist, budgets, references, ids, comment rules, invariant coverage and the symlink in `make check`.

## Consequences
New Markdown elsewhere fails the check. A document grows only by raising its budget in the same commit. A new decision is a new ADR; superseding one marks the old `Superseded by NNNN`.

## Status
Active
