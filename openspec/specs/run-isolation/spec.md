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
- **THEN** it mounts only the checkout (per stage permission, an `rw` run's protected paths read-only beneath it), `<run dir>/cli` read-write with `skills` read-only, and `<run dir>/model.sock`; `job.json`, `result.json`, `exit.json` and `exec.json` go only over `podman exec`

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

### Requirement: The rw-main checkout
An `rw-main` run's Prepare SHALL make a fresh independent clone of the repo's clone at the job's checkout commit, else at its pin of the task's `base_branch` (the main branch when none), and SHALL refuse before any container: with `spawn_error`, before the clone, a `workspace_root` with less free space than `min_free_mib`; with `protocol_error`, a `[dev]` `scratch_mib` whose sum with the 512 MiB of `/tmp` is not below the job's `mem_mib`.

#### Scenario: Checkout commit, else the base pin (step10: TestRwCheckoutClonesTheJobCheckoutElseTheBasePin)
- **WHEN** a job names a checkout commit held only by the clone's `refs/faro/out/<run>`; a job names none on a task with a `base_branch`
- **THEN** the workspace is a clone detached at that commit; at the base branch's pin; neither shares objects with the clone

#### Scenario: Room for scratch (step10: TestRwScratchMustStayBelowTheCapacity)
- **WHEN** `scratch_mib` plus 512 equals the stage capacity's `mem_mib`
- **THEN** `failed(protocol_error)`, the warning naming the repo and `scratch_mib`, and no container is created

#### Scenario: Free-space floor (step10: TestRwPrepareBelowTheFreeSpaceFloorClonesNothing)
- **WHEN** `min_free_mib` exceeds the free space of `workspace_root`
- **THEN** `failed(spawn_error)`, the warning naming `min_free_mib`, no clone in the workspace and no container

### Requirement: Protected paths of a writable checkout
An `rw` run's protected paths SHALL be Faro's floor (`.git`, `faro-contract.toml`, `.github/`, `.gitattributes`, `.gitmodules`, `.lfsconfig`, `.envrc`, `.vscode/`, `.devcontainer/`), then its CLI's own as its Runner names them (Claude: `.claude/`, `.mcp.json`), then the contract's. Its container SHALL mount the checkout read-write, `.git` included, each match present read-only and `/scratch` as tmpfs; the harvest refuses any change to them.

#### Scenario: Mount plan (step10: TestRwTurnMountsTheCheckoutWritableAndProtectedPathsReadOnly)
- **WHEN** an `rw` turn launches on a checkout holding floor and contract entries at its root, a component entry nested twice, one match inside another, a protected link and a namesake of an anchored entry below the root
- **THEN** the checkout is mounted writable and the published job lists each outermost match, each with one `:ro` volume, none for the inner match, the link, the namesake or the checkout's `.git`; `/scratch` is a tmpfs of `scratch_mib` with mode `1777`; `--pull=never`

### Requirement: Protected path matching
A protected entry without `/` SHALL match any path component and one with `/` its path from the root and all below, split on `/`, never a regex; a contract entry with an empty, `.` or `..` component SHALL end the run `protocol_error` before any container, so no listed entry goes unmatched.

#### Scenario: Unmatchable spelling (step10: TestRwRunRefusesAnUnmatchableProtectedPath)
- **WHEN** the main branch's contract protects `./docs/`; an entry with an empty component
- **THEN** `failed(protocol_error)`, the warning naming the repo, and no container is created

### Requirement: The harvest of a writable tree
After an `rw-main` run's last valid turn (`done` or `blocked`, its question as its route's decision rules require) and its container's removal, the payload SHALL record the tree as at most one commit on `refs/faro/out/<run hex>`, created only, through git with Faro's clone as git dir, a scratch index and the checkout as work tree, never reading the workspace's `.git`; the run's end SHALL carry its output `{repo_id, base, commit, ref}`.

