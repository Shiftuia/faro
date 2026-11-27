# Implementation status

As of 2026-11-27, main at `88399db`. Updated on every merge to main (AGENTS.md). Plan source: [phase-3-slice.md](phase-3-slice.md) (Ф3, 14 steps). Decisions: [decisions.md](decisions.md).

Design (Ф1, steps 01–07, 2026-11-26): **done**. That took 7 runs, 3 design reviews (0001–0003) and 1 diff verification (0004). The last design commit is `b082dae`.

## Ф3 steps

"Agent runs" counts the `plan/f3-NN*` briefs of a step plus its reviews. Steps start with a test-author run, which a separate implementation run then answers.

| step | name | state | merged commit | agent runs so far | reviews |
|---|---|---|---|---|---|
| 1 | `0001-module-contracts` | done | `9d2f5ef` (fast-forward) | 9: briefs 1a, 1a-2, 1b, 1c, 1d, 1e, 1f + 2 reviews | [0005](reviews/0005-f3-step1-code-review.md) (codex: fix needed), [0006](reviews/0006-f3-step1-fix-verification.md) (opus: fix needed; closed by 1f) |
| 2 | `0002-spikes` | not started | — | 0 | — |
| 3 | `0003-core-task` | in review | — (branch `f3-step3`, head `9d8dae8`) | 4: briefs 3a, 3b, 3d + amendment run 3c (commit `9b1c35e`, no brief file) | none yet |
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
- **Step 3 is in review** on `origin/f3-step3`, 6 commits ahead of main (base `a9fd006`):
  - acceptance 3a (`8970d1b`);
  - implementation 3b (`5b1b3ba`: `core/task`, `core/graph`, `worktype`, `gate.v1 answer.extend_budget_s`);
  - acceptance amendment 3c (`9b1c35e`);
  - lint 3d (`9d8dae8`: QF1001 re-enabled).

  No review file for it exists yet. Its decisions are D-090 and D-091, pending until merge.
- hostres prerequisites: H1 is done, and step 1 is pinned to hostres `9b0b43d`. H3 gates step 7, H4 gates step 8, and H5 gates steps 10 and 14. Their state is tracked in hostres, which is in its own `f2-step4` review.

## Next
1. Cross-family review of step 3 (D-054). Fix and verify, then merge `f3-step3` and update this page.
2. Step 2 (spikes) can run in parallel at any time; it needs nothing.
3. Step 4 (`0004-core-queue-ops`) follows step 3. It must decide where the cpu and memory numbers of the `agent` and `light` profiles come from, because `lease_request` cannot be built without them (step-3 report, question 2).
