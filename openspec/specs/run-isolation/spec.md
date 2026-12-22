# run-isolation

## Purpose
Where a stage run executes: its job and run files, pinned checkout, unit in its lease, rootless container, cleanup.

## Requirements

### Requirement: A serialisable job (FR-87)
A stage run SHALL be a `job.v1` document carrying every worker input, and the worker SHALL read no config and no database while executing it.

#### Scenario: Complete job (core/task: TestStartJobCarriesAnEmptyAcceptanceArrayForATaskWithNone, TestStartJobAcceptanceDoesNotAliasTheTaskSpec)
- **WHEN** a start job is built for a spec with no acceptance list; with one
- **THEN** it decodes as `faro/job.v1` with `[]`; a copy sharing nothing with the spec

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
A run's transient unit SHALL start from the grant's placement, environment and memory maximum (`MemoryMax` in bytes when the grant sets one) with `TimeoutStopSec=stop_grace_s` and `RuntimeMaxSec`, each executable an absolute path checked at startup; supervisor, Git, delivery, broker calls and result validation SHALL stay on the host.

#### Scenario: Placement (step10: TestLeasePlacementCases)
- **WHEN** the payload's cgroup, slice or unit name differs from the grant
- **THEN** it refuses before any container command

#### Scenario: Memory ceiling (faro: TestAgentUnitMirrorsOnlyTheGrantedMemoryMaximum; step10: TestRealprocAgentContainersSeeTheirLeaseMemoryMax)
- **WHEN** the broker grants a memory maximum in MiB; a grant without one
- **THEN** the unit carries `MemoryMax` in bytes and no `MemorySwapMax`, the container's `/sys/fs/cgroup/memory.max` reads the lease slice's limit, and an unlimited grant omits `MemoryMax`

### Requirement: A private CLI directory per run
Each run SHALL get `<run dir>/cli` (`0700`) as the CLI's config directory, each selected skill installed read-only from the pinned commit's `skills.yaml` into `cli/skills/<skill id>`; no account home SHALL be mounted unless the turn's runner names it as its CLI's account, in which case that one home SHALL be mounted read-write at its own path and never copied, and nothing SHALL be installed into the checkout.

#### Scenario: Skills (step10b: TestPrepareCreatesCLIDirWithoutTouchingCheckout; roles: TestInstallSkillsUsesSkillIDUnderNestedTargets, TestInstallSkillsRefusesSymlinksAndCollisionsUnderTheCLIDir)
- **WHEN** a checkout tracks a skills symlink; a skill's target nests; a symlink sits in the skills tree
- **THEN** the checkout is untouched; the skill lands under its id; refused

#### Scenario: An account home (codex: TestCodexAccountHomeIsMountedNeverCopied, TestCodexEachTurnUsesItsOwnAccountsHome)
- **WHEN** a turn of a CLI whose account is a home runs in a container, its CLI refreshing its login; two turns use two accounts
- **THEN** the container mounts that account's home read-write at its own path and names it in the turn's environment, the refresh lands in the account's own file, and no copy of the login exists under the run's paths; each turn sees its own account's home alone
- **AND** X-64 residual: the agent and every dependency it runs can read and rewrite the mounted account's login and settings, and a concurrent or later run on that account uses what they leave; no isolation is added (owner baseline: a single user's agents with open internet), and only the turn's runner names which account is mounted

#### Scenario: An agy account home (agy: TestAgyAccountHomeIsMountedNeverCopied, TestAgyEachTurnUsesItsOwnAccountsHome)
- **WHEN** an agy turn runs in a container, agy refreshing its sign-in; two turns use two accounts
- **THEN** the home is mounted read-write at its own path and names HOME, no sign-in reaches a podman argument or a path the run owns, and a review's workspace stays read-only; each turn sees its own home alone

### Requirement: Faro-owned roots and private records (NFR-14, NFR-21)
Faro SHALL delete only inside its own roots, never paths read from tool output, and mount a host CLI account home only as the turn's runner names it and never write one itself; transcripts, store objects and raw CLI logs SHALL be `0600` in `0700` directories and never served by the API, UI or notifications.

#### Scenario: Confined writes (worker: TestExecReportsATeardownOrCloseItCouldNotConfirm, TestCollectionWaitsForAConfirmedContainerClose; roles: TestInstallSkillsRefusesASymlinkedCLIDirWhateverItsTrailingSlashes)
- **WHEN** a container is torn down; a skill would land outside the run dir; a run is read over `/v1`
- **THEN** only owned paths go; nothing outside is written; the transcript is a path only

### Requirement: Local images verified at startup
On every start a daemon with a broker SHALL run `podman image exists <ref>` for each `[images.<key>]` row, named by a stage or not, before serving intake; a missing image or a failed probe SHALL stop startup naming the key and ref. Faro SHALL never pull or build an image: a deployer builds what `images/images.toml` lists and provides each digest, and a start job carries its stage's resolved digest-pinned ref.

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

### Requirement: The harvest of a writable tree
After an `rw-main` run's last valid turn (`done` or `blocked`, its question as its route's decision rules require) and its container's removal, the payload SHALL record the tree as at most one commit on `refs/faro/out/<run hex>`, created only, through git with Faro's clone as git dir, a scratch index and the checkout as work tree, never reading the workspace's `.git`; the run's end SHALL carry its output `{repo_id, base, commit, ref}`.

#### Scenario: One commit (harvest: TestHarvestRecordsOneCommitOnACreateOnlyOutRef; step10: TestRwRunRecordsItsTreeAsOneCommit)
- **WHEN** a run adds, edits and deletes files, adds a link inside the tree and an executable, and leaves an ignored file; an out ref of that run already exists; a run replaces a directory by a file
- **THEN** one commit whose parent is the checkout commit, author and committer `[git] author` at the worker clock's time (`+0000`), message the agent's title, its summary and trailers `Faro-Task`, `Faro-Run`, `Faro-Code: <cli>/<model>`, the tree holding every change but the ignored file and the owner marker; the run's end and task detail carry its output; the existing ref is never moved; the file replaces the directory's files
- **AND** the scanner read that commit and its message in Faro's clone before its out ref existed

#### Scenario: An unchanged tree (harvest: TestHarvestOfAnUnchangedTree, TestHarvestTreePolicies; step10: TestRwOutRefGoesWithAFailedEnd)
- **WHEN** a run ends `done`; `blocked`, with its tree as checked out, Prepare's owner marker aside
- **THEN** `harvest_refused` with reason `no_change` and no ref; no commit, no ref and no output

#### Scenario: A result its route refuses (worker: TestADecisionOutcomeNeedsItsQuestion; step10: TestARequiredMemberIsCheckedByItsOutcome; step3: TestStartJobNamesTheStagesDecisionKeys)
- **WHEN** a run changes files and ends `blocked` with a null question on an edge to a decision gate
- **THEN** `failed(invalid_output)` with no output; the clone gains no object and no out ref
- **AND** the start job's `decision_keys` name the stage's keys whose edge opens a decision gate

### Requirement: Out refs go with their run
A run's `refs/faro/out/<run hex>` SHALL be deleted from its clone once the writer commits its end `failed` or `stopped`, whatever the worker reported, unless the run records a `partial_output`, and at GC once its task closed over `workspace_retention_days` ago; startup SHALL never sweep out refs. GC SHALL then, holding the clone's fetch lock, prune each clone of unreachable objects older than every wall budget allows; a clone it cannot inspect SHALL count as a failed removal.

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

### Requirement: A limit end keeps its tree
After the container of an `rw-main` agent run that ended `failed(limit)` is removed, the payload SHALL harvest its tree like any harvest (tree policy `any`, without size limits) into a partial commit on the run's own out ref and report it as the end's `partial_output {repo_id, base, start?, commit, ref}`, never as its output; the end's class and reset SHALL stay as reported.

#### Scenario: A partial is kept or not (step10: TestALimitedRunsPartialIsContinuedByTheNextCandidate, TestALimitWithAnUnchangedTreeRetriesFresh, TestALimitedPartialHoldingASecretIsRefused)
- **WHEN** a run ends `limit` with a changed tree; with its tree as checked out; with a secret in its tree
- **THEN** the first records a `partial_output` on its out ref and no `output`; the others keep no ref and no partial, the third still ending `limit`