#### Scenario: One commit (harvest: TestHarvestRecordsOneCommitOnACreateOnlyOutRef; step10: TestRwRunRecordsItsTreeAsOneCommit)
- **WHEN** a run adds, edits and deletes files, adds a link inside the tree and an executable, and leaves an ignored file; an out ref of that run already exists; a run replaces a directory by a file
- **THEN** one commit whose parent is the checkout commit, author and committer `[git] author` at the worker clock's time (`+0000`), message the agent's title, its summary and trailers `Faro-Task`, `Faro-Run`, `Faro-Code: <cli>/<model>`, the tree holding every change but the ignored file and the owner marker; the run's end and task detail carry its output; the existing ref is never moved; the file replaces the directory's files
- **AND** before the commit the scanner saw each added or changed file's bytes and link target, every changed path and the message

#### Scenario: An unchanged tree (harvest: TestHarvestOfAnUnchangedTree; step10: TestRwRunOfAnUnchangedTreeIsRefused)
- **WHEN** a run ends `done`; `blocked`, with its tree as checked out, Prepare's owner marker aside
- **THEN** `harvest_refused` with reason `no_change` and no ref; no commit, no ref and no output

#### Scenario: A result its route refuses (step10: TestRwBlockedResultWithoutAQuestionIsNeverHarvested; step3: TestStartJobNamesTheStagesDecisionKeys)
- **WHEN** a run changes files and ends `blocked` with a null question on an edge to a decision gate
- **THEN** `failed(invalid_output)` with no output; the clone gains no object and no out ref
- **AND** the start job's `decision_keys` name the stage's keys whose edge opens a decision gate

### Requirement: What the harvest starts from
The harvest SHALL start only once the run's container is confirmed removed, SHALL take as its base the checkout commit Prepare resolved, kept in Faro's own run state before the container starts, never the workspace's `HEAD`, and SHALL never record Prepare's owner marker `.faro-owner`.

#### Scenario: The checkout commit is the base (step10: TestRwHarvestStartsFromTheCheckoutCommit)
- **WHEN** the agent commits its work in the workspace's `.git`; moves that `.git`'s HEAD to another commit the clone holds
- **THEN** the run succeeds, its output's base and its commit's parent are the checkout commit, and the commit changes only the agent's work

#### Scenario: The container's end first (step10: TestRwRunIsNotHarvestedUntilItsContainerIsGone)
- **WHEN** after the last turn nothing confirms the run's container gone, as when Podman times out
- **THEN** no harvest: the clone gains no object and no out ref, the payload reports an error and the run never succeeds

#### Scenario: Close confirms or fails (step10: TestCloseFailsUnlessTheContainerIsConfirmedGoneOrOwned)
- **WHEN** `container exists` exits 1; it exits 0 and the fresh inspection carries this run's `faro.run` and a `faro.instance`; it exits 0 and that inspection lacks either label, names another run, or exits 1
- **THEN** close succeeds without removing anything; removes the container and succeeds; keeps the container and fails

#### Scenario: The workspace's own git config (harvest: TestHarvestRunsNothingTheWorkspaceGitConfigNames)
- **WHEN** the workspace's `.git/config` sets `core.fsmonitor` and a clean filter that the checkout's `.gitattributes` names, each writing a marker
- **THEN** the harvest records the change and no marker exists

### Requirement: The harvest's checks come first
Before any git write the harvest SHALL check every path that recording changes, by path in both the base tree and the tree staging would record, refusing with nothing written and never naming a path that holds a secret: a nested repository or changed gitlink, a `.git` component (ASCII case-folded), a link absolute or leaving the tree, a mode but `100644`, `100755`, `120000`, a limit passed (`harvest_refused`); a protected change (`permission_violation`); a finding (`secret_in_output`).

#### Scenario: Tree rules (harvest: TestHarvestRefusesNestedRepositoriesGitDirsEscapingLinksAndSpecialFiles)
- **WHEN** the tree gains a nested repository, a tracked gitlink filled with another commit, a tracked file replaced by a nested repository (ignored or not), a `.GIT` directory below the root, a link to an absolute path or out through `..`, or a named pipe at a tracked path
- **THEN** `harvest_refused` with reasons `gitlink`, `git_dir`, `link` and `mode`, naming the path; the clone's object count is unchanged
- **AND** git records neither a lowercase `.git` directory nor an untracked special file, so neither reaches a commit

