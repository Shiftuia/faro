## REMOVED Requirements

### Requirement: Run paths and ownership
**Reason**: re-added as Run paths under resolved roots: the roots are resolved once at load, Prepare makes directories below them freely and a temp dir it cannot make ends the run, so the refused links, the level-by-level creation and the temp fallback go with their scenario.
**Migration**: none.

### Requirement: Read-only checkouts (FR-58)
**Reason**: re-added as Read-only checkouts by mount: the read-only mount is the guarantee, and the checkout snapshot compared after the turns goes with its scenario.
**Migration**: none; a `workspace-snapshot.json` left in an old run dir is never read.

### Requirement: Retention and GC (FR-83, NFR-22)
**Reason**: re-added as Retention and GC from the records: GC checks each recorded path lexically under its resolved root and removes it by path, so the descriptor walk and the partly removed workspace's scenario go.
**Migration**: none.

## ADDED Requirements

### Requirement: Run paths under resolved roots
`faro serve` SHALL make `run_root`, `workspace_root` and `temp_root` and resolve their links once at load. Paths SHALL derive from the stage-run id `<hex>` (32 hex digits): `run_root/runs/<hex>/` (`0700`), `workspace_root/<hex>/`, unit `faro-R<hex>.service`, `TMPDIR` a new `t…` dir in `temp_root` marked `.faro-owner`; Prepare SHALL never take a dir another run's marker names, and a temp dir it cannot make SHALL end the run `spawn_error`.

#### Scenario: Linked roots (step8: TestRunUnderSymlinkedRootsUsesTheResolvedPaths; daemon: TestGCRemovesThroughSymlinkedRoots)
- **WHEN** the three roots are links
- **THEN** a run succeeds under their targets, GC later removes it there, and the links stay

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
Events, runs, invocations and manifests SHALL be kept. From its records GC SHALL remove raw CLI logs of runs ended over `cli_log_retention_days` (≥ 30) ago, and each workspace and temp dir of a run ended over `workspace_retention_days` ago lexically under its resolved root whose `.faro-owner` names the run, read-only ones included; a failed removal SHALL NOT stop the others, and GC then fails `unavailable` with its counts.

#### Scenario: Startup sweeps (step10: TestStartupSweepsOnlyInspectedOwnedContainers, TestStartupRefusesUnverifiedContainerOwnership)
- **WHEN** startup finds containers it cannot prove its own
- **THEN** it removes none of them

#### Scenario: GC (daemon: TestGCFromTheCLI)
- **WHEN** runs ended inside and past each retention; another run's temp dir
- **THEN** only expired logs and owned dirs go

#### Scenario: Read-only trees (daemon: TestGCRemovesReadOnlyTreesWithoutFollowingLinks)
- **WHEN** an expired workspace and temp dir hold `0555` dirs, `0444` files and links to a dir and a file outside and to nothing
- **THEN** both go; each link target keeps its content and mode

#### Scenario: A failed removal (daemon: TestGCContinuesPastAFailedRemoval, TestGCCountsEachRawLogItCannotRemove)
- **WHEN** an expired workspace cannot be unlinked from its parent; a read-only run dir holds expired logs
- **THEN** all else goes and the parent keeps its mode; `unavailable`, counting what went and each path left, the log naming each

#### Scenario: Outside its root (daemon: TestGCLeavesAPathOutsideItsRoot)
- **WHEN** a recorded workspace leaves its root through `..`
- **THEN** it stays, counted neither removed nor failed
