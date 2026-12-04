## REMOVED Requirements

### Requirement: One rootless container per agent run
**Reason**: re-added as One rootless container per run on the default network: the run's model proxy, `--network none` and the denied web tools go, so its isolation scenario loses the proxy's test, and OpenSpec cannot rename a scenario in place.
**Migration**: none.

### Requirement: The model proxy lives with its run
**Reason**: every container has Podman's default network, so the CLI reaches the model API directly and no payload serves a proxy.
**Migration**: none; a `model.sock` left in an old run dir is never read.

### Requirement: What the harvest starts from
**Reason**: re-added as The harvest starts from Faro's own state: `Close` removes by name and confirms absence, with no label proof.
**Migration**: none.

## ADDED Requirements

### Requirement: One rootless container per run on the default network
Every agent run and its repair SHALL use one fresh rootless Podman container `faro-<run hex>` inside the lease unit: non-root, no capabilities, no new privileges, a read-only image the job names (its stage's `[images.<key>]` row, pinned by digest) and never pulled (`--pull=never`), bounded tmpfs and Podman's default rootless network, as the owner's own agents have; launch SHALL fail if isolation or placement is unverified.

#### Scenario: Mount allowlist (step10: TestContainerLaunchAndRepair)
- **WHEN** a run's container starts
- **THEN** it mounts only the checkout (per stage permission) and `<run dir>/cli` read-write with `skills` read-only; `job.json`, `result.json`, `exit.json` and `exec.json` go only over `podman exec`

#### Scenario: Unverified isolation (step10: TestContainerRefusesUnverifiedIsolation)
- **WHEN** Podman is rootful, runs another OCI runtime or answers unreadable facts; the image is unpinned; the stale container cannot be removed; placement is outside the lease
- **THEN** launch fails and no agent turn runs

#### Scenario: The job's image (step10: TestContainerLaunchesTheJobsImage)
- **WHEN** two jobs name different digest-pinned images; a job's image is not pinned by digest
- **THEN** each container launches its own job's image; launch fails before any container command

#### Scenario: Never pulled (step10: TestContainerNeverPulls)
- **WHEN** a run's container is created
- **THEN** its `create` or `run` passes `--pull=never`

#### Scenario: Default network (step10: TestAgentAndCheckContainersUseTheDefaultNetwork)
- **WHEN** an `implement` run and its `check` run create their containers and run
- **THEN** neither passes `--network`, mounts a socket or sets a proxy variable, and the agent's turn names no proxy

### Requirement: The harvest starts from Faro's own state
The harvest SHALL start only once `Close` confirmed the run's container gone (`podman rm -f --ignore faro-<run hex>`, then `podman container exists` exiting 1), SHALL take as its base the checkout commit Prepare resolved, kept in Faro's own run state before the container starts, never the workspace's `HEAD`, and SHALL never record Prepare's owner marker `.faro-owner`.

#### Scenario: The checkout commit is the base (step10: TestRwHarvestStartsFromTheCheckoutCommit)
- **WHEN** the agent commits its work in the workspace's `.git`; moves that `.git`'s HEAD to another commit the clone holds
- **THEN** the run succeeds, its output's base and its commit's parent are the checkout commit, and the commit changes only the agent's work

#### Scenario: The container's end first (step10: TestRwRunIsNotHarvestedUntilItsContainerIsGone)
- **WHEN** after the last turn nothing confirms the run's container gone, as when Podman times out
- **THEN** no harvest: the clone gains no object and no out ref, the payload reports an error and the run never succeeds

#### Scenario: Close removes by name (step10: TestCloseRemovesTheContainerByNameAndConfirmsItGone)
- **WHEN** the run's container is absent; present; the removal fails; it succeeds and `container exists` still exits 0; or exits other than 0 or 1
- **THEN** close succeeds; removes it by name and succeeds, inspecting nothing; fails in each other case

#### Scenario: The workspace's own git config (harvest: TestHarvestRunsNothingTheWorkspaceGitConfigNames)
- **WHEN** the workspace's `.git/config` sets `core.fsmonitor` and a clean filter that the checkout's `.gitattributes` names, each writing a marker
- **THEN** the harvest records the change and no marker exists

### Requirement: Stale containers removed at startup
Startup SHALL list every container Podman records, stopped ones included, and remove by name each `faro-<32 hex>` whose run the database holds neither `waiting`, `starting`, `running` nor `stopping`, leaving every other container; a failed read of a run SHALL fail startup before any further removal.

#### Scenario: Stale containers (step10: TestStartupSweepRemovesOnlyStaleRunContainers)
- **WHEN** Podman lists containers of a failed run, of a run the database lacks, of a running and of a stopping run, a `faro-` name holding no run id and a container of another name; then the database cannot be read
- **THEN** only the first two go, each removed by name; startup fails and removes nothing
- **AND** X-61 residual: a second Faro data directory on the same rootless Podman would remove the other's containers; the owner runs one daemon
