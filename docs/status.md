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
- **Step 6 (`0006-engine-intake`) landed on `main` (2026-11-29):** engine single-tx loop with per-decision clock samples, startup requeue, pending-only dispatch, unified write API + bearer auth, step-5 leftovers. Review 0027 + verification 0028: 5/6 closed, X-20 recorded; one finding left open as K-1 (D-122).
- **Step 5 (`0005-store-config-roles`) landed on `main` (2026-11-28):** goose migrations, private sqlc bindings behind `CanonicalTS` wrappers, `ReadTx`, fail-closed config, startup integrity scan, git-pinned roles. Review 0024 + verification 0025: 7/8 closed; two findings carried over (D-122), both closed in step 6.
- **Step 4 (`0004-core-queue-ops`) landed on `main` (`292ca44`, 2026-11-28):** `core/queue.Evaluate` (pure evaluator), `core/ops.Apply`, `notify.For`, and the production UUIDv7 derived-ID source. Review 0021 and verification 0022 accepted it; X-19 is registered.
- **Hardening H2 + H2e landed on `main` (`e22642b`, 2026-11-28):** all 10 pre-step-4 acceptance criteria (`H2-AC-1`–`H2-AC-10`) and all 10 literal SQL/DDL fixes (`SQL-1`–`SQL-10`) are implemented and verified (`acceptance/h2/`, `acceptance/step1/`, `acceptance/step3/` all green; review 0018 accept). Review 0017 findings 1 (`TaskTotals` `LEFT JOIN` keeping `running_s` with 0 invocations), 2 (`buildAgentPermissions` failing closed on missing role), and 4 (`wireDiff` / unbacked length keyword guard) are closed; findings 3 and §4 #3 are tracked in the exotic registry (`X-16`–`X-18`), and the step 12 guard is in Next.
- **Docs cleanup (`f3-docs`, 2026-11-28):** consolidated `SPEC.md`, `ARCHITECTURE.md`, `INVARIANTS.md`, compact `decisions.md`, `AGENTS.md`, and a separate history archive, with archive-reference and 4 KB size gates added to `make check`.
- `make check` takes ~15–20 s on a cold test cache (~5 s warm).
- `hostres` prerequisites: **H1** done (`contracts/hostres/PIN.json` at `9b0b43d`); **H3** gates step 7, **H4** gates step 8, and **H5** gates steps 10 and 14.

## Next
1. **Step 7 (`0007-leases`):** fix K-1 first (tests by Codex, code by a different family); then `sessions_file`, unbounded `reconcileIntent`, watcher, crash-final reset, SSE; cases `L-8`, `R-9`. Work is on branch `f3-step7` (last: review 0030, fix 7d planned).
2. **Step 2 (`0002-spikes`)** can run in parallel at any time; needs nothing.
3. **Step 12 (`0012-read-api-cli`):** read `TaskTotals.running_s` once per task (every row carries the task-wide sum), and guard Go exact decimal `cost_usd` summation against huge scientific-notation exponent expansion (e.g. `1e999999999`, `X-18`) while preserving `all NULL → null` vs `"0"`.

## Known defects
Accepted and not yet fixed. Lines refer to `main` at `74b7cae`. A fix that changes `acceptance/` needs a separate acceptance run. Rare failures registered as exotic are listed only in [exotic-failures.md](exotic-failures.md).

- **K-1 · major** — A `stage_run.ended` report carrying a typed `*contract.EventPayloadStageRunEndedResult` with invalid UTF-8 in `document_md` is rejected as `schema_invalid` without a link to the run, which stays `running` with its command dispatched and its usage lost. `engine/text.go:20`, `engine/submit.go:31`. **Fix:** copy the typed result, clear the copy's body before marshalling, reuse the `invalid_output` path, and pin the typed wrapper next to `TestSubmitValidatesOriginalResultText`. Unmerged `f3-step7` changes this code. Source: review 0028 rank 1 (review 0027 finding 4).
- **K-2 · minor** — Nothing creates the first scheduled `run_maintenance` command, and `core/ops` only queues a successor after one finishes, so scheduled GC and backups never start. `engine/engine.go:51`, `core/ops/ops.go:309`. **Fix:** in the transaction that applies config, queue one scheduled command for each kind absent from `OpenMaintenance`, caused by that `config.applied` event. Source: review 0026 (unrated note); left out of scope by `specs/0006-engine-intake.md` (owner unassigned).
- **K-3 · minor** — A tier `wall_budget_s` above 604800 passes config loading and is copied into `lease_request.max_hold_s`, above the maximum in the pinned hostres lease schema, so that run's lease request is invalid. `core/task/apply.go:687`, `config/validate.go:57`. **Fix:** reject larger values in `validateSemantics`. Source: review 0017 finding 6.
- **K-4 · minor** — A direct typed caller with a nil `acceptance` slice gets a `start_job` carrying JSON `null`, which `job.v1` rejects (the engine path decodes a non-nil slice). `core/task/apply.go:728`. **Fix:** replace nil with an empty slice. Source: review 0017 finding 6.
- **K-5 · minor** — `core/task` accepts a typed `cost_usd` of `-0` or longer than 32 characters that the `invocations` check rejects at commit (through `Engine.Submit`, `-0` becomes `0` and an over-long number rejects the whole report as `schema_invalid`). `core/task/validate.go:763`, `core/task/apply.go:1254`, `db/migrations/0001_init.sql:197`. **Fix:** canonicalise negative zero in `canonicalizeInvocations`; treat over-long values as invalid invocation metadata in `validInvocation`. Source: review 0017 finding 5.
- **K-6 · minor** — A `limit` failure reclassified as `protocol_error` keeps the worker's limit signature on the run and its failure gate. `core/task/ended.go:99`. **Fix:** clear the signature when reclassifying and describe in `stage-run.v1` when it is null; `acceptance/step3/review0007_test.go:201` and `review0008_test.go:472` pin the current value. Source: review 0008.
- **K-7 · minor** — The code generator holds two separate key rules (one also bans `<` and `>`), so a change to the shared rule can miss a copy. `internal/contractgen/main.go:1318`, `internal/contractgen/agent_constraints.go:375`. **Fix:** make `validContractKey` and the generated `validKey` share one rule, keeping the extra `<` `>` check separate. Source: review 0017 finding 7 (review 0009 N4).
- **K-8 · minor** — `make check` passes without a message when the local hostres checkout has moved past the vendored pin, because drift is only a test skip. `acceptance/step1/drift_test.go:115`, `scripts/check.sh:56`. **Fix:** have `scripts/check.sh` run `TestHostresCheckoutDrift` with `-v` and print its `DRIFT` line. Source: review 0006 R2-5.
- **K-9 · minor** — Removing generator markers leaves badly wrapped doc comments in generated models (cosmetic). `contract/types_gen.go:243`, `internal/contractgen/main.go:1832`. **Fix:** rewrap a comment group after stripping its marker. Source: review 0006 R2-7.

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