#### Scenario: Limits (harvest: TestHarvestLimitsStopBeforeAnyObjectIsWritten)
- **WHEN** a tree changes more paths than `max_changed_files`, holds one file over `max_file_bytes`, or changes more than `max_changed_bytes` together
- **THEN** `harvest_refused` with reason `limit`; the clone's object count is unchanged and no ref exists

#### Scenario: Protected paths (harvest: TestHarvestRefusesAChangedProtectedPath)
- **WHEN** a run changes a file under a protected prefix, adds a floor path, edits a component match nested deep, renames the parent of a protected path, or replaces that parent by a link to an identical copy, ignored or not; edits a namesake of the anchored entry `docs/` below the root
- **THEN** `permission_violation` naming the protected path, no new object and no ref; the namesake's edit is recorded

#### Scenario: Secrets (harvest: TestHarvestRefusesASecretInContentPathOrMessage, TestHarvestRefusalNeverRepeatsAKeyInAPath)
- **WHEN** a private key block is in a changed file, in a new path, in the commit message, or both in a new path and in its file
- **THEN** `secret_in_output` naming the rule and, for a file, its path, never the key nor a path holding one; no new object, no ref, and no copy of the key left under the run directory
- **AND** a key in the path of a file refused for its size, under a protected directory, of an escaping link or under a `.GIT` directory is never in that refusal either
- **AND** X-60 residual: a transformed or split secret, one no gitleaks rule matches, and the bytes a checkout's own `.gitattributes` converts on record pass the scan; the owner's pre-push gitleaks hook is the second layer

### Requirement: A secret scanner that fails loudly
The harvest SHALL scan through a `SecretScanner` port whose adapter runs the configured `gitleaks`, inline allow comments ignored, on a private copy of the items, removed after the scan, from a directory and environment the tree cannot name. Only exit 0 with an empty findings array is clean; a missing scanner, or one that fails, answers otherwise, or names no rule or anything but an item's own numbered copy, SHALL fail the harvest and end the run `protocol_error`.

#### Scenario: No working scanner (harvest: TestHarvestFailsLoudlyWithoutAWorkingScanner; step10: TestRwRunWithoutAScannerRecordsNothing)
- **WHEN** no scanner is given; the executable is missing; it exits with an unexpected status; exits clean without a report, with JSON `null` or with a finding; exits with findings and an empty or unreadable report; reports a finding without a rule, naming no scanned item, or naming a file outside, beside or below the scan directory or one it never wrote; the run directory holding the scratch path is missing
- **THEN** an error that is no refusal, no new object and no ref; the run ends `failed(protocol_error)` with no output

### Requirement: Out refs go with their run
A run's `refs/faro/out/<run hex>` SHALL be deleted from its clone once the writer commits its end `failed` or `stopped`, whatever the worker reported, and at GC once its task closed over `workspace_retention_days` ago; startup SHALL never sweep out refs. GC SHALL then, holding the clone's fetch lock, prune each clone of unreachable objects older than every wall budget allows; a clone it cannot inspect SHALL count as a failed removal.

#### Scenario: A failed end (step10: TestRwOutRefGoesWithAFailedEnd)
- **WHEN** a payload left its run's out ref and the run then ends failed
- **THEN** the ref is gone once the end is committed

#### Scenario: The writer's end decides (step10: TestRwOutRefGoesWhenTheWriterRecordsTheRunFailed)
- **WHEN** a payload harvested a `done` result and reported success, and the writer records the end `failed(invalid_output)`
- **THEN** the ref is gone once that end is committed

#### Scenario: A restart during a run (step10: TestRwOutRefOfALiveRunSurvivesARestart)
- **WHEN** a new worker starts up while a run whose payload already wrote its out ref is still running
- **THEN** the ref stays and the run ends succeeded with that output

#### Scenario: GC (daemon: TestGCDeletesExpiredOutRefsAndPrunesClones)
- **WHEN** a clone holds the out refs of a task closed past retention and of a live task, an unreachable blob from 1971 and one written now
- **THEN** GC deletes the first ref, keeps the second, and prunes only the old blob

#### Scenario: A clone GC cannot read (daemon: TestGCCountsAClonesItCannotRead)
- **WHEN** a configured clone's directory denies GC every access
- **THEN** GC counts a failed removal and fails, never reporting a clean sweep