### Requirement: A size-refused harvest keeps its tree
When an `rw-main` run's harvest is refused `harvest_refused` (`limit`), the payload SHALL keep its tree as a partial commit on its out ref (`partial_output`) without size limits while still enforcing the secret scan (a secret keeps no partial, leaving the end `harvest_refused`), so the next attempt, gate retries included, continues from it; its failure gate SHALL name the tripped count or bytes and the limit. `no_change` and `gitlink` SHALL keep no partial.

#### Scenario: Size refusal partial and gate (step10: TestASizeRefusedHarvestKeepsItsTreeAndContinues, TestASizeRefusedHarvestHoldingASecretIsNotKept, TestAByteLimitHarvestRefusalKeepsItsTreeAndNamesBytesOnItsGate, TestNoChangeAndGitlinkRefusalsKeepNoPartial)
- **WHEN** a run exceeds `max_changed_files`, retries to its gate, and resumes after the limit is raised; exceeds `max_changed_files` with a secret; exceeds `max_file_bytes` or `max_changed_bytes`; ends `no_change` or `gitlink`
- **THEN** the first keeps each refused tree as a partial, names the count and limit on the gate, and continues across both retries; the secret keeps no partial or ref and retries fresh; the byte limits keep their partial and name bytes and limit on the gate; `no_change` and `gitlink` keep no partial or ref and retry fresh

### Requirement: A budget stop keeps its tree
When an `rw-main` agent run ends `failed(budget_exhausted)`, the payload SHALL keep its tree as a limit end's is kept (`partial_output` on its out ref, tree policy `any` without size limits, the secret scan enforced), the end's class staying `budget_exhausted`, so the stage's next attempt, an `extend_budget` or `retry` answer's included, continues from it.

#### Scenario: A budget partial is kept or not (step10: TestABudgetStoppedRunsPartialIsContinuedAfterExtendBudget, TestABudgetStopWithASecretOrNoChangeRetriesFresh)
- **WHEN** a run edits its tree and outlives its wall budget, and the failure gate is answered `extend_budget`; a stopped tree holds a secret; a stopped tree is unchanged
- **THEN** the first records a `partial_output` and no `output`, and the next attempt continues from it with the extension added to its wall budget and lands one commit from the original base; the others keep no ref and no partial, end `budget_exhausted` and retry fresh

### Requirement: A stage continues from its partial
When the newest earlier run of a stage failed holding a `partial_output`, the stage's next `rw-main` agent attempt, on any route, SHALL check out that commit with a `continuation` naming its base, start, cli and model and no rebase; Prepare SHALL publish that base and start as `dev.base` and `dev.start`, so its harvest holds the whole stage change from the original base, and SHALL refuse a continuation that also rebases. Any other end of the newest run starts fresh.

#### Scenario: Continue or start fresh (step3: TestALimitedRunsNextAttemptContinuesFromItsPartial, TestLimitAfterLimitContinuesFromTheNewestPartial, TestANonLimitFailureAfterAPartialRetriesFresh; step10: TestANonLimitFailureRetriesFresh, TestAContinuationPublishesTheStoppedRunsBaseAndStart, TestAContinuationThatAlsoRebasesStartsNoContainer)
- **WHEN** a limited run left a partial and another account takes the stage; it limits again; a non-limit failure follows; a continuation also rebases
- **THEN** the next attempt starts at the partial with the original base; then at the newest partial; the attempt after the failure starts fresh; `protocol_error` before any container

### Requirement: One container per check run
A check run SHALL use one fresh rootless container under the agent run's naming and placement check, removed by name, best effort, and swept at startup, Podman's default network, its toolchain image never pulled and Faro's own init as entrypoint, with no model socket, proxy or model token, its checkout writable whole, `/tmp` and `/scratch` tmpfs and its `dev.launch`, and run `argv` by one `podman exec` given only a scratch-aware `TMPDIR` and the contract's `env`, literally.

#### Scenario: Nothing to reach the model (step10: TestCheckContainerHoldsNoModelSocketOrSecret)
- **WHEN** a check runs for a contract with an env list, its payload's own environment holding the model token and Faro's variables
- **THEN** its container mounts no socket and no CLI directory, sets no proxy or Faro variable and mounts the checkout writable with no read-only path; the exec passes every variable as `NAME=value`, only `TMPDIR` and the contract's, and ends with the argv

#### Scenario: Scratch-aware TMPDIR (podman: TestCheckArgsPointTMPDIRAtScratchWhenDeclared, TestCheckArgsKeepTMPDIRAtTmpWithoutScratch)
- **WHEN** a check job declares `[dev] scratch_mib`, the same condition that mounts `/scratch`; one that does not
- **THEN** its exec's `TMPDIR` is `/scratch`; `/tmp`

#### Scenario: Agent turns share the check TMPDIR rule (podman: TestAgentAndCheckContainersShareOneTMPDIRRule)
- **WHEN** an agent job declares `[dev] scratch_mib`, the same condition that mounts `/scratch`, or does not; any workspace kind
- **THEN** its container create, its turn exec and a check run's exec carry the same `TMPDIR`: `/scratch` when declared, `/tmp` otherwise; each container mounts `/scratch` exactly then

### Requirement: A check on a node
A check placed on a node SHALL run its container there instead, as the host's check container otherwise: with no placement check against the host, its toolchain image moved by `podman save` and `load`, its workspace pushed by `rsync -a --delete`, and the startup sweep run on the node. ssh's own exit 255 is a spawn failure, so a check that itself exits 255 on a node is retried as one.

#### Scenario: Remote variant (nodecheck: TestANodePlacedCheckRunsInTheLocalContainerOnItsNode, TestTheImageMovesToTheNodeOnceThenIsReused, TestASIGTERMedNodeCheckLeavesNothingOnTheNode)
- **WHEN** a check job names a node
- **THEN** its container, image and sweep are the node's, the container created by the image's ID with its own cgroup, CPU by weight and memory capped; the host holds only the `remote-check` share, and the node keeps no container, workspace or scratch of the run, whatever its end

### Requirement: Check output and time
A check's stdout and stderr SHALL go as one stream to `<run dir>/check.log` (`0600`) up to `output_bytes`, read and counted past it so the command never blocks, and `timeout_s` SHALL bound the command, after which Faro ends it and removes its container. The result's `log_tail` SHALL be the output's last bytes, sanitised so every invalid UTF-8 sequence and every control but tab and newline is U+FFFD, at most 16384 bytes from a character boundary.

#### Scenario: Cap and tail (step10: TestCheckOutputIsCappedAndItsTailSanitised)
- **WHEN** the command writes a line to stderr, then far more than `output_bytes` to stdout, ending in escape sequences, a carriage return, invalid UTF-8, a NUL, a C1 control, a tab and a multibyte last line
- **THEN** `check.log` holds exactly the first `output_bytes` bytes, the stderr line among them; the result counts every byte and is `truncated`; the tail is valid UTF-8 of at most 16384 bytes ending with the last line, each refused byte or control a U+FFFD and the tab kept

### Requirement: Protected paths from the repo contract
An `rw` run's protected paths SHALL be its main branch contract's `[dev] protected_paths` alone, and none when its job sets `writes_protected_paths`: an entry without `/` matches any path component, one with `/` its path from the root and all below, split on `/`, never a regex. Its container SHALL mount the checkout read-write, `.git` included, with no read-only path beneath it, and `/scratch` as tmpfs with a scratch-aware `TMPDIR` and `GOTMPDIR`.

#### Scenario: Whole checkout writable (step10: TestRwTurnMountsTheWholeCheckoutWritable)
- **WHEN** an `rw` turn launches on a checkout holding the contract's entries, `.github/` and `faro-contract.toml`
- **THEN** the checkout is mounted writable with no volume beneath it; the published job's protected paths are the contract's alone and it lists no read-only path; `/scratch` is a tmpfs of `scratch_mib` with mode `1777`; `--pull=never`

#### Scenario: Scratch-aware TMPDIR and GOTMPDIR (podman: TestCreateArgsPointTMPDIRAndGOTMPDIRAtScratchWhenDeclared, TestCreateArgsKeepTMPDIRAndGOTMPDIRAtTmpWithoutScratch, TestTurnExecArgsPointTMPDIRAtScratchWhenDeclared, TestTurnExecArgsKeepTMPDIRAtTmpWithoutScratch)
- **WHEN** an `rw` run's job declares `[dev] scratch_mib`; one that does not; either run's container executes a turn
- **THEN** the container's own create sets `TMPDIR` and `GOTMPDIR` to `/scratch`; to `/tmp`; the turn's own exec carries the same value as the create it runs inside

