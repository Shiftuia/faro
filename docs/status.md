# Implementation status

As of 2026-11-29, `main` is at `74b7cae` (Ф3 steps 1, 3–6 and pre-step-4 hardening **H2 + H2e** landed). Updated on every merge to `main` (`AGENTS.md`). Specification: [SPEC.md](SPEC.md). Architecture & step plan: [ARCHITECTURE.md](ARCHITECTURE.md) §8. Decisions: [decisions.md](decisions.md).

Design (Ф1, steps 01–07, 2026-11-26): **done** (7 runs, 3 design reviews, 1 diff verification; last design commit `b082dae`). Pre-step-4 hardening design (H1 + H1b + H1c, 2026-11-28, last design round under D-122) and implementation (H2 + H2e, `H2-AC-1`–`H2-AC-10`, `SQL-1`–`SQL-10`, reviews 0017 and 0018 accept): **done** (`e22642b`).

## Ф3 steps

"Agent runs" counts the step briefs plus reviews. Each implementation step starts with a separate acceptance-test run.

| Step | Name | State | Merged commit | Agent runs so far | Reviews |
|---|---|---|---|---|---|
| 1 | `0001-module-contracts` | done | `9d2f5ef` (ff) | 9 (1a, 1a-2, 1b, 1c, 1d, 1e, 1f + 2 reviews) | 0005 (codex: fix), 0006 (opus: fix; closed by 1f) |
| 2 | `0002-spikes` | not started | — | 0 | — |
| 3 | `0003-core-task` | done (+ 3i–3l, H2/H2e) | `e49c097` (3l), `e22642b` (H2e) | 12 (step 3) + 3i–3l + H1/H2/H2e | 0007–0015 (step 3 + 3i–3l), 0016 (H1), 0017 (H2: fix), 0018 (H2e: **accept**) |
| 4 | `0004-core-queue-ops` | done | `292ca44` | 9 (4a–4e + 4 reviews) | 0019, 0020 (test gates), 0021 (fix), 0022 (**accept**) |
| 5 | `0005-store-config-roles` | done | `6d98172` | 7 (5a–5d + 3 reviews) | 0023 (test gate), 0024 (fix), 0025 (7/8; rest closed in step 6) |
| 6 | `0006-engine-intake` | done (open: K-1) | `74b7cae` | 7 (6a–6d + 3 reviews) | 0026 (test gate), 0027 (fix), 0028 (5/6) |
| 7 | `0007-leases` | in progress on `f3-step7` (not merged) | — | — | — |
| 8 | `0008-worker` | not started | — | 0 | — |
| 9 | `0009-claude-runner` | not started | — | 0 | — |
| 10 | `0010-permissions-realproc` | not started | — | 0 | — |
| 11 | `0011-vault` | not started | — | 0 | — |
| 12 | `0012-read-api-cli` | not started | — | 0 | — |
| 13 | `0013-ops` | not started | — | 0 | — |
| 14 | `0014-killmatrix` | not started | — | 0 | — |

Outside the 14 steps: the read-only HQ tasks panel (HQ repo, after step 12) and the 10 real research tasks (Ф3 exit gate, after step 14). Both are not started.

