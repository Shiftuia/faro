# faro docs cleanup: fix round (round 2 of 2)

Input: `docs/archive/reviews/docs-cleanup-verify.md`. Fix every listed gap in the current docs. Read the originals with `git show 0a8158f:<path>`.
- Restore the lost case ids: `D-1`…`D-3`, `G-13`, and the `V-15`/`V-16` aliases. Restore the `G-2b` crash variant and the `L-8` failed-GET variant.
- Close inventory §4 rows 266, 269, 280–281, 284 and 286 as the review states.
- Fix the clauses of D-101, D-108, D-110/SPEC retry pinning, D-112 (roles, including the fallback) and D-097 (which levels need the gate).
- Fix the G-3e versus FR-102 attempt count. Add the at-least-once exception for Discord to NFR-11 and INVARIANTS.
- Keep INVARIANTS.md and AGENTS.md under 4096 bytes.

Run `make check`. Commit and push `f3-docs`.
