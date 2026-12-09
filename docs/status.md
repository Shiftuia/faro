# Faro status

## Next

Open work lives in faro's backlog, not here (moved 2026-12-06): `faro ready --repo faro` lists what can start. One faro task per
repo runs at a time until `integrate` is verified on the host (built 2026-12-07, see Not verified).

Landed 2026-12-06: Pipelines page and `faro work-type list` (v0.27.0); history projection and the Now table (v0.28.0);
lease-sized dev containers (v0.29.0); Codex runner (v0.30.0); ui-shots (v0.31.0); backlog, agent navigation and the
one-screen UI (v0.32.0); emergency stop and off switches, checked live on the host (v0.33.0).

Landed 2026-12-07: the test return, `dev.repo` v2 (`implement` ends `test_wrong`, `write_tests` answers `done` or `test_right`, one return per task); not yet run on the host (see Not verified). Kill metric: of the next ten `dev.repo` tasks, none stops at `implement` for a wrong protected test; checkpoint 2026-12-19.

Landed 2026-12-07: rebase-and-retry on a check run's failure gate (task 1522): `rebase_retry` checks the task's change as one commit on main's current head; not yet run on the host (see Not verified).

Landed 2026-12-07: the `integrate` stage, `dev.repo` v3 (task 2260): after `deliver`, faro squashes the checked change onto the `live_path`'s main, archives the task's OpenSpec change, checks the merged tree and pushes main fast-forward only, one integrate run per repo; on for every repo unless `[dev] integrate = "none"`. Kill metric: of the next ten `dev.repo` tasks, at most two need a manual merge; checkpoint 2026-12-21.
Landed 2026-12-07: integrate lands on the declared remote's main first (task 2922; live #2439 stopped at the `live_path` and left origin behind): fetch the remote's main, push it fast-forward only with faro's credential helper, then fast-forward the live checkout (dirty: `transient`, remote already landed, retry finishes it); not yet run on the host (see Not verified). Unpushed commits on the live checkout's main make its fast-forward fail on every attempt.
Landed 2026-12-07: integrate runs through the unit payload (task 3157; every integrate since 2922 failed 'has no declared remote' because only the daemon's worker knew the remote): the job carries `integrate.remote`, the payload takes the credential helper and fetch limit from the unit environment, and a job that breaks `job.v1` ends `protocol_error` with its violations on the run; not yet run on the host (see Not verified).
Landed 2026-12-07: agy as the third runner on a shared `worker.RunCLI` (task 2331): Dima's account only (Varya's `~/.agy-accounts/varya` exists and is off, never configured by faro); no shipped work type routes to it; not yet run on the host (see Not verified).

Landed 2026-12-07: harvest no longer fails in a repo that ignores `.faro-owner`, and a harvest failure that is no refusal records its step as the run's validator error (task 1596); not yet run on the host (see Not verified).

Landed 2026-12-07: `dev.repo` v4, `write_tests` may end `no_tests` with reasons on an unchanged tree (task 2439); `implement` runs as after `done` and the review reads the reasons; not yet run on the host (see Not verified). Kill metric: of the next ten `dev.repo` tasks, none is refused as `harvest_refused` for an unchanged tests tree; checkpoint 2026-12-21.

