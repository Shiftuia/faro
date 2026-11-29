# Faro status

Update this file in the commit that changes the state; history lives in git. Steps, gates and scenario owners are the delivery plan in `docs/SPEC.md`; steps 1 and 3–7 have landed on `main`.

## Next
1. **Step 7 slots-daemon run** (H3 is done upstream): S-16 gives Faro step 7 fake and slots tests, and only the fake-transport half has run. Run L-8, R-9 and the step-7 submit, lookup and watcher paths against the H3 slots daemon (`hostres` at the pin) before step 8 relies on them.
2. **Broker boundary step** (needs hostres v0.7.0): a Faro-owned broker port with hostres as one adapter, archcheck and a vocabulary test, a second fake broker and `broker: none`, gate actors from config, `escalate` with linked tasks.
3. **Step 8 `0008-worker`** (needs H4 and the boundary step; K-10 and K-11 are deferred by Dima under the restore ops rule): then the worker, spawn mutex, D-Bus job reconciliation, `hostres exec`, workspaces and manifests. Tests by Codex, code by another family.
4. **Step 2 `0002-spikes`, part 1 (Dima, local Mac):** record Claude CLI fixtures for the step 9 runner. Cover success, tool use, a malformed or truncated stream, rate limit, subscription or usage limit, auth failure, and a killed process. Put them under the step 2 testdata with a README that says how each fixture was produced (CLI version, flags); scrub secrets and account ids. Done when `make check` is green and step 2 Next lists what part 2 still needs. Do not touch anything outside the step 2 directories. Part 2, the user-unit sandbox spike, needs the Linux host (Randy).
5. **Steps 9–14** in plan order: 9 `0009-claude-runner` (after 2 and 8), 10 `0010-permissions-realproc` (H5), 11 `0011-vault` (after 8), 12 `0012-read-api-cli` (after 6; read `TaskTotals.running_s` once per task and guard huge `cost_usd` exponents, X-18), 13 `0013-ops` (after 7 and 12; clears `hostres_contract` and `hostres_history_reset`, closes K-2), 14 `0014-killmatrix` (H5).
6. **Ф3 exit:** the read-only HQ tasks panel (HQ repo, after step 12) and 10 real `research` tasks (after step 14).
7. **Unassigned:** daemon wiring (process lock, startup order, applying config, listeners, Unix-socket peer auth); nightly native Go fuzzing of decoders, config and core transitions once Dima schedules it.

## Known defects
Accepted and not yet fixed. A fix that changes `acceptance/` needs a separate acceptance run. Rare failures handled generically are in the failure-triage skill (`.agents/skills/failure-triage/SKILL.md`).

- **K-2** (minor): nothing creates the first scheduled `run_maintenance` command, and `core/ops` only queues a successor after one finishes, so scheduled GC and backups never start (`engine/engine.go:51`, `core/ops/ops.go:309`). Fix: in the transaction that applies config, queue one scheduled command for each kind absent from `OpenMaintenance`, caused by that `config.applied` event. Source: review 0026.
- **K-10** (major): abandoned credentials can still be sent after a reset in the HTTP/1 window between `GotConn` and the write (`leases/sessions.go:104`), which can leak one lease until the old session's TTL expires. Fix: close admission, cancel and drain the admitted sends, then commit the reset; test with a real transport paused at `httptrace.GotConn`. Source: review 0033.
- **K-11** (major): an equal-revision reply carrying a conflicting state from another broker instance is dropped as a duplicate, so the run sticks in `starting` (`leases/watch.go:83`, `engine/hostres.go:192`). Fix: check the instance before deduplication and take the rollback path. Source: review 0033. K-10 and K-11 both need a hostres restore while Faro runs.
- **K-12** (minor, docs): comments in `db/migrations/0001_init.sql` still cite retired document sections and decision ids. They stay because the file's bytes feed the schema fingerprint (ADR 0009); rewrite them with the next real schema change.
- **K-13** (minor): a lower-`rev` reply is labelled and judged by `/v1/health` samples taken just before each read (`leases/project.go:26`) and just after that reply (`leases/watch.go:87`), not by the instance that answered. A broker restart between a sample and its read can make a stale answer from the old instance look like a rollback and reset the history needlessly (one ladder retry per affected run); it never hides a rollback, because a later sample never names an earlier instance. Fix, if it matters: have hostres name its instance in the lease view. Source: docs layout review, round 2.
- **K-14** (minor, docs): leftovers of the docs-migration review round 2 (at most two review rounds). They are: NFR-8 puts the slots-daemon integration under `realproc`; the terminal-metadata rule in the skill differs from the sanitizer for mixed valid and invalid rows sharing `n`; the broker crosswalk `rev` rules and the INV-14 `agent_slots` wording; K-13 also covers an instance-less projection judged by a startup cursor instance; doccheck misses a split reference under `100.` lists, rejects literal `](` in prose and a `testing.T` alias from another file; the quota paragraph lost weekly headroom percentage, per-window pool ids and pool visibility in `/v1/routing` and HQ. Fix: one docs pass against the tag `docs-pre-migration`. Source: docs-layout review r2.