## Now
- **Step 7 (`0007-leases`) landed on `main` (2026-11-29):** leases component; hostres history rollback = every lease lost (D-132), fresh-DB-only until Ф5 with schema fingerprint guard (D-133), per-history request admission, per-run serialized handoff. Reviews 0030-0033; leftovers in Next 1.
- **K-6 closed (`f3-k6`, 2026-11-29):** a `limit` failure reclassified as `protocol_error` drops the worker's signature from the run and its failure gate, as the metadata `protocol_error` path does; `stage-run.v1` describes when `failure_signature` is null (spec `specs/0006l-k6-limit-signature.md`, tests in `acceptance/step3/`). Reviewed by Opus (same family, Dima's one-time allowance).
- **hostres re-pinned to `v0.6.0` = `397845d` (`f3-repin`, 2026-11-29, D-130):** 11 schemas re-vendored, `go.mod` on the tag, generated code unchanged; `make check` drift check passes against the hostres checkout. `f3-step7` must rebase onto this before merge.
- **Minor defects K-3, K-4, K-5, K-7, K-8, K-9 closed (`f3-kfix`, 2026-11-29):** spec `specs/0006k-minor-defects.md` (AC-1–AC-7), tests `acceptance/kfix/` (separate author). Review by another Anthropic model (Opus), not cross-family: Dima allowed this once, for this run only. Its two findings (staging, a latent rewrap panic) are fixed. `scripts/check.sh` now runs on macOS bash 3.2 and prints hostres drift.
- **Step 6 (`0006-engine-intake`) landed on `main` (2026-11-29):** engine single-tx loop with per-decision clock samples, startup requeue, pending-only dispatch, unified write API + bearer auth, step-5 leftovers. Review 0027 + verification 0028: 5/6 closed, X-20 recorded; one finding left open as K-1 (D-122).
- **Step 5 (`0005-store-config-roles`) landed on `main` (2026-11-28):** goose migrations, private sqlc bindings behind `CanonicalTS` wrappers, `ReadTx`, fail-closed config, startup integrity scan, git-pinned roles. Review 0024 + verification 0025: 7/8 closed; two findings carried over (D-122), both closed in step 6.
- **Step 4 (`0004-core-queue-ops`) landed on `main` (`292ca44`, 2026-11-28):** `core/queue.Evaluate` (pure evaluator), `core/ops.Apply`, `notify.For`, and the production UUIDv7 derived-ID source. Review 0021 and verification 0022 accepted it; X-19 is registered.
- **Hardening H2 + H2e landed on `main` (`e22642b`, 2026-11-28):** all 10 pre-step-4 acceptance criteria (`H2-AC-1`–`H2-AC-10`) and all 10 literal SQL/DDL fixes (`SQL-1`–`SQL-10`) are implemented and verified (`acceptance/h2/`, `acceptance/step1/`, `acceptance/step3/` all green; review 0018 accept). Review 0017 findings 1 (`TaskTotals` `LEFT JOIN` keeping `running_s` with 0 invocations), 2 (`buildAgentPermissions` failing closed on missing role), and 4 (`wireDiff` / unbacked length keyword guard) are closed; findings 3 and §4 #3 are tracked in the exotic registry (`X-16`–`X-18`), and the step 12 guard is in Next.
- **Docs cleanup (`f3-docs`, 2026-11-28):** consolidated `SPEC.md`, `ARCHITECTURE.md`, `INVARIANTS.md`, compact `decisions.md`, `AGENTS.md`, and a separate history archive, with archive-reference and 4 KB size gates added to `make check`.
- `make check` takes ~15–20 s on a cold test cache (~5 s warm).
- `hostres` prerequisites: **H1** done (`contracts/hostres/PIN.json` at `v0.6.0` = `397845d`, D-130); **H3** gates step 7, **H4** gates step 8, and **H5** gates steps 10 and 14.

## Next
1. **Step 8 (`0008-worker`)**, first item: close the review 0033 leftovers. Tests by Codex, code by a different family.
   - (a) Abandoned credentials can still be sent after a reset in the HTTP/1 window between `GotConn` and the write (`leases/sessions.go:104`). Fix: close admission, cancel and drain the admitted sends, then commit the reset. Test with a real transport paused at `httptrace.GotConn`.
   - (b) An equal-revision reply carrying a conflicting state from a different broker instance is dropped as a duplicate, so the run sticks in `starting` (`leases/watch.go:83`, `engine/hostres.go:192`). Fix: check the instance before deduplication and take the D-132 path.

   Both need a hostres restore while faro runs. Until fixed, (a) can leak one lease until the old session's TTL expires.
2. **Step 2 (`0002-spikes`)** can run in parallel at any time; needs nothing.
3. **Step 12 (`0012-read-api-cli`):** read `TaskTotals.running_s` once per task, and guard exact decimal `cost_usd` summation against huge scientific notation.
4. **Docs layout migration** (same as hostres): runs right after step 7 merges, before step 8.

## Known defects
Accepted and not yet fixed. Lines refer to `main` at `74b7cae`. A fix that changes `acceptance/` needs a separate acceptance run. Rare failures registered as exotic are listed only in [exotic-failures.md](exotic-failures.md).