#### Scenario: A test author writes them (step10: TestTestAuthorRunMayChangeTheRepoProtectedPaths)
- **WHEN** an `rw-main` run whose job sets `writes_protected_paths` edits a file under a protected entry and adds one; a run without it makes the same change
- **THEN** the published job lists no protected path and the run succeeds recording both files; the other fails `permission_violation`

### Requirement: The harvest refuses before it records
Before writing any object the harvest SHALL refuse a tree changing more paths or bytes than its limits allow (`harvest_refused`, `limit`); then, over the run's own change, a gitlink it records (`harvest_refused`, `gitlink`) or a protected path (`permission_violation`, `protected`), naming the path. Its commit's parent SHALL be `dev.base`. The run's own change is defined by "A path is the run's change only against start and main". A refused harvest creates no out ref; GC prunes what it wrote.

#### Scenario: Limits (harvest: TestHarvestLimitsStopBeforeAnyObjectIsWritten)
- **WHEN** a tree changes more paths than `max_changed_files`, holds one file over `max_file_bytes`, or changes more than `max_changed_bytes` together
- **THEN** `harvest_refused` with reason `limit`; the clone's object count is unchanged and no ref exists

#### Scenario: Gitlinks (harvest: TestHarvestRefusesGitlinks)
- **WHEN** the tree gains a nested repository, fills a tracked gitlink with another commit, or replaces a tracked file by a nested repository
- **THEN** `harvest_refused` with reason `gitlink` naming that path, no out ref and no output

#### Scenario: Protected paths (harvest: TestHarvestRefusesAChangedProtectedPath)
- **WHEN** a run changes a file under a protected prefix, edits a component match nested deep or renames the parent of a protected path; edits a namesake of the anchored entry `docs/` below the root
- **THEN** `permission_violation` with reason `protected` naming the protected path, no out ref and no output; the namesake's edit is recorded

#### Scenario: Protected paths after a conflict return (step10: TestAReturnedRebaseOverMainsProtectedEditLands, TestAReturnedImplementsOwnProtectedChangeIsStillRefused, TestAReturnedRebaseOverMainsAndTheTestAuthorsProtectedEditsLands, TestAReturnedImplementsOwnHunkInAFileMainAndTheTestAuthorChangedIsRefused)
- **WHEN** an integrate conflict returns to implement, main's commit changed a protected path (the test author may have changed it too, on other lines) and the run leaves the start commit's protected files alone; or the run also changes a protected path itself
- **THEN** the first run succeeds and its change lands; the second fails `permission_violation` with reason `protected`, or, where its outcome's rule returns protected edits, hands them on; earlier protected task work kept in the tree (write_tests' tests) is not refused

#### Scenario: A resolved conflict return lands (step10: TestAConflictReturnThatResolvesADocsLineLandsOnTheNextIntegrate, TestASecondConflictOpensAFailureGate)
- **WHEN** an integrate conflict returns to implement and the run resolves the marked lines its own way
- **THEN** its output is recorded on main's commit the conflict named and the next integrate merges from that commit: it lands on that commit or a newer main that leaves the lines alone, and conflicts only on a newer main that edits them

#### Scenario: A protected edit after a conflict return (harvest: TestHarvestRefusesOrReturnsEditsPastTheStart; step10: TestAConflictReturnStartsOnMainWithTheChangeApplied, TestAnImplementersProtectedEditGoesToTheTestAuthorWhoAppliesIt)
- **WHEN** the run after a conflict return resolves its markers and also edits a protected path
- **THEN** it ends `protected_edit` with the diff against its start as evidence and its resolution as its output on main's commit, not `permission_violation`

### Requirement: Sensitive paths named at merge
A harvest commit SHALL end with one `Faro-Sensitive: <path>` trailer per path it changes that matches a sensitive entry, matched as a protected entry is: Faro's `.github/`, `.gitattributes`, `.gitmodules`, `.envrc`, `.vscode/`, `.devcontainer/`, then its CLI's own (Claude: `.claude/`, `.mcp.json`). A sensitive change never refuses the harvest.

#### Scenario: Named, never refused (harvest: TestHarvestNamesChangedSensitivePaths; step10: TestRwRunRecordsItsTreeAsOneCommit)
- **WHEN** a run edits a workflow under `.github/`, adds a nested `.envrc` and edits a source file
- **THEN** the run succeeds; its commit holds every change and its message ends with one `Faro-Sensitive` trailer for each sensitive path, in git's path order, and none for the source file

### Requirement: The commit is scanned before its ref
The harvest SHALL scan its commit, written but not yet referenced, through a `SecretScanner` port whose adapter runs the configured `gitleaks`, inline allow comments ignored: `gitleaks git` over base..commit in Faro's clone and `gitleaks stdin` over the message, which `gitleaks git` never reads. Exit 0 of both is clean; the leak code with a finding in the redacted report is `secret_in_output`; a leak code with none, a missing scanner or any other answer SHALL fail the harvest, `protocol_error`.

#### Scenario: Secrets (harvest: TestHarvestRefusesASecretInContentOrMessage; step10: TestRwSecretRefusalNamesFileLineAndRuleOnTheEndAndTheGate)
- **WHEN** a private key block is in a changed file; in the commit message
- **THEN** `secret_in_output` with reason `secret`; no out ref and no output
- **AND** each finding is named by file (empty for the message), start line and rule in the refusal, the end's validator errors, the failure gate's context and question and the retried run's inputs, never by the match or the secret
- **AND** X-60 residual: a transformed or split secret, one no gitleaks rule matches, the bytes a checkout's own `.gitattributes` converts on record and a range git cannot read, which gitleaks reports clean, pass the scan; the owner's pre-push gitleaks hook is the second layer

#### Scenario: No working scanner (harvest: TestHarvestFailsLoudlyWithoutAWorkingScanner; step10: TestRwHarvestFailureRecordsItsReason)
- **WHEN** no scanner is given; the executable is missing; it exits with a status but 0 and its leak code, gitleaks' default leak code 1 among them; the port fails; the run directory holding the scratch path is missing
- **THEN** an error that is no refusal and no out ref; the run ends `failed(protocol_error)` with no output

### Requirement: Run paths under resolved roots
`faro serve` SHALL make `run_root`, `workspace_root`, `temp_root` and `cache_root` and resolve their links once at load. Paths SHALL derive from the stage-run id `<hex>` (32 hex digits): `run_root/runs/<hex>/` (`0700`), `workspace_root/<hex>/`, unit `faro-R<hex>.service`, `TMPDIR` a new `t…` dir in `temp_root` marked `.faro-owner`; Prepare SHALL never take a dir another run's marker names, and a temp dir it cannot make SHALL end the run `spawn_error`.

#### Scenario: Linked roots (step8: TestRunUnderSymlinkedRootsUsesTheResolvedPaths; daemon: TestGCRemovesThroughSymlinkedRoots)
- **WHEN** the three roots are links
- **THEN** a run succeeds under their targets, GC later removes it there, and the links stay

#### Scenario: A linked cache root (deploy: TestResolveRootsResolvesTheCacheRoot)
- **WHEN** the cache root lies under a link
- **THEN** it is made `0700` at its target and recorded as that real path, which Prepare mounts and GC sweeps

#### Scenario: R-7 Prepare cut short (step8: TestPrepareClaimsWorkspaceBeforeJobPublication, TestPrepareFailsWhenItCannotMakeTheTempDir)
- **WHEN** a crash follows the workspace and its marker but precedes `job.json`; the temp root refuses a new dir
- **THEN** `lost(daemon_restart)`, the marker kept and the retry's workspace fresh; `spawn_error` before any unit, nothing made in the run dir instead
- **AND** X-32: a crash between a temp dir and its marker leaves an empty unowned dir

### Requirement: Read-only checkouts by mount (FR-58)
Read-only stages SHALL mount their checkouts read-only, the only guard, and live checkouts SHALL stay outside the container.

#### Scenario: Read-only mount (step10: TestContainerLaunchAndRepair, TestRealprocContainerLeaseAndIsolation)
- **WHEN** a research run's container starts
- **THEN** its checkout is mounted `:ro` and no live checkout; on the host a write to it fails

