# run-isolation

## Purpose
Where a stage run executes: its job and run files, pinned checkout, unit in its lease, rootless container, cleanup.

## Requirements

### Requirement: A serialisable job (FR-87)
A stage run SHALL be a `job.v1` document carrying every worker input, and the worker SHALL read no config and no database while executing it.

#### Scenario: Complete job (kfix: TestStartJobNilAcceptanceIsEmptyArray, TestStartJobAcceptanceCopiedWithoutAliasing)
- **WHEN** a start job is built for a spec with no acceptance list; with one
- **THEN** it decodes as `faro/job.v1` with `[]`; a copy sharing nothing with the spec

### Requirement: Run paths and ownership
Paths SHALL derive from the stage-run id `<hex>` (32 hex digits): `run_root/runs/<hex>/` (`0700`), `workspace_root/<hex>/`, unit `faro-R<hex>.service`, `TMPDIR` `<temp_root>/t<8 hex>` with a `.faro-owner` marker; Prepare SHALL refuse links but directly under `/`, make levels one at a time and never replace another run's marker.

#### Scenario: R-7 and links (step8: TestPrepareRefusesSymlinkedAncestors, TestPrepareClaimsWorkspaceBeforeJobPublication)
- **WHEN** an ancestor is a link; a crash follows the temp dir and marker but precedes `job.json`; inode pressure meets another run's fallback
- **THEN** `spawn_error`; attempt 2 reuses the dir; the foreign dir is left alone
- **AND** X-32: a crash between a temp dir and its marker leaves an empty unowned dir

### Requirement: Run files written atomically (NFR-13, FR-97)
Every file another process reads SHALL be written by temp file and rename (fsync for intents and credentials); `job.json` SHALL be written last under the spawn mutex, and `faro.run-manifest.v1` at collection, at the terminal state and by startup when missing or stale, with no message text.

#### Scenario: X-30 manifests (step8: TestStartupRepairsTerminalManifest, TestStartupRepairsTerminalManifestWithHeldCapacity)
- **WHEN** the daemon died between a run's end and its manifest; capacity settled after the end
- **THEN** startup rewrites the manifest from the whole run record

### Requirement: A fresh checkout at a run-private pin
Outside a `dir` workspace Prepare SHALL fetch each declared remote and branch into `refs/faro/pin/<run id>` (over `git_fetch_s`: `git_fetch_timeout`), cloning a missing source, and give every attempt a fresh independent checkout at that pin, a `dir` one only ensuring each clone; Git SHALL read no user or system config, hooks or prompts, and only clone and fetch get the configured credential helper.

#### Scenario: Pins (step8: TestPrepareFetchesPrivatePinWithoutMovingCloneRefs, TestPrepareRefusesSymbolicPin)
- **WHEN** a clone has pruning, mappings or a symbolic pin; a fetch exceeds its limit; Prepare exits
- **THEN** no other ref or `FETCH_HEAD` moves, a symbolic pin is refused; `git_fetch_timeout`; the pin is dropped, best effort, and startup sweeps leftovers
- **AND** X-41 residual: a fetch killed mid-update leaves a ref lock that fails later fetches of that clone

### Requirement: The unit inside its lease
A run's transient unit SHALL start from the grant's placement and environment with `TimeoutStopSec=stop_grace_s` and `RuntimeMaxSec`, each executable an absolute path checked at startup; supervisor, Git, delivery, broker calls and result validation SHALL stay on the host.

#### Scenario: Placement (step10: TestProductionLeasePlacementVerifier, TestLeasePlacementCases)
- **WHEN** the payload's cgroup, slice or unit name differs from the grant
- **THEN** it refuses before any container command

