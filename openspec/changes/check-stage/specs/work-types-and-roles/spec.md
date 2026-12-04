## ADDED Requirements

### Requirement: Stage network
A stage SHALL declare its container's network as `network`, `none` when omitted or `open`, and only an execute or check stage SHALL declare `open`; core SHALL copy it into the stage's start jobs, and a declaration omitting it SHALL keep its bundle digest.

#### Scenario: Declared network (declaration: TestStageNetworkIsDeclaredAndDefaultsToNone)
- **WHEN** the shipped declarations load; a deliver stage declares `open`; a stage declares `web`
- **THEN** research's stages and `dev.repo-lite`'s `deliver` take `none`, its `implement` and `check` `open`; each other load fails naming the stage or `network`

### Requirement: The check stage
A `check` stage SHALL take no agent, route or slot and run its repo contract's `[dev.check]` `argv` once on a fresh clone of the output commit its `input_from`, only `rw-main` execute stages, recorded, storing `faro/result.check.v1`: `passed` exactly when the command exits 0 within `timeout_s`, else `failed`, a verdict its edges route. A check that never ran SHALL end with a failure class and no result: `toolchain_missing`, `spawn_error` or `protocol_error`.

#### Scenario: A passing check (step10: TestCheckRunOnTheImplementOutputRoutesPassed)
- **WHEN** an `implement` run records an output and the check command exits 0
- **THEN** the check run succeeds with `passed`, the output's commit, the toolchain image, the argv, exit code 0 and no timeout; its checkout is an independent clone at that commit; the task takes the `passed` edge

#### Scenario: A failing check (step10: TestCheckFailureOpensAFailureGateWithTheLogTail)
- **WHEN** the check command prints and exits 3
- **THEN** the check run succeeds with `failed`, exit code 3 and the output's tail, and the task takes the `failed` edge to a failure gate

#### Scenario: A timeout (step10: TestCheckTimeoutIsAFailedVerdict)
- **WHEN** the check command runs past `timeout_s`
- **THEN** the run succeeds with `failed`, `timed_out` true and no exit code, the container is removed, and a failure gate opens

#### Scenario: A check that never ran (step10: TestCheckThatCannotStartIsAFailureNotAVerdict)
- **WHEN** the job's images lack the contract's toolchain; the container cannot start; the job carries no checkout commit; `timeout_s` is not below the run's wall budget
- **THEN** `failed(toolchain_missing)`; `failed(spawn_error)`; `failed(protocol_error)` twice; none stores a result, and only the second creates a check container

#### Scenario: Check inputs (declaration: TestCheckStageLoadsActiveOnAWritableInput)
- **WHEN** an active declaration's check stage takes the output of an `rw-main` execute stage; of a read-only one
- **THEN** it loads; the load fails naming the check stage

### Requirement: Check settings from the repo contract
A check run SHALL read its toolchain and `[dev.check]` from `faro-contract.toml` at its pin of the main branch: `argv`, `timeout_s` (1..14400, default 1800), `output_bytes` (1024..64 MiB, default 16 MiB) and `env` (unique names of ASCII letters, digits and underscore, values given literally). A `timeout_s` not below the run's wall budget SHALL end the run `protocol_error` before any container.

#### Scenario: Published settings (step10: TestCheckRunOnTheImplementOutputRoutesPassed)
- **WHEN** the main branch's contract names the argv and an env list and omits `timeout_s` and `output_bytes`
- **THEN** the published job carries the toolchain's ref, the argv, that env, 1800 and 16777216

