# Step 10 rootless container acceptance

Run `go test -count=1 -v ./acceptance/step10` on Linux. The ordinary suite uses a fake Podman executable, a quiet systemd seam, a real writer with a local broker and local Git repositories.

| Criterion | Tests and expected behavior |
|---|---|
| AC-1 | `TestContainerLaunchAndRepair` verifies one fresh container for both invocations, a resumed repair and result evidence. `TestContainerRetryStartsFresh` checks the retry uses its own run identity. |
| AC-2 | `TestContainerLaunchAndRepair` checks attached launch, the isolation flags, no chosen network, a digest pin, bounded tmpfs, the mount allowlist and forced removal before launch. |
| AC-3 | `TestContainerRefusesUnverifiedIsolation` rejects rootful or unknown runtime facts, an unpinned image, failed cleanup and a misplaced container before running the agent. |
| AC-4 | `TestStartupSweepRemovesOnlyStaleRunContainers` removes, by name, the `faro-<32 hex>` containers of runs not live in the store and keeps the rest; a failed store read removes nothing. |
| AC-5 | `TestIndependentPinnedCheckout` reads the pin with the source clone absent and checks that its worktree registrations stayed unchanged. A read-only stage's checkout is guarded by its `:ro` mount alone: `TestContainerLaunchAndRepair` checks the mount and the live gate's probe a refused write (FR-58). |
| AC-6 | `TestResearchDeclaresNoWeb` checks the declaration. `TestResearchIntakeRefusesWeb` verifies both typed refusals at the write API. `TestAStageMayDeclareWeb` loads a research copy declaring `web` and stores a task asking for it (`contract.PermissionWeb`). |
| AC-8 | `TestRealprocContainerLeaseAndIsolation` checks the actual lease unit, init, monitor and probe PIDs, kernel confinement and hidden host paths. |
| AC-9 | `TestRealprocContainerStopsWithinFiveSeconds` cancels a live task, verifies the unit is empty in under five seconds and observes broker settlement. |
| AC-10 | `TestRealprocOOMSettlesWithoutSwap` checks a kernel OOM counter, zero lease swap and the committed failed run with settled capacity. |

`rw_test.go` (E3, `writable-workspace`) runs an active one-stage copy of `dev.repo-lite` through the writer, `worker.Handle` with `prepare.IndependentCheckout` and the fake Podman, on local Git repos. It assumes the generated `contract.Job.Dev` (`DevSpec`), `JobReposElem.BaseBranch` and `Checkout`, `TaskRepo.BaseBranch` and `FailureClassToolchainMissing`. Prepare publishes the resolved toolchain ref in `agent_spec.image` and fills `dev`. The launch reads its mounts from the published job. A test edits the start job's `repos[0].checkout` in flight, standing in for core's choice (step3 pins that).

`simplify-harvest` drops `worker.Runner`'s `ProtectedPaths`: the published job lists the contract's protected paths alone and no read-only path, and the container mounts the whole checkout writable. It assumes `worker.Dependencies.SensitivePaths []contract.RelPath`, the entries the payload's composition hands the harvest, whose matches a commit names in `Faro-Sensitive` trailers. The worker's `worker_prepare_failed` warning names the repo and the `[dev]` condition. `rw_store_test.go` submits the worker's reports itself, an output included, to show the output kept in the database.

`rw_harvest_test.go` (E4, `harvest-to-out-ref`) runs the payload's harvest: before the payload, the test writes the agent's work into the checkout (by default `notes/change.txt`, so a `done` result has a change). It assumes `worker.Dependencies.SecretScanner` (the gitleaks adapter's `New` over the host's gitleaks, found as in `acceptance/harvest`), config `[harvest]` and `[git] author` copied into `job.Dev.Harvest`, and the run's out ref `refs/faro/out/<32 hex>` in the repo's clone. A restart is a second `worker.New` over the same dependencies with the clone listed, calling `Startup` while the run is live.

Its review round adds: the agent commits in, or moves the `HEAD` of, the workspace's `.git` (the base stays the checkout commit); a done run that changes nothing but Prepare's `.faro-owner` fails `harvest_refused`; the fake Podman's `unconfirmed-close` file makes every `inspect`, `exists`, `rm`, `stop` and `kill` after the first turn fail as a timeout would (`devRun.execMayFail` keeps the payload's error). The fixture's `[harvest]` carries the limits config load would default, as core copies them without defaulting again.

