## ADDED Requirements

### Requirement: Protected paths from the repo contract
An `rw` run's protected paths SHALL be its main branch contract's `[dev] protected_paths` alone: an entry without `/` matches any path component, one with `/` its path from the root and all below, split on `/`, never a regex. Its container SHALL mount the checkout read-write, `.git` included, with no read-only path beneath it, and `/scratch` as tmpfs.

#### Scenario: Whole checkout writable (step10: TestRwTurnMountsTheWholeCheckoutWritable)
- **WHEN** an `rw` turn launches on a checkout holding the contract's entries, `.github/` and `faro-contract.toml`
- **THEN** the checkout is mounted writable with no volume beneath it; the published job's protected paths are the contract's alone and it lists no read-only path; `/scratch` is a tmpfs of `scratch_mib` with mode `1777`; `--pull=never`

### Requirement: The harvest refuses before it records
Before writing any object the harvest SHALL refuse a tree changing more paths or bytes than its limits allow (`harvest_refused`, `limit`); then, over the paths the staged tree changes, a gitlink it records (`harvest_refused`, `gitlink`) or a protected path (`permission_violation`, `protected`), naming the path. A refused harvest creates no out ref; GC prunes what it wrote.

#### Scenario: Limits (harvest: TestHarvestLimitsStopBeforeAnyObjectIsWritten)
- **WHEN** a tree changes more paths than `max_changed_files`, holds one file over `max_file_bytes`, or changes more than `max_changed_bytes` together
- **THEN** `harvest_refused` with reason `limit`; the clone's object count is unchanged and no ref exists

#### Scenario: Gitlinks (harvest: TestHarvestRefusesGitlinks)
- **WHEN** the tree gains a nested repository, fills a tracked gitlink with another commit, or replaces a tracked file by a nested repository
- **THEN** `harvest_refused` with reason `gitlink` naming that path, no out ref and no output

#### Scenario: Protected paths (harvest: TestHarvestRefusesAChangedProtectedPath)
- **WHEN** a run changes a file under a protected prefix, edits a component match nested deep or renames the parent of a protected path; edits a namesake of the anchored entry `docs/` below the root
- **THEN** `permission_violation` with reason `protected` naming the protected path, no out ref and no output; the namesake's edit is recorded

### Requirement: Sensitive paths named at merge
A harvest commit SHALL end with one `Faro-Sensitive: <path>` trailer per path it changes that matches a sensitive entry, matched as a protected entry is: Faro's `.github/`, `.gitattributes`, `.gitmodules`, `.envrc`, `.vscode/`, `.devcontainer/`, then its CLI's own (Claude: `.claude/`, `.mcp.json`). A sensitive change never refuses the harvest.

#### Scenario: Named, never refused (harvest: TestHarvestNamesChangedSensitivePaths; step10: TestRwRunNamesItsChangedSensitivePaths)
- **WHEN** a run edits a workflow under `.github/`, adds a nested `.envrc` and edits a source file
- **THEN** the run succeeds; its commit holds every change and its message ends with one `Faro-Sensitive` trailer for each sensitive path, in git's path order, and none for the source file

### Requirement: The commit is scanned before its ref
The harvest SHALL scan its commit, written but not yet referenced, through a `SecretScanner` port whose adapter runs the configured `gitleaks`, inline allow comments ignored: `gitleaks git` over base..commit in Faro's clone and `gitleaks stdin` over the message, which `gitleaks git` never reads. Exit 0 of both is clean; the adapter's leak code is `secret_in_output`; a missing scanner or any other answer SHALL fail the harvest, `protocol_error`.

#### Scenario: Secrets (harvest: TestHarvestRefusesASecretInContentOrMessage; step10: TestRwRunLeakingAKeyRecordsNothing)
- **WHEN** a private key block is in a changed file; in the commit message
- **THEN** `secret_in_output` with reason `secret`, never repeating the key; no out ref and no output
- **AND** X-60 residual: a transformed or split secret, one no gitleaks rule matches, the bytes a checkout's own `.gitattributes` converts on record and a range git cannot read, which gitleaks reports clean, pass the scan; the owner's pre-push gitleaks hook is the second layer