Landed 2026-12-07: `make check` fails when a shipped result schema's registered digest differs from `acceptance/declaration/testdata/released-schemas.json` or an id is unrecorded (task 3051; #2922 edited `result.integrate.v1` and v0.42.0 rolled back). Follow-up: tell the test author in `dev.repo`'s `write_tests` guidance (needs `dev.repo` v5) and the role notes in the agent-skills repo.
Landed 2026-12-07: after an integrate `conflict` return, implement's harvest leaves out a protected path main changed since the task's base when the tree keeps main's version (task 3081; live #1596 and #2806 were refused `permission_violation`); the agent's own protected edit, add or delete is still refused; not yet run on the host (see Not verified).
Landed 2026-12-09: a conflict return whose implement run resolves the conflict (main's lines and its own on one docs line) lands on the next integrate instead of conflicting again on the same main commit (task 5120; live #4160): the harvest records a tree that changed every path main changed on main's commit, and the merge and review measure from it; not yet run on the host (see Not verified). Kill metric: of the next ten conflict returns, none conflicts again on the main commit it named; checkpoint 2026-12-22.
Landed 2026-12-07: the Claude runner decides from the last result of its session whatever the CLI's exit status (a nonzero one after a success is a warning), and every `protocol_error` it ends names the failed check and the exit status in `validator_errors` (task 3237; live #2433 and #3157, signature `e6de9615...`); the live stream was not readable, so that a second background-turn result caused the exit 1 is unverified, and the change is not yet run on the host (see Not verified).

Landed 2026-12-08: the Claude runner ignores trailing empty results (no turns, no text, no structured output) after the real one and decides from the last result before them (task 4331; live #4174 twice lost 20 minutes to an `invalid_output` from an empty last result, exit 1); the fixture is derived, the live stream was not readable, and the change is not yet run on the host (see Not verified).

Landed 2026-12-09: an `edge_bound` failure gate offers `one_more_traversal` (task 5482), queueing the exhausted edge's target for one more traversal; `faro gate answer ... extend_budget` takes `--extend-budget-s` or explains; not yet run on the host.

Landed 2026-12-08: `dev.repo` v6, an `implement` run answering a red check on the merged tree may end `rerun` with its evidence on an unchanged tree and integrate runs again once; `faro/result.integrate.v2` keeps the go test FAIL lines of the whole output (task 4555; live hostres #3505 was refused `harvest_refused` for a flaky step4 under host load); not yet run on the host (see Not verified). Kill metric: of the next ten red merged checks, none stops at a gate for a failure that is not the change's; checkpoint 2026-12-22.

Landed 2026-12-08: found items become backlog tasks, `dev.repo` v5 and `dev.repo-lite` v8 (task 3791): the results of write_tests, implement and review carry `found`, and when the run is accepted the writer files each item and each non-blocking review finding as an unreleased p3 task labelled `found-by-<seq>` in the same transaction; agents never write a work list into this file; not yet run on the host (see Not verified). Kill metric: of the next ten `dev.repo` tasks, none leaves a work list in a repo's status file; checkpoint 2026-12-21.

Landed 2026-12-08: the video toolchain image and per-image read-only host mounts (task 4160; onboards video-studio's check): an `[images.<key>]` row's `mounts`, `shm_mib` and `scratch = "disk"` reach every dev container on it; `images/toolchain-video` builds from the agent image. Kill metric: video-studio's check passes on the host in under 45 min on three tasks in a row; checkpoint 2026-12-22. Deploy role (automation Ansible) still owes the `[images.video]` row, the `[capacity.check]` class (4 cpu, 8192 MiB), the models dir and the doccheck module cache; not yet run on the host (see Not verified).

**Keep** (architecture review 2026-12-02): single-writer pure core, the 3-method broker port behind a Journal, the
opaque deliverer registry with startup validation, sha-pinned runtime declarations, schema-annotation tables, the DDL
enum marker test, fail-closed lookups.

## Known defects

In the backlog: `faro task list --state backlog --label defect` (every former K-number is a task titled
`faro K-<n>: ...`); spec gaps under `--label spec-gap`.

## Not verified
`make check` runs the daemon with temporary SQLite databases and Git repositories, fake D-Bus, Podman and process ports, and on Linux a private slots broker built from the pinned module. It runs without `realproc`.

| Behaviour | What proves it | Owner |
|---|---|---|
| Conflict-return harvest (task 3081) | a real `dev.repo` task whose integrate conflicts on a path main changed under a protected entry returns to implement, rebases and is recorded, not refused | dev.repo |
| Restart and `kill -9` recovery with real units | G-1a–G-1d, G-1g–G-1i, G-2, G-2b–G-2e, G-2g, L-2 on the host | kill matrix |
| Container isolation, read-only mounts, restricted model egress, lease loss, stop and OOM on the host | `go test -tags realproc ./acceptance/step10` on the host; L-1, L-3b, L-5–L-7, R-3; a real stop and an OOM settle without swap or orphans | kill matrix |
| Claude runner beyond the happy path: transcript offsets, cumulative cost across a resume, `transient` shapes, a rejected seven-day window, watchdog signals in a real unit | recorded captures replayed; a resumed real task | Runner port |
| Repo checkout edges: concurrent fetches of one clone, a clone missing on first use, a fetch failing other than by its time limit, a contract that is not a regular file | acceptance cases over Prepare with temporary repositories | acceptance author |
| A real Codex turn: flags, event shapes, limit and login messages, the rollout path, a login refresh in the mounted home | re-record `testdata/codex` and pin `CODEX_VERSION` with `go test -tags realproc ./acceptance/codex` and `CODEX_HOME` set | Next 13 |
| Vault delivery | a real `second-brain` push; G-3, G-3b, G-3d, G-3e and G-1e pass in `TestVaultPassesTheDelivererSuite` against a bare remote; G-3f only with the memory Deliverer; G-3c and G-3g have no test | kill matrix |
| Notifications and gate answers | the Notifier port lands (step4/step6/daemon green); must still deliver on the host | ops |
| A real task's end reaches Discord and the agent's webhook (Next 2's checkpoint, 2026-12-12) | code lands green (step4/step5/step6/daemon/boundary/declaration); a real `research` or `dev.repo-lite` task's end on the host | ops |
| Maintenance, health and alerts | R-4, R-5, R-7; a backup restored with integrity and event-count checks | ops |
| Read API and CLI over many real runs | the 7 reads and the CLI on a populated database; R-1 | ops |
| Integrated kill matrix | every scenario rerun on the host | kill matrix |
| Exit gate and the read-only UI (built 2026-12-03, not host-verified) | three real research tasks through delivery, one with a daemon restart, shown in the UI | after Next 5 |
| The harvest's secret scan (X-60) | a real `rw` task harvested and scanned on the host; transformed, split or unmatched secrets pass by design | dev.repo-lite |
| Decision-gate deadline overflow (checked addition, no test) | a decision-gate case in `acceptance/step3/review0007_test.go` | acceptance author |
| A real check, its entrypoint override, rootless Podman on the host | a real check task on the host | dev.repo-lite |
| Local-branch delivery on a real clone | a real `dev.repo-lite` task on doccheck ends `checked` with its branch in `~/dev/doccheck` | dev.repo-lite |
| The video toolchain and its host mounts (task 4160) | `go test -tags realproc -run TestDeployerBuildsTheVideoToolchain ./acceptance/deploy` on a host with network (the key from Debian's `postgresql-common` is unconfirmed offline), then a real video-studio check | dev.repo |
| A real `dev.repo` task: bounded loops, protected outputs, a read-only review, local-branch | three real tasks end `checked`, at most one gate, no manual git (kill metric, 2026-12-19); needs the host role bridges | Next 5 |
| A host-facts-only config renders and starts the release | the 2026-12-12 checkpoint: `faro config validate` accepts the rendered config before the host restart | Next 1 |
| `make check` green inside the Go toolchain container, private modules included | a `dev.repo-lite` task on faro itself; `-tags realproc`: `TestDeployerBuildsTheToolchainThatRunsFarosGate`, `TestRealprocPrivateModuleDownloadsWithTheReadCredential` (the owner's token file) | Next 1, 12 |
| S1 `ui-pipeline-reads`: `pipeline`, `closed_at`, `delivery_ref`, `running_s`, `usage` and `open_gate` text in `/v1/tasks` and `/v1/queue`, in constant store statements | a real `/v1/tasks` read on the host over its current tasks; the host is a read-only input to the coding run, so this is unverified here | Next 4 |
| S2/S3/S5 `ui-screen`: the redesigned owner screen, live region and `faro.js` | a sort surviving 3 refreshes and its third click restoring server order; a header sorting from the keyboard; a hidden tab making no request; refocus refreshing; a stopped daemon showing the stale banner; an expired Access session reading "signed out"; a browser refusing `sessionStorage` still refreshing; a screenshot at 1280 px and at 900 px in HQ | Next 4 |
| S4 `ui-task-page`: the redesigned `/ui/tasks/{id}`, a check's real run time, Recent's sort values | a real task's page at 375 px and 1280 px: a failed check's log, a gate's answer line copying, the history sorting, a check's minutes | Next 4 |
| Backlog and navigation (task 979): migration 0004 on the host's database, release re-pin, the 30-day auto-archive, the three one-line answers and the backlog section | a real held task released and run; `faro attention`, `faro ready --repo faro` and `faro task list --text <word>` over the real tasks within the token budget; the screen's backlog section opened across a refresh | Next 6 |
| `scripts/ui-shots.sh` and chromium in the Go toolchain image (task 924, built without a browser on its host) | `-tags realproc ./acceptance/uishots` in the rebuilt image, with `--network none`: nine PNGs of the exact viewport sizes in under 60 s, and one looked at | next toolchain deploy |
| The test return (task 1679): a real `dev.repo` v2 task returns a protected test, and the author's fix or `test_right` reaches check through the empty commit | a real task whose `implement` ends `test_wrong`; its `write_tests` job names the return and the rerun ends `checked`; tasks pinned to v1 still route as before | Next 5 |
| Hostres lease release on a failed Prepare and at startup (task 1518): accepted in the step8 lab and unit tests, not repaired on the host | a real task failing in Prepare ends with its lease `released` in hostres and its `res-work` slice unloaded; after a restart, hostres lists no granted lease of Faro's session without a running run (the live lease 01a24d09-4d78-7212-81e0-64a3935a979b is still unreleased until then) | Next 5 |
| Rerun (task 4555): a real `dev.repo` v6 task whose merged-tree check fails for a reason outside its change | `implement` ends `rerun` with no output, integrate runs again and lands with the change's summary; the failed result's `fail_lines` name the failing tests | Next 5 |
| Found items (task 3791): a real `dev.repo` v5 task whose result reports an item and a non-blocking review finding | each is a backlog task labelled `found-by-<seq>` with one `task.submitted` in the owner's notifications; a rerun of the stage files none twice | Next 5 |
| `no_tests` (task 2439): a real `dev.repo` v4 task whose criteria need no test | the author ends `no_tests`, `implement` runs, the review prompt shows the reasons, the task ends `checked`; `no_tests` on a changed tree opens a failure gate | Next 5 |
| Rebase and retry (task 1522): a failed real check, a fix landing on main, `rebase_retry` | the check runs on one new commit on main's head, recorded as its output and delivered; a conflicting change ends `rebase_conflict` with no container; in `dev.repo` the review still reads implement's commit, not the rebased one | Next 5 |
| Emergency stop follow-ups (task 1526): a halted writable run discards its partial work (proved with a fake Podman and local Git, not under `realproc`) | a `realproc` halt of a writable `dev.repo` stage: the probe image needs a writable-mode probe and a toolchain image row; then the rerun starts from the base without the partial file | Next 5 |
| `faro task cancel` (task 1520): proved through an in-process handler, not the host socket | `faro task cancel '#42' --reason 'superseded'` on a real backlog or queued task on the host; `faro task show 42` reads the cancelled state and `faro events --task 42` shows `payload.reason` as `superseded` | Next 6 |
| The integrate stage (task 2260): a real `dev.repo` v3 task lands on main in the owner's clone, proved with fake Podman and local Git | a real task ends `landed` with one squash commit, the owner's checkout following main clean and its `faro/*` branch gone; a dirty owner checkout makes the push fail `transient`, not land; a returned implement run's workspace holds its own earlier output, not the `live_path`'s main, so it cannot yet fetch the conflicting commit the result names; since task 2678 the check runs on exactly the tree that lands, without the folder OpenSpec archives into (live #2388 failed doccheck R6 on it) | Next 5 |
| A real agy turn (task 2331): the stream shapes, the limit and sign-in error texts, where the sign-in lives in a container (the CLI may keep it in the OS keyring, not the mounted home), `--settings` `useG1Credits`, the not-found result of `--conversation` (a lost conversation ends `protocol_error` until it maps to a fresh one) | re-record `testdata/agy` with the command in `acceptance/agy/README.md`, then one real task routed to an agy Gemini model and one to a Claude and GPT model; confirm the image build and `agy` as the pinned 1.5.25 | Next 13 |
| Harvest in a repo that ignores `.faro-owner` (task 1596): proved with local Git and a fake Podman | a real `dev.repo` task on a repo whose `.gitignore` lists `.faro-owner` ends its implement run `done` with its commit; a forced harvest failure shows `validator_errors` with the step in `faro events` | Next 5 |