## Not verified
`make check` exercises runtime behaviour only against temporary SQLite databases and git repositories, injected clocks and hand-built reports. No test has the `realproc` build tag, and the only `main` packages are the code generator and `tools/doccheck`.

| Behaviour | What proves it | Owner |
|---|---|---|
| Daemon wiring: process lock, startup order, applying config (`config.applied`), listeners, Unix-socket peer auth | start the daemon with a real config; an authenticated `POST /v1/tasks` on its listener reaches admission | unassigned |
| Real host config and agent-skills repository (tests use temporary fixtures) | daemon start loads the real TOML and the pinned role commit | load: unassigned; skill availability: steps 8–9 |
| Restart and `kill -9` recovery (startup requeue and stale-report fencing run only in-process) | G-1a–G-1d, G-1g–G-1i, G-2, G-2b–G-2e, G-2g with real processes | step 8; integrated in step 14 |
| hostres integration against a real broker (step 7 runs against a fake transport) | L-8 and R-9 against the H3 slots daemon; `hostres exec` and lease loss (L-1–L-3b, L-5–L-7, R-3) with H4; a host run with H5 | step 7 (slots daemon, Next 1); steps 8, 10, 14 |
| Worker and systemd lifecycle: transient units, spawn mutex, D-Bus job reconciliation, run-dir files, workspaces, manifests (not built) | step 8 scenarios, then `go test -tags realproc ./...` on the host | steps 8, 10 |
| Claude runner: CLI flags, structured output, repair turn, limit classification, watchdogs, transcript pointer | recorded CLI fixtures and the sandbox spike; L-4 | steps 2, 9 |
| `realproc` gates: permissions, sandbox or fallback, docker shim, read-only checks (FR-58) | every `realproc` check passes on the real host | step 10 |
| Vault delivery (core only builds the `deliver` job) | G-1e, G-3, G-3b–G-3g against a disposable bare remote; a real `second-brain` push in the pilot | step 11; pilot |
| Discord path (`notify.For` and the HTTP handler are tested without a network) | a real webhook delivers a gate notification, its `command.finished` is recorded, and an answer arrives on `POST /v1/gates/{id}/answer` | step 13 |
| Maintenance, health and alerts: GC, backup and restore check (only rescheduling is tested; see K-2) | R-4, R-5, R-7; a backup restored with integrity and event-count checks | step 13 |
| Read API and CLI (only the SQL queries exist) | the 7 read endpoints and CLI against a populated database; R-1 | step 12 |
| Integrated kill matrix (scenarios are covered at component boundaries only, where at all) | P-2: every scenario rerun on the host | step 14 |
| Pilot (Ф3 exit gate) and HQ tasks panel | 10 real `research` tasks from execute to vault delivery, visible in the read-only HQ panel | after step 14; panel after step 12 |
| Decision-gate deadline overflow (code uses checked addition; no test) | a decision-gate case in `TestRule1TimestampArithmeticFailsClosed` (`acceptance/step3/review0007_test.go`) | unassigned |
| Skills symlink in each CLI: Claude Code, Codex and Antigravity load `.agents/skills` (Claude through `.claude/skills`) | start each CLI at the root and list its loaded skills; a task in a skill's domain triggers it | unassigned |
