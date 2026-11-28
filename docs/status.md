# Implementation status

As of 2026-11-27, main at the step 3 merge. Updated on every merge to main (AGENTS.md). Plan source: [phase-3-slice.md](phase-3-slice.md) (Ф3, 14 steps). Decisions: [decisions.md](decisions.md).

Design (Ф1, steps 01–07, 2026-11-26): **done**. That took 7 runs, 3 design reviews (0001–0003) and 1 diff verification (0004). The last design commit is `b082dae`.

## Ф3 steps

"Agent runs" counts the `plan/f3-NN*` briefs of a step plus its reviews. Steps start with a test-author run, which a separate implementation run then answers.

| step | name | state | merged commit | agent runs so far | reviews |
|---|---|---|---|---|---|
| 1 | `0001-module-contracts` | done | `9d2f5ef` (fast-forward) | 9: briefs 1a, 1a-2, 1b, 1c, 1d, 1e, 1f + 2 reviews | [0005](reviews/0005-f3-step1-code-review.md) (codex: fix needed), [0006](reviews/0006-f3-step1-fix-verification.md) (opus: fix needed; closed by 1f) |
| 2 | `0002-spikes` | not started | — | 0 | — |
| 3 | `0003-core-task` | done | merge of `f3-step3` (27.11) | 12: briefs 3a, 3b, 3c, 3d, 3e, 3f, 3g, 3h + 3 reviews | [0007](reviews/0007-f3-step3-code-review.md) (codex: 0/15/1, fix needed), [0008](reviews/0008-f3-step3-fix-verification.md) (opus: 1 major), [0009](reviews/0009-f3-step3h-verification.md) (opus: accept) |
| 4 | `0004-core-queue-ops` | not started | — | 0 | — |
| 5 | `0005-store-config-roles` | not started | — | 0 | — |
| 6 | `0006-engine-intake` | not started | — | 0 | — |
| 7 | `0007-leases` | not started | — | 0 | — |
| 8 | `0008-worker` | not started | — | 0 | — |
| 9 | `0009-claude-runner` | not started | — | 0 | — |
| 10 | `0010-permissions-realproc` | not started | — | 0 | — |
| 11 | `0011-vault` | not started | — | 0 | — |
| 12 | `0012-read-api-cli` | not started | — | 0 | — |
| 13 | `0013-ops` | not started | — | 0 | — |
| 14 | `0014-killmatrix` | not started | — | 0 | — |

Outside the 14 steps: the HQ read-only tasks panel (HQ repo, after step 12) and the 10 real research tasks (the Ф3 exit, after step 14). Both are not started.

## Now
- **Step 3 reopened (27.11):** the Codex post-merge review [0010](reviews/0010-f3-step3-postmerge-review.md) found 9 majors and 4 minors, after two Opus verifications had accepted the step. A fix step `3i` comes on branch `f3-step3-fix` before step 4 starts.
- **Step 3 merged** on 27.11. It brought `core/task`, `core/graph`, `worktype`, the generated gate-kind table and the five principles of review 0007. Its decisions are D-098…D-105, now active.
- `make check` takes 12–15 s on a cold cache (3/3 green before the merge).
- hostres prerequisites: H1 is done, and step 1 is pinned to hostres `9b0b43d`. H3 gates step 7, H4 gates step 8, and H5 gates steps 10 and 14. hostres tracks their state in its own `f2-step4` review.

## Next
0. Carry-overs from verification 0015 (accepted at merge by Dima, 28.11, under D-112): move option-id uniqueness and default membership into the agent-constraint table; express the three length bounds as schema keywords in the full `contracts/result.research.v1.json`; register the 0015 exotic (a stored `continue research` result under a non-shipped graph).
1. Carry-overs from review 0009 go into the next step that touches contracts (step 4):
   - lower `maximum` to 9007199254740991 in `work-type.v1` `version` and in `common.v1` `work_type_ref.version`, add the matching db CHECK and an invalid example;
   - nits N1–N4;
   - make the failure-gate labels in the contract examples match the table.
2. Step 2 (spikes) can run in parallel at any time; it needs nothing.
3. Step 4 (`0004-core-queue-ops`) follows step 3. It must decide where the cpu and memory numbers of the `agent` and `light` profiles come from, because `lease_request` cannot be built without them (step-3 report, question 2).
4. Store and engine carry-over (review 0012 R5-9, review 0014, step 4/5): fix the realistic `NextDeadline` sub-second comparison bug in `db/queries/queue.sql:33-43` — plain text `>` on mixed-precision RFC 3339 timestamps returns `NULL` for a retry 1 ns after a whole-second `now` (because `'.' < 'Z'` in ASCII).