### Requirement: Retention and GC from the records (FR-83, NFR-22)
Events, runs, invocations and manifests SHALL be kept. From its records GC SHALL remove the raw CLI stderr of runs ended over `cli_log_retention_days` (≥ 30) ago, never a transcript, and each workspace and temp dir of a run ended over `workspace_retention_days` ago lexically under its resolved root whose `.faro-owner` names the run, read-only ones included; a failed removal SHALL NOT stop the others, and GC then fails `unavailable` with its counts.

#### Scenario: GC (daemon: TestGCFromTheCLI)
- **WHEN** runs ended inside and past each retention; another run's temp dir
- **THEN** only expired stderr and owned dirs go

#### Scenario: Read-only trees (daemon: TestGCRemovesReadOnlyTreesWithoutFollowingLinks)
- **WHEN** an expired workspace and temp dir hold `0555` dirs, `0444` files and links to a dir and a file outside and to nothing
- **THEN** both go; each link target keeps its content and mode

#### Scenario: A failed removal (daemon: TestGCContinuesPastAFailedRemoval, TestGCCountsEachRawLogItCannotRemove)
- **WHEN** an expired workspace cannot be unlinked from its parent; a read-only run dir holds expired logs
- **THEN** all else goes and the parent keeps its mode; `unavailable`, counting what went and each path left, the log naming each

#### Scenario: Outside its root (daemon: TestGCLeavesAPathOutsideItsRoot)
- **WHEN** a recorded workspace leaves its root through `..`
- **THEN** it stays, counted neither removed nor failed

### Requirement: Transcripts are kept for good
When a run's end commits, Faro SHALL keep its native transcript and each invocation's stdout as zstd objects `<server.transcripts_dir>/<sha256[:2]>/<sha256>.zst` (default `<state_dir>/transcripts`), named by the digest of the uncompressed bytes the records keep: a file under the run dir moves, a CLI's shared one (ADR 0033) is copied and stays. GC SHALL never remove them. The host backup SHALL name this directory.

#### Scenario: Stored at the end (step9: TestCollectionMovesTheNativeTranscriptIntoTheStore, TestCollectionStoresStdoutOfARunWithoutATranscript; codex: TestCodexCollectionCopiesTheRolloutIntoTheStore; transcripts: TestStoreMovesARunFileIntoAnObjectNamedByItsDigest, TestStoreRefusesBytesThatDoNotMatchTheirDigest)
- **WHEN** a run ends with a native transcript under its run dir; a Codex one under its account's home; bytes that fail their digest
- **THEN** the report points at the object, digest and offsets as they were, stdout moved and stderr left; the rollout copied; no object and the file left

#### Scenario: GC keeps them (daemon: TestGCKeepsEveryTranscript)
- **WHEN** GC runs past `cli_log_retention_days` over runs with transcripts, stdout and store objects
- **THEN** only stderr goes

### Requirement: Earlier transcripts move into the store
`faro maintenance migrate-transcripts` SHALL move every ended run's recorded transcript and stdout into the store (one outside the run dir copied), point the run's `transcript_ref` at its object and count the files by outcome and the bytes saved; a file failing its digest SHALL stay and fail the command `unavailable`.

#### Scenario: Migration and reading (daemon: TestMigrateTranscriptsMovesEndedRunsIntoTheStore, TestMigrateTranscriptsLeavesAFileThatNoLongerMatches, TestStageRunTranscriptRefusals; transcripts: TestStoreReadKeptFallsBackToObject)
- **WHEN** runs ended before the store migrate, twice; a file was rewritten; a run has no transcript
- **THEN** reads give the same bytes before and after and the second run moves nothing; each file counts as migrated, already stored, missing or failed, the rewritten one failed and named in the log; `not_found`

### Requirement: Transcripts are normalized
`faro maintenance normalize-transcripts` SHALL store, for each ended agent run whose CLI has a normalizer, one `faro.transcript.v1` document of its invocations as an object and record it on the run with the normalizer's version, making it again when that version changes; native files SHALL stay and nothing SHALL be normalized when a run ends. `faro transcript show <stage-run>` SHALL read it, or with `--native` the CLI's own bytes.

#### Scenario: Normalizing (daemon: TestNormalizeTranscriptsAdaptersAndCounts; claudecli: TestNormalizerConforms; codexcli: TestNormalizerConforms; agycli: TestNormalizerConforms)
- **WHEN** runs of each normalized CLI and of an unregistered one are normalized, twice, then after a version bump
- **THEN** each document is strict and canonical, ordered by invocation, with turn usage adding up to the runner's own reading; the second run counts all `current` and the unregistered CLI `native_only`; only the bumped CLI is made again
- **AND** a line a normalizer cannot read is counted in `skipped_lines`, never failing it

#### Scenario: Unreadable and unwritable (daemon: TestNormalizeTranscriptsMissingAndFailed)
- **WHEN** a stdout is gone or fails its digest; the store cannot be written
- **THEN** the run stays unnormalized and counts `missing`; `failed` fails the command `unavailable` with its counts

#### Scenario: Reading (daemon: TestTranscriptShowPagingJSONNativeAndRefusals, TestBackupIncludesNormalizedIndexAndStoreIsDurable)
- **WHEN** a transcript is shown by page, as `--json`, as `--native [--inv N]` and for a run with none normalized; the backup runs and GC passes retention
- **THEN** 50 messages and `page N/M` with tool parts cut to 200 runes; the stored document; the raw bytes, never ones failing their digest; `not_found` naming `--native`; the index is in the backup and the object stays