#### Scenario: No working scanner (harvest: TestHarvestFailsLoudlyWithoutAWorkingScanner; step10: TestRwRunWithoutAScannerRecordsNothing)
- **WHEN** no scanner is given; the executable is missing; it exits with a status but 0 and its leak code, gitleaks' default leak code 1 among them; the port fails; the run directory holding the scratch path is missing
- **THEN** an error that is no refusal and no out ref; the run ends `failed(protocol_error)` with no output

## MODIFIED Requirements

### Requirement: One rootless container per agent run
Every agent run and its repair SHALL use one fresh rootless Podman container inside the lease unit: non-root, no capabilities, a read-only image the job names (its stage's `[images.<key>]` row, pinned by digest) and never pulled (`--pull=never`), bounded tmpfs, the run's own model proxy (allowlist `api.anthropic.com`, `platform.claude.com`) and, on an `open` stage only, Podman's ordinary rootless network, web tools denied; launch SHALL fail if isolation or placement is unverified.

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

#### Scenario: The declared network (step10: TestContainerNetworkFollowsTheDeclaredStage)
- **WHEN** `implement` and `check` both declare `open`; both omit `network`
- **THEN** neither container is created with `--network none`, and the agent's keeps its model socket; both are

### Requirement: The harvest of a writable tree
After an `rw-main` run's last valid turn (`done` or `blocked`, its question as its route's decision rules require) and its container's removal, the payload SHALL record the tree as at most one commit on `refs/faro/out/<run hex>`, created only, through git with Faro's clone as git dir, a scratch index and the checkout as work tree, never reading the workspace's `.git`; the run's end SHALL carry its output `{repo_id, base, commit, ref}`.

#### Scenario: One commit (harvest: TestHarvestRecordsOneCommitOnACreateOnlyOutRef; step10: TestRwRunRecordsItsTreeAsOneCommit)
- **WHEN** a run adds, edits and deletes files, adds a link inside the tree and an executable, and leaves an ignored file; an out ref of that run already exists; a run replaces a directory by a file
- **THEN** one commit whose parent is the checkout commit, author and committer `[git] author` at the worker clock's time (`+0000`), message the agent's title, its summary and trailers `Faro-Task`, `Faro-Run`, `Faro-Code: <cli>/<model>`, the tree holding every change but the ignored file and the owner marker; the run's end and task detail carry its output; the existing ref is never moved; the file replaces the directory's files
- **AND** the scanner read that commit and its message in Faro's clone before its out ref existed

#### Scenario: An unchanged tree (harvest: TestHarvestOfAnUnchangedTree; step10: TestRwRunOfAnUnchangedTreeIsRefused)
- **WHEN** a run ends `done`; `blocked`, with its tree as checked out, Prepare's owner marker aside
- **THEN** `harvest_refused` with reason `no_change` and no ref; no commit, no ref and no output

#### Scenario: A result its route refuses (step10: TestRwBlockedResultWithoutAQuestionIsNeverHarvested; step3: TestStartJobNamesTheStagesDecisionKeys)
- **WHEN** a run changes files and ends `blocked` with a null question on an edge to a decision gate
- **THEN** `failed(invalid_output)` with no output; the clone gains no object and no out ref
- **AND** the start job's `decision_keys` name the stage's keys whose edge opens a decision gate

## REMOVED Requirements

### Requirement: Protected paths of a writable checkout
**Reason**: replaced by Protected paths from the repo contract: Faro's floor, the Runner's entries and the read-only mounts are gone, and the harvest alone checks the contract's entries.
**Migration**: none; a stored job's `read_only` stays empty.

### Requirement: Protected path matching
**Reason**: the rule moves into Protected paths from the repo contract; an entry no checkout path can match only fails to protect, so it is no longer refused.
**Migration**: none.

### Requirement: The harvest's checks come first
**Reason**: replaced by The harvest refuses before it records: nested repositories become the gitlink check on the staged tree, and `.git` components, escaping links, the mode allowlist and scanning every refused path go.
**Migration**: none.

### Requirement: A secret scanner that fails loudly
**Reason**: replaced by The commit is scanned before its ref: gitleaks scans the commit and its message, and its exit code alone decides.
**Migration**: none.