- **K-1 · major** — A `stage_run.ended` report carrying a typed `*contract.EventPayloadStageRunEndedResult` with invalid UTF-8 in `document_md` is rejected as `schema_invalid` without a link to the run, which stays `running` with its command dispatched and its usage lost. `engine/text.go:20`, `engine/submit.go:31`. **Fix:** copy the typed result, clear the copy's body before marshalling, reuse the `invalid_output` path, and pin the typed wrapper next to `TestSubmitValidatesOriginalResultText`. Unmerged `f3-step7` changes this code. Source: review 0028 rank 1 (review 0027 finding 4).
- **K-2 · minor** — Nothing creates the first scheduled `run_maintenance` command, and `core/ops` only queues a successor after one finishes, so scheduled GC and backups never start. `engine/engine.go:51`, `core/ops/ops.go:309`. **Fix:** in the transaction that applies config, queue one scheduled command for each kind absent from `OpenMaintenance`, caused by that `config.applied` event. Source: review 0026 (unrated note); left out of scope by `specs/0006-engine-intake.md` (owner unassigned).

## Not verified
Today `make check` exercises runtime behaviour only against temporary SQLite databases and Git repositories, injected clocks and hand-built reports. No test has the `realproc` build tag, and `go list` shows no daemon or CLI program (the only `main` package is the code generator). Scenario IDs are defined in [SPEC.md](SPEC.md); step ownership in [ARCHITECTURE.md](ARCHITECTURE.md) §8.

| Behaviour | What proves it | Owner |
|---|---|---|
| Daemon wiring: process lock, startup order, applying config (`config.applied`), listeners, Unix-socket peer auth | Start the daemon with a real config; an authenticated `POST /v1/tasks` on its listener reaches admission | **unassigned** (out of scope in spec 0006; no ARCHITECTURE §8 row names it) |
| Real host config and agent-skills repository (tests use temporary fixtures) | Daemon start loads the real TOML and the pinned role commit | load: **unassigned**; skill availability: steps 8–9 |
| Restart and `kill -9` recovery (startup requeue and stale-report fencing run only in-process, `acceptance/step6/`) | `G-1a`–`G-1d`, `G-1g`–`G-1i`, `G-2`, `G-2b`–`G-2e`, `G-2g` with real processes | step 8; integrated in step 14 |
| `hostres` integration (`main` holds pinned schemas and store queries, no client) | `L-8`, `R-9` against the H3 daemon; `hostres exec` and lease loss (`L-1`–`L-3b`, `L-5`–`L-7`, `R-3`) with H4; host run with H5 | steps 7, 8; H5: 10, 14 |
| Worker and systemd lifecycle: transient units, spawn mutex, D-Bus job reconciliation, run-dir files, workspaces, manifests (not built on `main`) | Step 8 scenarios above, then `go test -tags realproc ./...` on the host (suite not written yet) | step 8; step 10 |
| Claude runner: CLI flags, structured output, repair turn, limit classification, watchdogs, transcript pointer | Recorded CLI fixtures and sandbox spike (step 2); `L-4` | steps 2, 9 |
| `realproc` gates: permissions, sandbox or fallback, docker shim, read-only checks (FR-58) | All `realproc` checks pass on the real host | step 10 |
| Vault delivery (core only builds the `deliver` job) | `G-1e`, `G-3`, `G-3b`–`G-3g` against a disposable bare remote; a real `second-brain` push in the pilot | step 11; pilot |
| Discord path: sending notifications and answering gates (`notify.For` and the HTTP handler are tested without a network) | A real webhook delivers a gate notification, its `command.finished` is recorded, and an answer arrives on `POST /v1/gates/{id}/answer` | step 13 (Discord intake is Ф5) |
| Maintenance, health and alerts: GC, backup and restore check (only rescheduling is tested; see K-2) | `R-4`, `R-5`, `R-7`; a backup restored with integrity and event-count checks | step 13 |
| Read API and CLI (only the SQL queries exist) | The 7 read endpoints and CLI against a populated database; `R-1` | step 12 |
| Integrated kill matrix (scenarios are covered at component boundaries only, where at all) | `P-2`: every scenario rerun on the host | step 14 |
| Pilot (Ф3 exit gate) and HQ tasks panel | 10 real `research` tasks run from execute to vault delivery, visible in the read-only HQ panel | exit gate after step 14; panel (HQ repo) after step 12 |
| Decision-gate deadline overflow (code uses checked addition; no test, review 0008) | Add a decision-gate case to `TestRule1TimestampArithmeticFailsClosed` (`acceptance/step3/review0007_test.go:212`) and run `go test ./acceptance/step3/` | **unassigned** |
