# Implementation status

As of 2026-11-28, `main` is at `e22642b` (Ф3 steps 1, 3, and pre-step-4 hardening **H2 + H2e** landed and accepted); branch `f3-docs` consolidates documentation. Updated on every merge to `main` (`AGENTS.md`). Specification: [SPEC.md](SPEC.md). Architecture & step plan: [ARCHITECTURE.md](ARCHITECTURE.md) §8. Decisions: [decisions.md](decisions.md).

Design (Ф1, steps 01–07, 2026-11-26): **done** (7 runs, 3 design reviews, 1 diff verification; last design commit `b082dae`). Pre-step-4 hardening design (H1 + H1b + H1c, 2026-11-28, last design round under D-122) and implementation (H2 + H2e, `H2-AC-1`–`H2-AC-10`, `SQL-1`–`SQL-10`, reviews 0017 and 0018 accept): **done** (`e22642b`).

## Ф3 steps

"Agent runs" counts the step briefs plus reviews. Each implementation step starts with a separate acceptance-test run.

| Step | Name | State | Merged commit | Agent runs so far | Reviews |
|---|---|---|---|---|---|
| 1 | `0001-module-contracts` | done | `9d2f5ef` (ff) | 9 (1a, 1a-2, 1b, 1c, 1d, 1e, 1f + 2 reviews) | 0005 (codex: fix), 0006 (opus: fix; closed by 1f) |
| 2 | `0002-spikes` | not started | — | 0 | — |
| 3 | `0003-core-task` | done (+ 3i–3l, H2/H2e) | `e49c097` (3l), `e22642b` (H2e) | 12 (step 3) + 3i–3l + H1/H2/H2e | 0007–0015 (step 3 + 3i–3l), 0016 (H1), 0017 (H2: fix), 0018 (H2e: **accept**) |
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

Outside the 14 steps: the read-only HQ tasks panel (HQ repo, after step 12) and the 10 real research tasks (Ф3 exit gate, after step 14). Both are not started.

## Now
- **Step 6 (`0006-engine-intake`) landed on `main` (2026-11-29):** engine single-tx loop with per-decision clock samples, startup requeue, pending-only dispatch, unified write API + bearer auth, step-5 leftovers. Review 0027 + verification 0028: 5/6 closed, X-20 recorded; one leftover carried to Next item 1 (D-122).
- **Step 5 (`0005-store-config-roles`) landed on `main` (2026-11-28):** goose migrations, private sqlc bindings behind `CanonicalTS` wrappers, `ReadTx`, fail-closed config, startup integrity scan, git-pinned roles. Review 0024 + verification 0025: 7/8 closed; two leftovers carried to Next item 1 (D-122).
- **Step 4 (`0004-core-queue-ops`) landed on `main` (`292ca44`, 2026-11-28):** `core/queue.Evaluate` (pure evaluator), `core/ops.Apply`, `notify.For`, and the production UUIDv7 derived-ID source. Review 0021 and verification 0022 accepted it; X-19 is registered.
- **Hardening H2 + H2e landed on `main` (`e22642b`, 2026-11-28):** all 10 pre-step-4 acceptance criteria (`H2-AC-1`–`H2-AC-10`) and all 10 literal SQL/DDL fixes (`SQL-1`–`SQL-10`) are implemented and verified (`acceptance/h2/`, `acceptance/step1/`, `acceptance/step3/` all green; review 0018 accept). Review 0017 findings 1 (`TaskTotals` `LEFT JOIN` keeping `running_s` with 0 invocations), 2 (`buildAgentPermissions` failing closed on missing role), and 4 (`wireDiff` / unbacked length keyword guard) are closed; findings 3 and §4 #3 are tracked in [exotic-failures.md](exotic-failures.md) (`X-16`–`X-18`) and Next below.
- **Docs cleanup (`f3-docs`, 2026-11-28):** consolidated `SPEC.md`, `ARCHITECTURE.md`, `INVARIANTS.md`, compact `decisions.md`, `AGENTS.md`, and `docs/archive/`, with archive-reference and 4 KB size gates added to `make check`.
- `make check` takes ~15–20 s on a cold test cache (~5 s warm).
- `hostres` prerequisites: **H1** done (`contracts/hostres/PIN.json` at `9b0b43d`); **H3** gates step 7, **H4** gates step 8, and **H5** gates steps 10 and 14.

## Next
1. **Step-6 leftover, fix first in step 7 (tests by Codex, code by a different family):** a `stage_run.ended` report whose `Payload["result"]` is a typed `*contract.EventPayloadStageRunEndedResult` with invalid UTF-8 in `document_md` is rejected `schema_invalid` unlinked, leaving the run `running` and losing usage. Simplest fix: copy the typed result, clear the body before marshalling, reuse the `invalid_output` path; pin the typed wrapper in the existing regression (review 0028 rank 1, `engine/text.go:16`, `engine/submit.go:27`).
2. **Step 7 (`0007-leases`):** `sessions_file`, unbounded `reconcileIntent`, watcher, crash-final reset, SSE; cases `L-8`, `R-9`.
3. **Step 2 (`0002-spikes`)** can run in parallel at any time; needs nothing.
4. **Step 12 (`0012-read-api-cli`):** read `TaskTotals.running_s` once per task (every row carries the task-wide sum), and guard Go exact decimal `cost_usd` summation against huge scientific-notation exponent expansion (e.g. `1e999999999`, `X-18`) while preserving `all NULL → null` vs `"0"`.