### Requirement: One rootless container per run on the default network
Every agent run and its repair SHALL use one fresh rootless Podman container `faro-<run hex>` inside the lease unit: non-root, no capabilities, no new privileges, a read-only image the job names (its stage's `[images.<key>]` row, pinned by digest) and never pulled (`--pull=never`), bounded tmpfs and Podman's default rootless network, as the owner's own agents have; launch SHALL fail if isolation or placement is unverified.

#### Scenario: Mount allowlist (step10: TestContainerLaunchAndRepair)
- **WHEN** a run's container starts
- **THEN** it mounts only the checkout (per stage permission), `<run dir>/cli` read-write with `skills` read-only and, for an `rw-main` run, its job's `dev.launch`; `job.json`, `result.json`, `exit.json` and `exec.json` go only over `podman exec`

#### Scenario: Unverified isolation (step10: TestContainerRefusesUnverifiedIsolation)
- **WHEN** Podman is rootful, runs another OCI runtime or answers unreadable facts; the image is unpinned; the stale container cannot be removed; placement is outside the lease
- **THEN** launch fails and no agent turn runs

#### Scenario: The job's image (step10: TestContainerLaunchesTheJobsImage)
- **WHEN** two jobs name different digest-pinned images; a job's image is not pinned by digest
- **THEN** each container launches its own job's image; launch fails before any container command

#### Scenario: Never pulled (step10: TestContainerNeverPulls)
- **WHEN** a run's container is created
- **THEN** its `create` or `run` passes `--pull=never`

An MCP server of an `agent.run` task SHALL be reached over that same network: a server on the host by the name `host.containers.internal`, which Podman's rootless default network resolves, and Faro adds no route or proxy for it.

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

### Requirement: Faro ships its images
Faro SHALL ship, as a build directory under `images/` listed in `images/images.toml`, each image a shipped declaration or its own repo contract can name, every image but `agent` built from the agent image. The Go toolchain image SHALL carry every tool Faro's own `make check` runs, each download checked against its publisher's digest, and Faro's repo contract SHALL develop Faro there. The video image SHALL have its browsers on fixed paths its ENV names, outside HOME.

#### Scenario: Image manifest (deploy: TestImageManifestCoversEveryShippedImageKey, TestImageManifestDirectoriesStayUnderImages)
- **WHEN** the shipped declarations and Faro's repo contract are read with the manifest
- **THEN** `agent` and `go` each have a row whose directory holds a Containerfile, and every image but `agent` starts `FROM ${AGENT_IMAGE}`

#### Scenario: Faro on its toolchain (deploy: TestFaroDevelopsItselfOnTheGoToolchain, TestToolchainImagePinsTheGatesTools)
- **WHEN** `faro-contract.toml` is read as Prepare reads it; the Go image's downloads are compared with the gate's versions and the publishers' digests
- **THEN** toolchain `go`, `make check`, `acceptance`, `tools`, `testdata` and `contracts` protected, 4096 MiB scratch; Go, sqlc and go-arch-lint match `go.mod` and `scripts/check.sh`, and every download, gitleaks, Node and `@fission-ai/openspec` included, is checked against its publisher's digest
- **AND** the check stage's container, which has no podman, systemctl, systemd-run, busctl, hostres or user bus, runs `make check` on every task, so a test that needs one fails there

#### Scenario: Toolchain built on the host (deploy: TestDeployerBuildsTheToolchainThatRunsFarosGate)
- **WHEN** on the host, under `realproc`, the deployer's build runs per the manifest and the gate tests that need gitleaks and a private bus run in the Go image, confined as a check container
- **THEN** every row builds; the image runs each gate executable at the gate's versions, and those tests pass

#### Scenario: Browsers baked into the video image (deploy: TestVideoImageBakesItsBrowsersAtFixedPaths, TestDeployerBuildsTheVideoToolchain)
- **WHEN** the video Containerfile is read; under `realproc` the built image runs as a check container offline, before anything makes HOME
- **THEN** the HyperFrames chrome-headless-shell, the agent image's, is unpacked at a path holding `HF_CHROME_VERSION`, outside HOME, `/scratch`, `/tmp` and `/opt/video-home`, and an ENV variable names it; Playwright's is `$PLAYWRIGHT_BROWSERS_PATH/chromium_headless_shell-<PW_CHROME_REVISION>` with `PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1`; on the host both are present and executable
- **AND** each archive is checked against its recorded digest at build, and a version the image lacks fails at first use rather than downloading into HOME

### Requirement: Protected outputs match exactly
For each protected output its job carries, an `rw-main` run's Prepare SHALL publish as `dev.protected_exact` every path `git diff --no-renames --name-only <base> <commit>` names in Faro's clone, and the harvest SHALL refuse a change to such a path, comparing the whole path and never one component, as `permission_violation` with reason `protected`; a same-named path elsewhere stays ordinary work.

#### Scenario: Exact paths (harvest: TestHarvestRefusesAnExactProtectedPathOnly; step10: TestRwRunRefusesAChangeToAProtectedOutput)
- **WHEN** a protected output added a nested test file and a root one; a run edits the nested file; deletes the root one; adds a same-named file in another directory and, at the root, one named like the nested file, and edits other files
- **THEN** the published job lists exactly both paths; `permission_violation` naming that path, with no out ref and no output; the same; the run succeeds and records every change

### Requirement: A read-only git credential in dev containers
With `[dev] git_read_token_file` set, an `rw-main` or check run's Prepare SHALL publish in `dev.launch` that file mounted read-only at `/faro/git-read-token` and container variables naming a git credential helper, scoped to `git_read_url`, that reads it there, plus the toolchain's `private_env` holding the private prefixes; the container runtime SHALL add exactly `dev.launch`, and the token SHALL reach no argv, variable, record, log or tree.

#### Scenario: Today's argv (step10: TestDevContainersKeepTodaysArgvWithoutCredentialOrCache)
- **WHEN** neither a read token nor a toolchain declaring a variable is configured and an `implement` run and its check run
- **THEN** both creates are the argv before dev containers took host facts plus the lease's thread variables alone, the check's exec is that argv unchanged, and neither job carries `git_read` or `toolchains`

#### Scenario: The credential (step10: TestDevContainersCarryTheReadCredentialWhenConfigured, TestNoPrivateVariableWithoutPrefixes)
- **WHEN** a token file and two private prefixes are configured and the toolchain row names `GOPRIVATE`; the prefixes are empty
- **THEN** both containers are today's plus the token mount, `GIT_CONFIG_COUNT` with its pairs and `GOPRIVATE` comma-joined, set on the container before its image, the check's exec unchanged; git there serves the token for `github.com` and nothing for another host; no argv, run file, stored row, log line or harvested commit holds the token; no `GOPRIVATE`
- **AND** X-62 residual: the agent, the check and every dependency they run can read the token and every repository it reaches (owner, 2026-12-05); the token's own scope keeps it read-only, and a push stays a host-side Faro step with the host's credentials

#### Scenario: On the host (step10: TestRealprocPrivateModuleDownloadsWithTheReadCredential)
- **WHEN** under `realproc`, the launch a real Prepare publishes with the owner's token and a module cache runs `go mod download` of a private module in the real Go toolchain image, confined as a check container; then without the credential
- **THEN** the download succeeds into the shared cache and no output holds the token; without it, it fails

### Requirement: A dev container's parallelism equals its lease's cpu tokens
Every `rw-main` agent and check container SHALL get through `dev.launch` its job's `capacity.cpu_tokens` as `HOSTRES_CPU` and, as `OMP_NUM_THREADS`, `OPENBLAS_NUM_THREADS`, `MKL_NUM_THREADS` and `NUMEXPR_MAX_THREADS`, `max(cpu_tokens, 1)`, then its toolchain row's `thread_env` variables with `{threads}` replaced by that maximum. The owner sizes parallelism through the stage's capacity class (`agent`, `check`).

#### Scenario: The budget (step10: TestDevContainersCarryTheLeaseThreadBudget, TestAToolchainWithoutThreadEnvGetsOnlyTheGenericThreadVariables; deploy: TestValidateRefusesAMalformedThreadEnv)
- **WHEN** the agent class holds 4 cpu tokens and the check class 1, then the reverse, with the Go row declaring `GOMAXPROCS` and `GOFLAGS`; a check stage names a row declaring nothing; a `thread_env` repeats a name or names `HOSTRES_CPU`
- **THEN** each container's create adds the launch before its image, with the generic variables, `GOMAXPROCS` and `GOFLAGS` of `-trimpath -p=N` for its own class's N; the other row's container gets the generic variables alone; config load refuses the bad entry naming `thread_env` and the variable
- **AND** a `thread_env` name is a valid variable name given once, never a generic thread variable, the row's `private_env` or one of its `caches` envs; a bigger class means fewer concurrent runs and each faster; CPU weight comes from the hostres lease slice, never a quota

### Requirement: Host mounts, /dev/shm and disk scratch per image row
An `[images.<key>]` row's `mounts` SHALL be mounted read-only into every `rw-main` agent and check container on it, each at its target with its `env` set to that target; `shm_mib` SHALL add a writable `/dev/shm` tmpfs of that size; `scratch = "disk"` SHALL mount a fresh per-run host directory at `/scratch` instead of the tmpfs, removed when the run ends. A source that is no directory refuses config load and ends the run `failed(toolchain_missing)` before its container.

#### Scenario: Mounts and scratch (step10: TestDevContainersOnAnImageWithMountsGetThemReadOnly, TestShmAndDiskScratchFollowTheImageRow, TestAMissingMountSourceFailsTheRunBeforeItsContainer; deploy: TestValidateRefusesAMalformedImageMount)
- **WHEN** the video row mounts a models directory at `/opt/video-models` with `ENGINE_MODELS_DIR` and a checkout at its own path, sets `shm_mib = 64` and `scratch = "disk"`; a source is removed; a target lies in `/tmp` or a mount is writable
- **THEN** each container's create adds the read-only mounts, the variable, `--tmpfs /dev/shm:size=64m,mode=1777` and an empty `0700` scratch directory outside the workspace at `/scratch`; the removed source fails the run before podman, and config load refuses the bad row naming `mounts`

### Requirement: One module cache per toolchain
An `[images.<key>]` row's `caches` SHALL give every `rw-main` and check container running that row, the one its job's `dev.toolchain` names (a check stage's own image key, set by core, else the repo toolchain), each `<cache_root>/<key>/<dir>`, made `0700` by Prepare, mounted read-write at the same path in order with its `env` set to it through `dev.launch`; each SHALL be shared by every run on that row and kept across restarts; a row without `caches` gets none.

#### Scenario: Shared cache (step10: TestToolchainCacheIsSharedAcrossTasksAndRestarts)
- **WHEN** the build row caches `GOMODCACHE` in `gomod` and a task runs `implement` and its check; a file is added to the cache; a second task runs on a new writer, worker and Podman
- **THEN** both containers of each task mount `<cache_root>/build/gomod` read-write and set `GOMODCACHE` to it, with no credential; the second task mounts the same directory and finds the file
- **AND** X-63 residual: concurrent runs share the cache through the toolchain's own locking (Go's module cache is safe for concurrent use), and a run that edits an extracted module there changes what later runs on that toolchain build with until GC empties it

#### Scenario: Several caches (step10: TestEveryCacheOfAToolchainIsMountedReadWrite)
- **WHEN** the build row caches `GOMODCACHE` in `gomod` and `GOCACHE` in `gobuild`, with a read token configured
- **THEN** both start jobs carry both caches resolved under `<cache_root>/build`; each container mounts the token, then both caches read-write in that order, sets each env to its directory, and both directories are `0700`

#### Scenario: A check's own image (step10: TestACheckImageGetsItsOwnRowsFacts)
- **WHEN** a check stage names the node row, the repo toolchain being the build row, each with its own digest; both sharing one digest
- **THEN** the check's start job names `node` as `dev.toolchain`, and its container gets the node cache and variable alone, no `GOMODCACHE` or `GOPRIVATE`; the implement container keeps the build row's

### Requirement: GC bounds the module caches
GC SHALL empty `<cache_root>/<key>` of each row with `caches` whose regular files, every cache of the row counted together and counted without following a link, exceed `maintenance.toolchain_cache_max_mib`, and only inside the exclusive cache-trim window; anything else under the root stays.

#### Scenario: Over its bound (daemon: TestGCEmptiesAToolchainCacheOverItsBound, TestMaintenanceChangesNoModeByPath)
- **WHEN** with no run live, the go row's two read-only caches, each under a 1 MiB bound and together over it, link to a file and a read-only directory outside, a node cache is under it and a directory no row names is over it; gc runs twice
- **THEN** only the go cache is emptied, `caches_trimmed` 1 with its bytes freed and nothing failed; both link targets keep content and mode; the second gc trims nothing; `maintenance` changes no mode or owner through a path

#### Scenario: A removal that fails (daemon: TestGCCountsOnlyWhatItRemoved)
- **WHEN** the over-bound cache directory itself is `0555` and holds a file
- **THEN** that file stays and the directory keeps its mode; GC fails `unavailable` counting the failure, no cache trimmed and in `bytes_freed` only the bytes gone

#### Scenario: A live run (daemon: TestGCLeavesCachesWhileARunIsLive)
- **WHEN** a cache is over its bound while a stage run is running; then that run has ended
- **THEN** gc leaves it whole, the pass logged skipped rather than failed; gc empties it

### Requirement: The cache trim runs in an exclusive window
The cache trim SHALL open its window only when no stage run is starting, running or stopping, and while it is open the scheduler SHALL admit no waiting execute or check run; both are checked through the one admission gate the engine and GC share. A stage run already active SHALL leave the sweep skipped that pass, not failed.

#### Scenario: A live run skips the trim (daemon: TestGCEmptiesAToolchainCacheOverItsBound)
- **WHEN** a dev stage run is active and a cache is over its bound
- **THEN** gc reports the sweep skipped, not failed, and the cache is unchanged

### Requirement: The cache trim changes and counts only what it removed
Inside the window GC SHALL change a mode only of a directory it removes, only through a descriptor opened without following a link, and never the mode of a directory whose removal it could not finish; `bytes_freed` SHALL count only files it removed and `caches_trimmed` a cache only once empty.

#### Scenario: Links are not followed (daemon: TestMaintenanceChangesNoModeByPath)
- **WHEN** an over-bound cache links to a read-only file and directory outside it
- **THEN** both link targets keep content and mode and `bytes_freed` counts only removed files

### Requirement: The harvest names test weakening
The harvest SHALL record with an output `test_weakening`, at most 200 items in path order, from the run's own change, and SHALL record the tree as without it: the note is information, never a refusal. It SHALL parse Go with its own parser and scan other languages by lines, never by a regular expression.

#### Scenario: What the change did to the tests (harvest: TestHarvestNamesWhatTheChangeDoesToTheTests, TestHarvestOfAChangeThatKeepsTheTestsNamesNoWeakening)
- **WHEN** a change deletes a test file and a Go test, adds a Go, pytest and vitest skip, cuts a test file's assertions from three to one and edits a Makefile's `go test` flags, beside a code edit and a new test; another only edits code and adds a test
- **THEN** the output lists exactly the first group's items in path order, naming the Go tests, and the second records none

### Requirement: A harvest ignores the repo's ignore rules for its own marker
The harvest and an integrate snapshot SHALL succeed whatever the repo's ignore rules say about Prepare's owner marker or a snapshot's excluded paths, and SHALL never record them. A harvest that fails without refusing the tree, but for a killed git step, SHALL end its run `protocol_error` with one validator error `{path: "", keyword: <step>}`, `<step>` being `scanner` or the failed git subcommand, and a signature that digests the step.

#### Scenario: A repo that ignores the owner marker (harvest: TestHarvestSucceedsInARepoThatIgnoresTheOwnerMarker, TestHarvestOfAnUnchangedTreeInARepoThatIgnoresTheOwnerMarker, TestSnapshotInARepoThatIgnoresWhatItLeavesOut)
- **WHEN** a `.gitignore`, an anchored or pattern rule or the clone's `info/exclude` ignores `.faro-owner`
- **THEN** the harvest records the agent's files alone; an unchanged tree is still `no_change`

#### Scenario: A harvest failure names its step (step10: TestRwHarvestFailureRecordsItsReason)
- **WHEN** no scanner is configured, or the run's out ref already exists
- **THEN** the run ends `failed(protocol_error)` with validator error keyword `scanner`, or `update-ref`, and the two signatures differ

### Requirement: Task input files in the turn
A run of a task with input files SHALL find each, its bytes checked against the manifest's `sha256`, read-only at `<workspace>/inputs/<name>`, its prompt naming every one after the brief by that absolute path, whatever the turn's directory; no host directory SHALL be mounted for them, and a file missing or changed in the task's input dir SHALL end the run `failed(spawn_error)` before any container.

#### Scenario: Inputs reach the turn (step10: TestAgentRunInputsAreFilesTheTurnReads)
- **WHEN** a task carries a binary file and a text file; then one file of its input dir is changed
- **THEN** the run's workspace holds both, read-only, with their bytes, the prompt names both after the brief and no container mount is an input dir; the second run fails `spawn_error` with no container

### Requirement: GC removes a closed task's input files
GC SHALL remove a task's input dir under `<run_root>/inputs/` once the task closed over `workspace_retention_days` ago, read-only files included, and keep the dir of an open task or one closed more recently.

#### Scenario: Input GC (daemon: TestGCRemovesAClosedTasksInputFiles)
- **WHEN** gc runs over input dirs of a task closed 10 days ago, one closed a day ago and an open task, with a 3-day retention
- **THEN** only the first is gone

### Requirement: A conflict return starts rebased
An `rw-main` job whose input is an integrate `conflict` or `conflict_protected` SHALL carry `dev.rebase` `{onto, from}`. Prepare SHALL put every commit its checkout commit holds that `onto` does not on `onto` by a three-way merge, conflicted files holding conflict markers, as one start commit on `refs/faro/start/<run hex>`, publishing `dev.base` as `onto` and `dev.start`; a conflicted path the job protects SHALL end `rebase_conflict` before any container, opening a failure gate at once.

#### Scenario: Started on main (worker: TestAConflictMergeMarksOnlyTheConflictedLines; step10: TestAConflictReturnStartsOnMainWithTheChangeApplied)
- **WHEN** an integrate conflict returns to implement on a change that edits one line main also edits and another main leaves alone
- **THEN** the run's workspace is at the start commit, whose parent is the conflict's main, holding the untouched edit as the change made it and conflict markers on the shared line; the published job names that main as `dev.base` and the start commit as `dev.start`

#### Scenario: A protected conflict (step10: TestAConflictInAProtectedPathFailsBeforeAnyContainer)
- **WHEN** main and the task's test author edited the same lines of a protected test
- **THEN** `failed(rebase_conflict)` with no container, output or ref, and a failure gate at once; main and the task's outputs unchanged

#### Scenario: A protected conflict goes to the stage that writes protected paths (step10: TestAConflictOnAProtectedPathGoesToTheTestAuthorWithItsMarkers, TestAConflictOnOrdinaryPathsStillGoesToImplement)
- **WHEN** main and the test author edited the same line of a protected contract, and in another task main and the change edited the same line of the program, under `dev.repo` v12
- **THEN** the first integrate ends `conflict_protected` naming the contract and `write_tests`, which writes protected paths and so protects none, runs rebased onto main with the markers in its workspace; its resolution lands as one commit on main; the program's conflict ends `conflict` and returns to `implement`

#### Scenario: Start refs go with their run (step10: TestStartRefsGoWithTheirRun)
- **WHEN** a rebased run ends, succeeded or failed, and its task closes
- **THEN** GC removes its start ref as it does its out ref

### Requirement: The harvest applies the outcome's tree policy
An `rw-main` run's harvest SHALL apply the `tree_policy` its job resolved for the result's outcome: `changed` refuses an unchanged tree (`harvest_refused`, `no_change`) with nothing written; `unchanged` refuses a changed one `invalid_output` before any commit or ref and records nothing otherwise; `any` records only a changed tree; `empty_commit` records an unchanged tree as an empty commit on the checkout.

#### Scenario: Each policy (harvest: TestHarvestTreePolicies; step10: TestNoTestsOnAnUnchangedTreeRunsImplement, TestNoTestsWithAChangedTreeIsRefused, TestTheWorkerAppliesTheJobsRulesWithoutTheDeclaration)
- **WHEN** a harvest runs once per policy on an unchanged and on a changed tree; the author ends `no_tests` unchanged and changed; `implement` ends `rerun` changed; `done` unchanged on a first run
- **THEN** `changed` refuses the unchanged tree with the clone's object count unchanged; `unchanged` refuses the changed tree with no ref; `any` records only the changed tree; `empty_commit` records both, the unchanged one as a commit whose tree is the checkout's; `no_tests` unchanged succeeds with no output and `implement` runs; the changed `no_tests` and `rerun` fail `invalid_output`, the ladder's one retry refused alike opening the failure gate; `done` is `no_change`

#### Scenario: Outcomes no shipped declaration has (step10: TestTheWorkerAppliesTheJobsRulesWithoutTheDeclaration)
- **WHEN** a declaration's `implement` may end `adopt` (`empty_commit`) or `keep` (`unchanged`), and ends `adopt` unchanged, or `keep` on a changed tree
- **THEN** `adopt` records an empty commit on the tests that the check passes on; `keep` fails `invalid_output` with no output

#### Scenario: A tests-only task (step3: TestStartJobCarriesTheResolvedOutcomeRules, TestTestsAcrossAGateAreNoReturn; step10: TestTheWorkerAppliesTheJobsRulesWithoutTheDeclaration)
- **WHEN** `implement` ends `done` unchanged right after the tests, or after tests written across a question
- **THEN** its output is an empty commit on the newest tests output, the check passes on it and no job names a return

### Requirement: A protected edit is handed on by declared rule
A run whose outcome's rule says `protected_edit = "return"` SHALL NOT fail on an edit of a path the harvest protects: the harvest leaves every such edit out of its commit and the worker stores `faro/result.protected-edit.v1`, routing key `protected_edit`, in place of the agent's result, holding that result, the edits' paths and their diff. The declaration's `protected_return` edge routes it. A rule without `return` keeps the tree for the owner (A protected refusal keeps its tree).

#### Scenario: Unchanged tree after an answer (step3: TestTestRightKeepsTheTestsAndRunsImplementFresh, TestQuestionDuringAReturnKeepsItOutstanding; step10: TestFixedTestReachesTheCheckThroughAnUnchangedDone)
- **WHEN** the run after an answer ends `done` without changing its tree, after fixed tests, after `test_right`, and after a question during the return
- **THEN** each output is one commit on the checkout with the checkout's tree under the run's out ref, and the check passes on that commit

#### Scenario: A protected edit is handed on (worker: TestAProtectedEditKeepsTheAgentsResultAndCarriesItsDiff; harvest: TestHarvestDropsEveryProtectedPathWhenTheRuleReturns, TestHarvestOfAProtectedEditAloneRecordsAnEmptyCommitWithTheDrop; step10: TestAnImplementersProtectedEditGoesToTheTestAuthorWhoAppliesIt, TestTheTestAuthorMayRefuseAHandedProtectedEdit, TestApproveProtectedLandsTheEditWithTheCode)
- **WHEN** an implementer ends `done` with its code and an edit of a protected contract, test or both, and the author applies the change or refuses it with an unchanged `done`; under a rule that returns none the same edit
- **THEN** the run succeeds on `protected_edit` with no gate, its output holding the code alone, the diff taken against the run's start and the rest of the tree kept, and the author's job carries the diff and the implementer's own result; the next `implement` continues from the author's tree, its unchanged `done` an empty commit the check passes; the other rule fails `permission_violation` naming the contract, with no output and its tree kept as a partial

#### Scenario: Bounds of the result (worker: TestALongProtectedDiffIsCutAndSanitised, TestNoHandoffWhereTheRuleReturnsNone, TestAProtectedEditNoResultCanCarryIsRefusedAndItsOutRefGoes; step10: TestAnOversizedProtectedDiffIsCutAndMarked)
- **WHEN** the protected diff is longer than 16384 characters or holds control characters and invalid bytes; the rule returns nothing; more paths changed than the schema holds
- **THEN** the diff is cut to its first 16384 characters, sanitised and marked `truncated`; the edit is kept for the owner; the one too wide for the result is refused `permission_violation`, whose out ref goes

#### Scenario: Every protected path (harvest: TestDropProtectedDropsATestAndAContract)
- **WHEN** the run changes a test under a protected output's exact path and a contract under a protected prefix
- **THEN** both leave its commit and its diff, in git's order

#### Scenario: Tests kept means unchanged (step3: TestStartJobCarriesTheResolvedOutcomeRules; harvest: TestHarvestTreePolicies; step10: TestNoTestsWithAChangedTreeIsRefused)
- **WHEN** the returned author edits a protected test and ends `test_right`
- **THEN** `failed(invalid_output)` with no output and no out ref, behind a failure gate, and no `implement` run follows

### Requirement: A harvested run's workspace goes with its end
Once the writer commits an `rw-main` run's end, whatever its harvest decided, the worker SHALL remove the run's workspace and temp dir, each only when lexically under its root with a `.faro-owner` naming the run, unless the run's task holds an open gate on that run; those SHALL go once the gate is answered or the task ends. The run dir and out ref SHALL stay; GC past `workspace_retention_days` still sweeps what is left.

#### Scenario: At its end (step10: TestHarvestedRunsWorkspaceGoesOnceItsEndCommits)
- **WHEN** an implement run records its output and a check stage follows
- **THEN** its workspace and temp dir are gone when its end commits, before the check starts; the check passes on its output, and its run dir and out ref stay

#### Scenario: Under an open gate (step10: TestGatedRunKeepsItsWorkspaceUntilTheGateIsAnswered, TestGatedRunsWorkspaceGoesWhenItsTaskEnds)
- **WHEN** a refused harvest is retried by the ladder, the retry's refusal opens a failure gate on it, and the owner answers `retry` or `cancel`
- **THEN** the first run's dirs go at its end; the gated run keeps both until the answer, then they go; a later run's go at its end

#### Scenario: Another run's marker (step10: TestHarvestedRunLeavesAWorkspaceItNoLongerOwns)
- **WHEN** a run's workspace `.faro-owner` names another run when its end commits
- **THEN** that workspace stays and the run's temp dir goes

### Requirement: GC reports what it freed
GC's `bytes_freed` SHALL count the regular files of every raw log, workspace and temp dir it removes. A configured clone whose `git gc` does not finish within `timeouts.git_s` SHALL be logged by path and counted in `repo_gc_timeouts`: a warning, never a failed removal, so GC still finishes ok.

#### Scenario: A clone's git gc times out (daemon: TestGCWarnsWhenACloneGitGCTimesOut)
- **WHEN** the clone's `git gc` outlives `timeouts.git_s` while an expired run's logs, workspace and temp dir and its closed task's out ref are due
- **THEN** all of them go and GC finishes ok with no failed removal, `repo_gc_timeouts` 1 and `bytes_freed` exactly the bytes of the files removed

### Requirement: A killed Faro git step is transient
A git step Faro runs for a run, Prepare's checkout or fetch, the harvest's or an integrate fetch, that is killed by a signal or outlives its time limit (but a Prepare fetch or clone over `git_fetch_s`, which stays `git_fetch_timeout`) SHALL end the run `failed(transient)` with a signature of its own run, so the ladder retries the stage at each `retry.transient_backoff_s` step and gates only after the last; a git step that exits with a status SHALL keep its class.

#### Scenario: Killed until the ladder ends (step10: TestAKilledCheckoutRetriesOnTheBackoffLadderThenGates, TestAKilledIntegrateFetchRetriesOnTheBackoffLadderThenGates)
- **WHEN** with a ladder of 60 and 300 s, Prepare's checkout clone, or integrate's fetch of main, is killed on every attempt
- **THEN** each attempt fails `transient` (no container for the checkout, main unmoved), the retries are fresh and due 60 s, then 300 s, after the previous end, and only the third failure opens a failure gate with class `transient`

#### Scenario: Killed once (step10: TestAKilledHarvestStepRetriesAndTheRetryRecordsItsTree)
- **WHEN** the harvest's `ls-files` is killed after the agent's `done`
- **THEN** the run fails `transient` with no output or out ref; its retry 60 s later records the tree and the task ends `checked` with no gate

#### Scenario: A git step that exits (step10: TestAHarvestGitStepThatExitsWithAStatusGatesAtOnce)
- **WHEN** the harvest's `ls-files` exits 128
- **THEN** `failed(protocol_error)`, a failure gate at once and no retry

### Requirement: GC keeps the output a resumed task continues from
GC SHALL NOT delete the out and start refs of a run an open resumed task's `resume.run_id` names, whatever its own task's age, and SHALL delete them in the first sweep after the resumed task has closed.

#### Scenario: The kept ref (step10: TestTheResumedOutputsRefOutlivesGCUntilTheResumedTaskEnds)
- **WHEN** a sweep runs past `workspace_retention_days` while the resumed task is queued, and again after it has ended
- **THEN** the first keeps the old output's out ref and the second deletes it

### Requirement: A path is the run's change only against its start and main
Every harvest check that reasons about what a run changed (gitlinks, protected paths and outputs with their drop, `Faro-Sensitive` trailers, test weakening) SHALL read one rule: a path is the run's change only if the staged tree differs at it from the run's start (`dev.start`, else its base) and from current main, the commit Prepare pinned for the run. What the agent took from main by a merge, a rebase or a checkout is never its change.

#### Scenario: What the run took from main (harvest: TestHarvestLeavesOutWhatTheRunTookFromMain, TestHarvestStillJudgesTheRunsOwnChangeAfterItTookMain, TestHarvestOfARebasedRunThatTookANewerMain; step10: TestAReturnFromARedMergedCheckThatTookMainsProtectedEditLands, TestARedMergedChecksReturnedImplementsOwnProtectedChangeIsStillRefused)
- **WHEN** a run, after a red merged check or any other return, merges main that changed a protected guide, a sensitive workflow and a test, and adds a note; or also edits a protected path itself
- **THEN** the first is recorded on its base with no refusal, no `Faro-Sensitive` trailer and no weakening for main's files; the second fails `permission_violation` with reason `protected` for its own path only

### Requirement: A client's folder is the one extra writable mount
A run whose job names `paths.workdir` SHALL mount that folder read-write at its own path beside its read-only workspace and make it the turn's directory; nothing else of the host SHALL become writable. Prepare SHALL judge the folder again against the job's roots before any container and end the run `failed(spawn_error)` when it is gone, a symlink or no longer under a root; Faro SHALL never claim, harvest or remove it, so what the turn leaves there stays however the run ends.

#### Scenario: The workdir mount (step10: TestAgentRunWorkdirIsTheTurnsWritableDirectory)
- **WHEN** an `agent.run` task naming a workdir runs; another names none
- **THEN** the container binds the folder `<wd>:<wd>:rw` and the workspace `:ro`, the workdir the only writable path the first adds; the turn's `--workdir` is the folder, `Bash`, `Edit`, `Write`, `WebSearch` and `WebFetch` are pre-approved, and the prompt names the folder and each input by absolute path

#### Scenario: What the turn leaves stays (step10: TestAgentRunWorkdirKeepsTheTurnsFilesWhenTheRunFails)
- **WHEN** a turn leaves a file and its run succeeds; another ends `failed(invalid_output)`
- **THEN** the file is in the folder after each

#### Scenario: Swapped after intake (step10: TestAgentRunWorkdirSwappedForASymlinkAfterIntakeIsASpawnError)
- **WHEN** the folder is replaced by a symlink after intake
- **THEN** the run ends `failed(spawn_error)`, no container is created and the symlink's target is untouched

### Requirement: The agent image carries HyperFrames
The agent image SHALL carry what a HyperFrames turn needs on CPU and offline: Node, FFmpeg with ffprobe, HyperFrames' chrome-headless-shell with its libraries and fonts, and the HyperFrames CLI at the one pin `HYPERFRAMES_VERSION`, the version studio renders with; the video image SHALL inherit them and pin none of them.

#### Scenario: HyperFrames in the agent image (deploy: TestAgentImagePinsHyperFramesOnce, TestAgentImageBakesHyperFramesBrowserFFmpegAndNode, TestVideoImageInheritsTheAgentsPins, TestAgentImageRunsHyperFramesOffline)
- **WHEN** the agent Containerfile is read; under `realproc` its image runs as an agent container (read-only, fresh `/tmp`, keep-id, no network, a folder read-write)
- **THEN** `HYPERFRAMES_VERSION` is its one pin, named in its header; Node, FFmpeg and the browser are checked against their recorded digests, the browser unpacked outside `/tmp` and named by `HYPERFRAMES_BROWSER_PATH` and `PRODUCER_HEADLESS_SHELL_PATH`; the video image declares none of those pins; on the host `npx hyperframes --version` answers the pin, `ffprobe` runs and `npx hyperframes snapshot` writes a PNG into the folder

### Requirement: A protected refusal keeps its tree
When an `rw-main` agent run ends with edits of protected paths its outcome's rule does not return, the harvest SHALL record the whole tree, the edits included, as a partial commit on the run's out ref, every other check unchanged, and the run SHALL fail `permission_violation` with `partial_output.protected_edit {paths, diff, truncated, reason}`: the diff sanitised and cut to 16384 characters, the reason the result's summary to 4000. Evidence the schema cannot hold keeps nothing.

#### Scenario: The tree is kept (harvest: TestKeepModeRecordsTheWholeTreeWithItsProtectedEdits, TestKeepModeWithoutAProtectedEditIsAnOrdinaryHarvest; step10: TestApproveProtectedLandsTheEditWithTheCode)
- **WHEN** an implementer ends `done` with its code and an edit of a protected contract under a rule that returns none
- **THEN** the run fails `permission_violation` naming the contract with no output; its out ref survives the end and the gate and holds one commit on the base with the code and the edit; `protected_edit` names the path, its diff and the run's summary

#### Scenario: Another refusal keeps nothing (harvest: TestKeepModeStillRefusesASecretAGitlinkOrTheLimits; step10: TestAProtectedEditBesideAnotherRefusalKeepsNothing, TestRwOutRefGoesWithAFailedEnd)
- **WHEN** the same tree also holds a secret, a nested repository or more than its limits
- **THEN** it ends as before, `secret_in_output`, `harvest_refused` `gitlink` or `limit`, with no `protected_edit`, and the secret and gitlink keep no out ref

#### Scenario: Paths taken from a commit (harvest: TestOverlayTakesThePathsFromOneCommitOntoAnother)
- **WHEN** `Overlay` takes an edited, an added and a deleted path from one commit onto another
- **THEN** the tree holds each as the first commit has it and every other path as the second; no commit or ref is written

### Requirement: The owner's verdict decides a protected continuation
A partial holding `protected_edit` SHALL continue with `continuation.protected {verdict, paths}`: `approve` only when the newest answered gate on that run chose `approve_protected`, else `reject`. On `approve` Prepare SHALL publish as `dev.start` a commit holding the paths as the partial has them, on the run's start ref, and check out the partial; on `reject` it SHALL check out the partial with the paths as its start (else base) has them.

#### Scenario: The owner's verdict is executed (step3: TestApproveProtectedContinuesFromThePartialWithTheEditsApproved, TestRejectProtectedContinuesFromThePartialWithTheEditsReverted, TestTheProtectedVerdictIsTheNewestAnswerOnTheContinuedRun; step10: TestApproveProtectedLandsTheEditWithTheCode, TestRejectProtectedContinuesWithTheEditReverted)
- **WHEN** a protected gate is answered `approve_protected`, or `reject_protected` with a reason; a rejected continuation then ends at a limit
- **THEN** the approved run finds the edit in its checkout and a `dev.start` that changes only the edit, and its unchanged `done` lands one commit from the base with code and edit; the rejected run finds the edit reverted and the reason as `gate_answer`, and lands the code alone; the limit's continuation carries no verdict
