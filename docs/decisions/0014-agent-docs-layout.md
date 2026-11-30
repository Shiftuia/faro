# 0014 Agent-docs layout checked by doccheck

## Context
An archive, a 130-entry decision log, three overlapping design documents and step reports competed with the current spec in every search, and code comments cited section numbers that silently broke.

## Decision
Keep one desired-state `docs/SPEC.md` with stable ids, short ADRs for decisions that are in force and non-obvious, `docs/status.md` with only Next, Known defects and Not verified, and on-demand skills in `.agents/skills` (linked as `.claude/skills`). Git history is the archive (tag `docs-pre-migration`); working briefs live in untracked `plan/`. Code comments explain why. Allowed references are `INV-n`, `ADR NNNN` and `S-n`. `tools/doccheck` enforces the allowlist, budgets, references, ids, comment rules, invariant coverage and the symlink in `make check`.

## Consequences
New Markdown elsewhere fails the check. A document grows only by raising its budget in the same commit. Keep active ADRs only. Record replacements in new ADRs and delete superseded or rejected records. Git preserves the history.

## Status
Active