### Requirement: Declarations validated at startup (FR-11)
Every declaration in `work_types_dir` SHALL validate against `work-type.v2` and its `x-faro-loader-rules` (reachable stages, a kind's own sub-object only, outcomes from the result schema, an edge per outcome, aliases unique, file name = name, keys under the `common.v1` key rule, a gate edge only from an outcome carrying its kind's context, no `escalate` edge, an agent stage's `rw`, `rw-main` and `repo-toolchain` all together for one repo), and an invalid one SHALL stop startup.

#### Scenario: X-1 loader rules (step3: TestLoaderRejects, TestRule5GateEdgeNeedsItsContext)
- **WHEN** a declaration breaks one rule; an integer passes 2^53-1
- **THEN** the load fails naming the first error in `(instance path, keyword)` order, and startup stops

#### Scenario: No escalation (step3: TestEscalateEdgeFailsLoad)
- **WHEN** an edge names an `escalate` target, or a null one
- **THEN** the schema refuses it and the load fails

#### Scenario: Outcomes from the result schema (results: TestDeclarationOutcomesComeFromItsSchema)
- **WHEN** a schema's outcome has no edge; an edge leaves an outcome the schema lacks; a decision edge leaves a schema without the envelope question
- **THEN** each load fails naming the stage

#### Scenario: Stage needs (declaration: TestLoaderRefusesEachStageNeedRule)
- **WHEN** a stage sets another kind's sub-object or lacks its own; `input_from` names a missing, deliver or repeated stage, or a deliver or check stage lists none; a `task_primary` lease names a repo or meets an intake taking zero repos; a `config` lease names none; a deliver stage has no lease; a workspace slot disagrees with `intake.repos`; an alias names a count intake does not take
- **THEN** each load fails naming the stage or alias

#### Scenario: Writable workspace pairing (declaration: TestLoaderPairsRwWithTheRwMainWorkspace)
- **WHEN** an active stage declares `rw` on `ro-main`; `rw-main` with `ro` alone; `rw-main` in a zero or many slot; `rw-main` in slot one beside a `dir` zero or `ro-main-set` many slot; image `repo-toolchain` on `ro-main`; `rw` on `rw-main` with a config image; `rw` on `rw-main` for one repo with image `repo-toolchain`
- **THEN** each but the last fails naming the stage; the last loads active

## MODIFIED Requirements

### Requirement: Effective stage permission (FR-20)
A run SHALL get exactly its stage's declared permissions, each within its role's ceiling: a stage permission outside the ceiling SHALL fail config load and a task role whose ceiling lacks one SHALL be refused at intake (`role_incompatible`); `ro` reads its checkouts, `rw` writes only its run's fresh `rw-main` checkout, whose writes leave the host only as a commit Faro builds; no agent stage SHALL get push, deploy, container mutations, sudo or writes to a live checkout.

#### Scenario: Read-only research turns (step10: TestResearchTurnsDenyWebAndContainerDefaults, TestPayloadAgentIsolationSettings)
- **WHEN** a research turn launches
- **THEN** web tools are denied, the checkout is read-only and nothing else of the host is writable

#### Scenario: Ceiling is a subset check (step5: TestConfigRefusesPermissionOutsideRoleCeiling; step10: TestRoleOverrideOutsideCeilingIsRefusedAtIntake)
- **WHEN** a role's ceiling lacks a permission its stage declares; a task names such a role for a stage allowing the override
- **THEN** config load fails naming the stage and permission; intake answers `role_incompatible`, nothing stored

#### Scenario: Writable checkout only (step10: TestRwTurnMountsTheCheckoutWritableAndProtectedPathsReadOnly)
- **WHEN** an `rw` turn of a stage declaring no network launches
- **THEN** its own fresh checkout is the only writable host path besides its CLI directory, and the model proxy its only network

### Requirement: Declared capacity
Each stage SHALL name a capacity key, resolved through its `[capacity.<key>]` config row into the start job as `{key, cpu_tokens, mem_mib}`, the whole need with the wall budget as longest hold, mapped to resources only by the broker adapter; an agent or check stage SHALL name an image key resolved the same way through `[images.<key>]`, but for the reserved `repo-toolchain`, which the repo contract resolves; an unknown key on an active declaration SHALL fail config load.

#### Scenario: Profiles in the job (h2: TestH2_AC_3_ResourceProfilesAndCompleteJob)
- **WHEN** a start job is built for each stage kind
- **THEN** it carries the stage's capacity row in a complete, schema-valid job

#### Scenario: Needs in the job (step3: TestStartJobsCarryTheDeclaredNeeds)
- **WHEN** research's execute and deliver runs are admitted
- **THEN** each job carries its stage's capacity row; the agent job the image reference, the guidance and the declared permissions; the deliver job the lease repo and fencing token

#### Scenario: Unknown keys (step5: TestConfigRefusesUnknownCapacityOrImageKey)
- **WHEN** a stage names a capacity or image key config lacks; any image row's reference, named by a stage or not, is not pinned by digest; a row key breaks the key rule
- **THEN** config load fails naming the key or reference

#### Scenario: Reserved toolchain key (step5: TestConfigLoadsAnRwStageWithoutAToolchainRow)
- **WHEN** an active `rw` stage on `rw-main` names image `repo-toolchain` and config has no such row; its role's ceiling lacks `rw`
- **THEN** config loads; config load fails naming `rw`

### Requirement: Preview work types
A declaration SHALL be `active` (the default) naming no gap, or `preview` naming at least one. A preview SHALL pass every structural, graph and schema rule, skip the binding checks (role bridge and ceiling, capacity and image rows, Deliverer and params, routing coverage) while config knows its name and stages, be applied like any declaration and never run. An active declaration needing a capability Faro has not built SHALL stop startup naming the stage and the capability.

#### Scenario: Status rules (declaration: TestDeclarationStatusRules)
- **WHEN** a preview turns active with its gaps; without them; a preview names no gap; an active declaration names one; a built type is a preview
- **THEN** the first fails naming the type and its gap; the second loads, its unbuilt Deliverer left to serve's startup check; the next two fail naming the type; the last loads as a preview

#### Scenario: Preview bindings (step5: TestConfigLoadsAPreviewWithoutItsBindings)
- **WHEN** config lacks the role, capacity and image rows only a preview names
- **THEN** config loads with the preview and its gaps; the same declaration made active fails

#### Scenario: Bindings staged early (step5: TestConfigAcceptsBindingsStagedForAPreview)
- **WHEN** a role bridge lists a preview; routing rows name it, its stage, or only its stage; a row names a stage it lacks
- **THEN** config loads; the last fails naming the stage

### Requirement: The dev.repo-lite preview
`dev.repo-lite` v4 SHALL ship as a preview (gap `local-branch-delivery`) for one repo: `implement` (role `dev`, `rw` on `rw-main`, input from itself, `faro/result.dev.v1`), then `check` (input from `implement`), both on image key `repo-toolchain` with network `open`, then `deliver` (target `local-branch`, leasing the primary repo, input from `check`), ending `checked`.

#### Scenario: Development graph (declaration: TestDevRepoLiteShipsAsPreview)
- **WHEN** the shipped declarations load
- **THEN** `implement` `done` goes to `check`, `blocked` to a decision gate; `check` `passed` to `deliver`, `failed` to a failure gate; `deliver` `delivered` ends `checked`, `rejected` opens a failure gate; capacities `agent-build`, `check`, `light`

#### Scenario: Released versions stay (declaration: TestShippedDeclarationsKeepTheirReleasedDigests; daemon: TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion)
- **WHEN** a shipped declaration has a released name and version; a database applied the released `dev.repo-lite` v1 and `faro serve` restarts on the shipped one
- **THEN** its bundle digest is the released one; startup succeeds and health lists the shipped version

## REMOVED Requirements

### Requirement: Declarations checked at startup (FR-11)
**Reason**: re-added as Declarations validated at startup, without the scenario on unbuilt capabilities: the check kind, the last one the loader refused, is built.
**Migration**: none.