### Requirement: One rootless container per agent run
Every agent run and its repair SHALL use one fresh rootless Podman container inside the lease unit: non-root, no capabilities, a read-only image the job names (its stage's `[images.<key>]` row, pinned by digest) and never pulled (`--pull=never`), bounded tmpfs, no network but the run's own model proxy (allowlist `api.anthropic.com`, `platform.claude.com`), web tools denied; launch SHALL fail if isolation or placement is unverified.

#### Scenario: Mount allowlist (step10: TestContainerLaunchAndRepair)
- **WHEN** a run's container starts
- **THEN** it mounts only the checkout (per stage permission), `<run dir>/cli` read-write with `skills` read-only, and `<run dir>/model.sock`; `job.json`, `result.json`, `exit.json` and `exec.json` go only over `podman exec`

#### Scenario: Isolation (step10: TestContainerRefusesUnverifiedIsolation, TestModelProxyAllowlist)
- **WHEN** isolation cannot be verified; a turn reaches another host; Faro restarts with leftover containers
- **THEN** launch fails; refused; only this deployment's quiet runs' containers go

#### Scenario: The job's image (step10: TestContainerLaunchesTheJobsImage)
- **WHEN** two jobs name different digest-pinned images; a job's image is not pinned by digest
- **THEN** each container launches its own job's image; launch fails before any container command

#### Scenario: Never pulled (step10: TestContainerNeverPulls)
- **WHEN** a run's container is created
- **THEN** its `create` or `run` passes `--pull=never`

### Requirement: A private CLI directory per run
Each run SHALL get `<run dir>/cli` (`0700`) as the CLI's config directory, each selected skill installed read-only from the pinned commit's `skills.yaml` into `cli/skills/<skill id>`; no account home SHALL be mounted and nothing installed into the checkout.

#### Scenario: Skills (step10b: TestPrepareCreatesCLIDirWithoutTouchingCheckout, TestKfix7InstallSkillsUsesSkillIDWithNestedTargets)
- **WHEN** a checkout tracks a skills symlink; a skill's target nests; a symlink sits in the skills tree
- **THEN** the checkout is untouched; the skill lands under its id; refused

### Requirement: Read-only checkouts (FR-58)
Read-only stages SHALL mount their checkouts read-only, live checkouts SHALL stay outside the container, and a detected write to the run checkout SHALL end the run `permission_violation`.

#### Scenario: Integrity (step10: TestReadOnlyCheckoutMutationSettlesPermissionViolation)
- **WHEN** a run's checkout changes during its turns
- **THEN** `failed(permission_violation)` and a `failure` gate

### Requirement: Retention and GC (FR-83, NFR-22)
Events, runs, invocations and manifests SHALL be kept; GC SHALL remove raw CLI logs of runs ended over `cli_log_retention_days` (≥ 30) ago, and dirs whose `.faro-owner` names a run ended over `workspace_retention_days` ago, read-only ones included, following no link and changing nothing outside them; a failed removal SHALL NOT stop the others, and GC then fails `unavailable` with its counts.

#### Scenario: Startup sweeps (step10: TestStartupSweepsOnlyInspectedOwnedContainers, TestStartupRefusesUnverifiedContainerOwnership)
- **WHEN** startup finds containers it cannot prove its own
- **THEN** it removes none of them

#### Scenario: GC (daemon: TestGCFromTheCLI)
- **WHEN** runs ended inside and past each retention; another run's temp dir
- **THEN** only expired logs and owned dirs go

#### Scenario: Read-only trees (daemon: TestGCRemovesReadOnlyTreesWithoutFollowingLinks)
- **WHEN** an expired workspace and temp dir hold `0555` directories and `0444` files, with links to a directory and a file outside them and to nothing
- **THEN** both go; every link target keeps its content and mode

#### Scenario: A failed removal (daemon: TestGCContinuesPastAFailedRemoval)
- **WHEN** one expired workspace cannot be unlinked from its parent
- **THEN** every other expired log and dir goes and the parent keeps its mode; the command fails `unavailable`, its result counting what went and one failed removal; the daemon log names the path

#### Scenario: A partly removed workspace (daemon: TestGCKeepsAPartlyRemovedWorkspaceClaimed)
- **WHEN** a workspace holds a dir its owner cannot open
- **THEN** it goes whole, or all else goes and `.faro-owner` stays, each GC counting it

### Requirement: Faro-owned roots and private records (NFR-14, NFR-21)
Faro SHALL delete only inside its own roots, never paths read from tool output, and never mount or write a host CLI account home; transcripts and raw CLI logs SHALL be `0600` in `0700` directories and never served by the API, UI or notifications.

#### Scenario: Confined writes (step10b: TestKfix7ContainerTeardownAndSettlement, TestKfix7InstallSkillsConfinesWorkspace)
- **WHEN** a container is torn down; a skill would land outside the run dir; a run is read over `/v1`
- **THEN** only owned paths go; nothing outside is written; the transcript is a path only

### Requirement: The model proxy lives with its run
The payload SHALL serve its run's model proxy on `<run dir>/model.sock` (`0600`, bound fresh whatever the run dir's path length) from before the container exists until it closes, so no turn's model path depends on `faro serve`, which SHALL serve none.

#### Scenario: X-49 proxy without a daemon (step10: TestRunModelProxyServesTheTurnWithoutDaemon; daemon: TestServeHostresOverUnix)
- **WHEN** a turn runs with no daemon and a socket path too long for an address, asking for the model host and another; its container closes; `faro serve` starts
- **THEN** only the allowlisted host is tunnelled; the socket is gone; `faro serve` binds none
- **AND** residual: the container's bridge dials the host path, which must fit an address (85 bytes on the host)

### Requirement: Local images verified at startup
On every start a daemon with a broker SHALL run `podman image exists <ref>` for each `[images.<key>]` row, named by a stage or not, before serving intake; a missing image or a failed probe SHALL stop startup naming the key and ref. Faro SHALL never pull or build an image: Ansible provides each digest, and a start job carries its stage's resolved digest-pinned ref.

#### Scenario: Image inventory (daemon: TestServeVerifiesEveryConfiguredImage)
- **WHEN** every configured image exists; then a row no stage names has no image
- **THEN** each ref is probed once and the daemon serves; startup refuses naming that key and ref, and no socket appears
