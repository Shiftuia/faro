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

Each suite file's header comment says what it runs, assumes and expects; this README holds the criteria and the live gate.

The ordinary suite calls the Podman adapter directly. `TestStep10PodmanFixture` checks that the fake executable starts and reports facts without using host Podman. Every ordinary test and subtest runs in parallel (`parallel_test.go` holds the suite to it): `TestMain` sets `PATH` once to a directory holding the host's git alone, the fake Podman is reached by its path (`podman.Settings.Executable`) and a test's host variables reach Podman through `podman.Settings.Environ` (nil is the daemon's own environment), whose use `environ_test.go` pins on the fake's recorded `environs`. `worker.HostProcess` gets the stream fixture's absolute path from a wrapping runner. Only a test that captures the process-wide logger (`captureWarnings`, `slog.SetDefault`) runs alone, before the parallel ones; `go` and `gitleaks` are looked up on the `PATH` go test started with. Earlier tests that exercise the web alias or the v1 hash load a frozen declaration.

## Live Linux gate

Step 10b owns the production composition and the original AC-8 through AC-10 below.

Run `go test -count=1 -tags realproc -run TestRealproc ./acceptance/step10` on the H5 host under a dedicated disposable user with its own Podman storage, hostres credential and no agent CLIs. The suite uses real user systemd, a cgroup-v2 hostres service and the production Faro binary. It creates its own config, Git repositories, Unix sockets and database. Provide these environment settings.

- `FARO_REALPROC=1` enables the host workload.
- `FARO_REALPROC_BROKER_SOCKET` points to the real hostres Unix socket. `FARO_REALPROC_BROKER_CREDENTIAL_FILE` points to the dedicated Faro tenant credential. The fixture passes the path to Faro.
- `FARO_REALPROC_BROKER_VERSION` is the installed release, such as `v0.8.0`.
- `FARO_REALPROC_IMAGE` names the locally provisioned synthetic probe image by digest. Build the static probe from [its source](testdata/probe/main.go) with `CGO_ENABLED=0` and provision it using [the Containerfile](testdata/Containerfile) with the digest-pinned Linux runtime base, which provides `/usr/bin/tini`, a shell and `/bin/sleep`. The probe replaces the runner executable inside the image and uses synthetic inputs. Use this image only under the disposable account.

The OOM case uses the light profile and verifies placement, a 768 MiB memory maximum and zero swap before arming a bounded allocation. A pre-v0.8 lease that permits swap skips this case. On v0.8.0 and later the swap cap is required. All other live checks remain required on either version.

## agent.run v3 (task 70316)

A client's working folder, web and the HyperFrames agent image. Contracts as committed: `task-spec.v1` `workdir`,
`config.v1` `workdir_roots` (`{client, root}`), `job.v1` `paths.workdir` (`{path, roots}`), workspace kind `workdir`
and error code `workdir_refused` (422). `ownedfs.GrantedDir(roots []string, path string) (root string, err error)`
owns the path rule. agent.run fixtures bind roles with the ceiling `ro`, `rw`, `web`, listed in `roles.rw_allowed`.
The fake turn's `turn-leaves` writes a file into its `--workdir`.

- AC-2: `agent_run_workdir_test.go` here; agentrun `workdir_test.go` (intake, release, `GrantedDir`); step9
  `TestClaudeRunnerRunsAWorkdirTurnInTheWorkdir`; step5 `TestConfigWorkdirRootsAreAClientsExistingCanonicalDirs`;
  declaration `TestRwPairsWithAWritableWorkspace`.
- AC-3: deploy `agent_hyperframes_test.go` (the base image's pins), and with `-tags realproc` `TestAgentImageRunsHyperFramesOffline` on
  `acceptance/deploy/testdata/hyperframes-scene/index.html`.

Task 70469 (`protected_partial_test.go`): under dev.repo v8's done (`returnDeclaration`) an implementer's code beside a protected contract edit fails `permission_violation` with `partial_output.protected_edit` (its ref kept past the end and the gate) and one `protected_partial` gate; `returnFlow.failureAnswer` answers it. approve: `continuation.protected.verdict` `approve`, a Prepare-built `dev.start` on the base changing the contract alone, the unchanged done landing both files one commit from the base; reject: the contract as the base has it, the owner's reason in `gate_answer`, the done recording the code alone; cancel: task cancelled, ref kept. A secret or gitlink beside it keeps nothing. `wantKeptForTheOwner` replaces the retry in the integrate return, red merged check, protected output and start-ref tests; `TestRwOutRefGoesWithAFailedEnd` now fails on a gitlink.

Task 124769, AC-1 (`check_image_test.go`): `config.v1` image row `check_ref` (`contract.ImageRow.CheckRef *string`) is the image a check run is created from, by the repo toolchain's key or the stage's own; an agent run keeps `ref`, and both get the row's caches. `job.v1` `dev.images` holds the ref the run's own kind uses.