Its fix pass adds: `devRun.result` replaces members of the agent's result body (a `blocked` result with a null question); `devRun.state` stands between the worker and the writer (`disagreeingState` turns a succeeded end's status from `done` to `blocked`, so the writer records `failed(invalid_output)`). The unconfirmed-close test lifts the fault once the payload has returned, so collection can end the run.

`simplify-containers`: every container gets Podman's default network, with no model proxy, socket, `--network`, label or `HTTPS_PROXY`; `podman.Settings` keeps `Executable` and `VerifyPlacement`. `close_test.go` closes an absent and a present container and three faults of the fake: `refuse-rm`, `rm-noop` (rm answers success and removes nothing) and `exists-fails` (`container exists` exits 125). The check flow finds a run's container by its `--name`.

`check_test.go` (E5, `check-stage`) runs an active copy of `dev.repo-lite` cut to `implement` and `check` (`passed` ends `checked`, `failed` opens a failure gate) through two dispatch rounds: the implement run harvests `notes/change.txt`, then the check run. It assumes `worker.Dependencies.Sandbox`, a port `*podman.Runtime` implements, set by reflection in `containerWorker`; a check job of kind `check` with workspace kind `rw-main`, `repos[0].checkout` the input output, `dev` (Prepare's toolchain, argv) and `spec.check` (image, env, `timeout_s`, `output_bytes`); the result `faro/result.check.v1` (`contract.CheckResult`); the gate context's `source: check` and `log_tail`; and `<run dir>/check.log`. The fake Podman runs an `exec` holding the contract argv's first word as the check: it writes `check-stderr`, then `check-stdout`, and exits `check-exit`, or with `check-hang` runs until its container is removed or it is killed. A test edits the check's start job in flight to drop its images or checkout.

`protected_output_test.go` (dev-repo-min) edits the rw start job in flight to continue from, and protect, an earlier run's output held only by its out ref (`dev.protected_outputs`): Prepare publishes the output's diff as `dev.protected_exact`, names it in the prompt, and the harvest refuses an edit or deletion of those paths as `permission_violation` while namesakes elsewhere are recorded. A read-only (`ro-main`) copy of the probe given `repos[0].checkout` with `diff_base` checks out that commit read-only and its prompt names the commit, the run and the diff base. `devRun.declaration` replaces the probe's declaration. Round 2: the review prompt carries the patch from the diff base to the commit (a deleted file's removed lines included); a start job with `dev.writes_protected_paths` publishes no protected path and records a change under one; no prompt line naming the check argv states an outcome.

The ordinary suite calls the Podman adapter directly. `TestStep10PodmanFixture` checks that the fake executable starts and reports facts without using host Podman. Earlier tests that exercise the web alias or the v1 hash load a frozen declaration.

The [Step 10 round 2 brief](../../docs/status.md#next) lists the added regressions.

## Live Linux gate

Step 10b owns the production composition and the original AC-8 through AC-10 below.

Run `go test -count=1 -tags realproc -run TestRealproc ./acceptance/step10` on the H5 host under a dedicated disposable user with its own Podman storage, hostres credential and no agent CLIs. The suite uses real user systemd, a cgroup-v2 hostres service and the production Faro binary. It creates its own config, Git repositories, Unix sockets and database. Provide these environment settings.

- `FARO_REALPROC=1` enables the host workload.
- `FARO_REALPROC_BROKER_SOCKET` points to the real hostres Unix socket. `FARO_REALPROC_BROKER_CREDENTIAL_FILE` points to the dedicated Faro tenant credential. The fixture passes the path to Faro.
- `FARO_REALPROC_BROKER_VERSION` is the installed release, such as `v0.8.0`.
- `FARO_REALPROC_IMAGE` names the locally provisioned synthetic probe image by digest. Build the static probe from [its source](testdata/probe/main.go) with `CGO_ENABLED=0` and provision it using [the Containerfile](testdata/Containerfile) with the digest-pinned Linux runtime base, which provides `/usr/bin/tini`, a shell and `/bin/sleep`. The probe replaces the runner executable inside the image and uses synthetic inputs. Use this image only under the disposable account.

The OOM case uses the light profile and verifies placement, a 768 MiB memory maximum and zero swap before arming a bounded allocation. A pre-v0.8 lease that permits swap skips this case. On v0.8.0 and later the swap cap is required. All other live checks remain required on either version.
