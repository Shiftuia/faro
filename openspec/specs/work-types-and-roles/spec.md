# work-types-and-roles

## Purpose
What a work type, a role and a repo contract define, how each is validated and pinned, what a stage may do.

## Requirements

### Requirement: Declarations validated at startup (FR-11)
Every declaration in `work_types_dir` SHALL validate against `work-type.v2` and its `x-faro-loader-rules` (reachable stages, a kind's own sub-object only, outcomes from the result schema, an edge per outcome, aliases unique, file name = name, keys under the `common.v1` key rule, a gate edge only from an outcome carrying its kind's context, no `escalate` edge), and an invalid one SHALL stop startup.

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

#### Scenario: Declarable, not yet built (declaration: TestWritableWorkspaceIsDeclarableButNotYetBuilt)
- **WHEN** a stage declares permission `rw` or workspace kind `rw-main`
- **THEN** the declaration decodes, and the load fails naming the stage and that it is not yet built

#### Scenario: Unbuilt capabilities load as a preview (declaration: TestUnbuiltCapabilitiesLoadOnlyAsPreview)
- **WHEN** an active stage declares permission `rw`, workspace kind `rw-main`, kind `check` or image key `repo-toolchain`; the same declaration is a preview
- **THEN** the load fails naming the stage and that it is not yet built; it loads

### Requirement: A task pins its declaration (FR-12)
A task SHALL pin its work type's name, version and bundle hash at intake, unaffected by later declaration or schema changes: the SHA-256 of the RFC 8785 canonical JSON of `{"declaration": D, "result_schemas": {id: sha256}}`, each id a result schema its stages name and each sha256 that schema's canonical digest.

#### Scenario: Pinned declaration (step3: TestRule5ContentHashIsJCS; step6: TestQueuedPinnedExecuteRole)
- **WHEN** a declaration reloads with reordered keys; it changes after intake
- **THEN** the same hash; the queued task keeps its pinned version and execute role

#### Scenario: Bundle hash (results: TestBundleHashCoversItsResultSchemas)
- **WHEN** only a declaration's result schema changes
- **THEN** its hash changes, and equals the bundle formula

### Requirement: A new work type is data (FR-13)
A new work type SHALL need only a declaration, its result schema file, a role, config rows for any new capacity or image key, and tests, with no Go, contract or DDL change: its outcomes and schema ids become reference rows at the next start, and each stage declares its own needs and guidance; a type needing a capability Faro has not built ships as a preview naming its gaps.

#### Scenario: Configured work types (step5: TestConfiguredWorkTypes, TestConfigRejectsMissingStageRole)
- **WHEN** the configured declarations load; a stage names a role without a bridge listing the work type
- **THEN** each loads as data and `config.applied` records it; config load fails

#### Scenario: A second result schema (results: TestSecondResultSchemaIsData)
- **WHEN** a second work type with its own schema file is configured beside research
- **THEN** it loads, and the first start registers its schema with its routing keys, origin `declaration`

### Requirement: A new stage kind is code (FR-14)
A new execution primitive SHALL need an enum value and a `StageAdapter` in `worker` (prompt, output contract, invocation kind), an external tool behind it a port adapter, and an unhandled kind SHALL fail the `exhaustive` lint.

#### Scenario: Exhaustive switches (step1: TestExhaustiveIgnoresDefault)
- **WHEN** a switch over a kind misses a value but has `default`
- **THEN** the lint fails

### Requirement: The research work type (FR-15)
`research` v5 (aliases `research.repo`, one repo; `research.multi`, two or more) SHALL run `execute` (capacity `agent`, image `agent`) with the read-only `research` role and result schema `faro/result.research.v2` (`done` → `deliver`, `blocked` → `decision` gate), then `deliver` (capacity `light`) to target `vault` holding the lease of configured repo `second-brain`, input from `execute` (`delivered` → `done(delivered)`, `rejected` → `failure` gate), with no Internet access.

#### Scenario: Research declaration (step10: TestResearchDeclaresNoWeb, TestResearchIntakeRefusesWeb)
- **WHEN** the shipped declaration loads; a spec asks for web access; an alias is submitted
- **THEN** no stage can be granted web; intake refuses it; the alias expands while `submit_sha256` hashes the caller's request

#### Scenario: Declared needs (declaration: TestResearchDeclaresItsStageNeeds)
- **WHEN** the shipped declaration loads
- **THEN** each stage holds the capacity, lease, input, role, workspace, image and guidance above, and a load changes nothing between two reads

### Requirement: Roles at the pinned commit (FR-19)
A role SHALL be `roles/<id>/role.yaml` and its ordered instruction files read by `git show --no-replace-objects` at the commit `config.applied` records, plus a `[roles.<id>]` bridge, validated at load (strict YAML, `status: active`, in-repository regular files, no `null`); intake SHALL refuse an unknown or incompatible role.

#### Scenario: Role loading (step5: TestRolesAtAppliedCommit, TestRoleManifestValidationAtLoad)
- **WHEN** the ref moves or the worktree is dirty; a manifest breaks a rule; a replacement object targets an instruction
- **THEN** bytes still come from the pinned commit; the load fails; the pinned bytes stand

### Requirement: Effective stage permission (FR-20)
A run SHALL get exactly its stage's declared permissions (`ro`; `rw` declarable, not yet built), each within its role's ceiling: a stage permission outside the ceiling SHALL fail config load and a task role whose ceiling lacks one SHALL be refused at intake (`role_incompatible`); no agent stage SHALL get push, deploy, container mutations, sudo or writes to a live checkout.

#### Scenario: Read-only research turns (step10: TestResearchTurnsDenyWebAndContainerDefaults, TestPayloadAgentIsolationSettings)
- **WHEN** a research turn launches
- **THEN** web tools are denied, the checkout is read-only and nothing else of the host is writable

#### Scenario: Ceiling is a subset check (step5: TestConfigRefusesPermissionOutsideRoleCeiling; step10: TestRoleOverrideOutsideCeilingIsRefusedAtIntake)
- **WHEN** a role's ceiling lacks a permission its stage declares; a task names such a role for a stage allowing the override
- **THEN** config load fails naming the stage and permission; intake answers `role_incompatible`, nothing stored

### Requirement: Workspaces by repo count
An agent stage SHALL declare its workspace kind per repo count, `dir`, `ro-main` or `ro-main-set` for 0, 1 or 2+ repos, a slot non-null exactly when `intake.repos` takes its count, each checkout independent, pinned and read-only; a deliver stage's workspace SHALL be `dir`, its Deliverer working in the target's clone.

#### Scenario: Repo sets (step8: TestPrepareChecksOutRepoSet, TestPrepareValidatesPinnedExtraRepoContract)
- **WHEN** a run names a primary and an extra repo; the extra repo's contract is invalid
- **THEN** each gets its own checkout at its pin; Prepare fails

#### Scenario: Workspace params (faro: TestServeRefusesStageNeedsItsAdaptersReject)
- **WHEN** an agent stage declares non-empty `params` for a workspace kind that takes none
- **THEN** `faro serve` refuses to start naming the stage

### Requirement: Declared capacity
Each stage SHALL name a capacity key, resolved through its `[capacity.<key>]` config row into the start job as `{key, cpu_tokens, mem_mib}`, the whole need with the wall budget as longest hold, mapped to resources only by the broker adapter; an agent stage SHALL name an image key resolved the same way through `[images.<key>]`; an unknown key on an active declaration SHALL fail config load.

#### Scenario: Profiles in the job (h2: TestH2_AC_3_ResourceProfilesAndCompleteJob)
- **WHEN** a start job is built for each stage kind
- **THEN** it carries the stage's capacity row in a complete, schema-valid job

#### Scenario: Needs in the job (step3: TestStartJobsCarryTheDeclaredNeeds)
- **WHEN** research's execute and deliver runs are admitted
- **THEN** each job carries its stage's capacity row; the agent job the image reference, the guidance and the declared permissions; the deliver job the lease repo and fencing token

#### Scenario: Unknown keys (step5: TestConfigRefusesUnknownCapacityOrImageKey)
- **WHEN** a stage names a capacity or image key config lacks; any image row's reference, named by a stage or not, is not pinned by digest; a row key breaks the key rule
- **THEN** config load fails naming the key or reference

### Requirement: Per-repo rules from the repo contract (NFR-16)
Faro code SHALL hold no repo-specific rule; per-repo behaviour SHALL come from `faro-contract.toml` (`repo-contract.v1`) read at the run's pin.

#### Scenario: Repo contract (step8: TestPrepareValidatesRepoTempRoot, TestPrepareRejectsOversizedRepoContractBeforeReading)
- **WHEN** the contract names a temp root; the contract blob is oversized or invalid
- **THEN** the run uses it; `protocol_error` before the blob is read
- **AND** residual: the contract's `env` is schema-checked only and never reaches the run

### Requirement: Prompt in fixed order (FR-21)
The worker SHALL assemble the prompt in fixed order (stage preamble, role instructions, the job's stage guidance, task brief and `AC-n` list, typed stage inputs, each checkout's pinned commit), store its SHA-256 and the agent-skills commit on the run, and resolve the role's text at the job's own commit, failing closed without it.

#### Scenario: Prompt contents (step8: TestPromptNamesEachRepoAtItsPinnedCommit, TestWorkerLifecycleAcrossBrokers)
- **WHEN** a run with a repo is prepared after the daemon's ref moved
- **THEN** the parts come in order, the repo at its pinned commit after the typed inputs, the text the job's commit's

#### Scenario: Guidance from the job (step8: TestPromptTakesGuidanceFromTheJob)
- **WHEN** a job carries guidance for a work type and version no build has seen
- **THEN** the prompt holds that text after the role's instructions, with no lookup by work type, version or stage

### Requirement: Result schemas are declaration data
Each `work_types_dir/schemas/<name>.json` SHALL load at startup as the result schema `faro/<name>`, using only the agent keywords (no `pattern`, `format` or `oneOf`), its root `status` a string enum and an optional `question` the envelope's; its wire copy SHALL be derived at load. A malformed, misnamed or unnamed schema, or a declaration naming a missing one, SHALL stop startup.

#### Scenario: Schema load (results: TestResultSchemaProfileAtLoad, TestUnknownResultSchemaFailsTheLoad, TestResearchWireIsTheGolden)
- **WHEN** a schema uses a refused keyword, a node without one `type`, an `anyOf` other than untyped over branches of distinct single types, an `anyOf` node holding any keyword but `anyOf`, `description` and `title`, or `x-faro-text` on a node not of type `string`, lacks the `status` enum, names another `$id` or no declaration names it; a declaration names an absent schema; research's schema loads
- **THEN** the load fails naming the file or id (and the JSON pointer of a misplaced `x-faro-text` or `anyOf`); it fails naming the id; its wire equals the recorded golden

### Requirement: Agent text rule
Every string an agent result holds SHALL be valid UTF-8 without NUL, C0, DEL or C1 controls, its schema's `x-faro-text` choosing `block` (the default: tab, newline and carriage return allowed), `line` (none of them) or `key` (the `common.v1` key rule), lengths counted in characters and the rule checked byte by byte, never by regex.

#### Scenario: X-7 agent text (results: TestAgentTextRuleOnAnySchema)
- **WHEN** a body of a non-research schema holds invalid UTF-8, NUL, a C0, DEL or C1 control, a newline under `line` (in a nullable or nested string too), whitespace under `key`, or a multibyte string at its length bound
- **THEN** each is refused at its path and the bound counts characters

### Requirement: Stage input from listed stages
A stage's input SHALL be the stored result of the newest succeeded run of a stage its `input_from` lists, carried in its start job (an agent's typed inputs, a deliver job's source); with none, the job SHALL carry no input and the run starts from its repos' pins.

#### Scenario: Newest listed result (step3: TestInputFromPicksTheNewestListedResult)
- **WHEN** a stage lists a stage that has not succeeded; a deliver stage lists two stages that both succeeded, the second listed first
- **THEN** its job carries no input; its source is the run that succeeded last, whatever the list order

### Requirement: Preview work types
A declaration SHALL be `active` (the default) naming no gap, or `preview` naming at least one. A preview SHALL pass every structural, graph and schema rule, skip the binding checks (role bridge and ceiling, capacity and image rows, Deliverer and params, routing coverage) while config knows its name and stages, be applied like any declaration and never run. An active declaration needing a capability Faro has not built SHALL stop startup naming the stage and the capability.

#### Scenario: Status rules (declaration: TestDeclarationStatusRules)
- **WHEN** a preview turns active with its gaps, or without them while its stages need unbuilt capabilities; a preview names no gap; an active declaration names one; a built type is a preview
- **THEN** each but the last fails naming the type with its first gap, or the stage; it loads as a preview

#### Scenario: Preview bindings (step5: TestConfigLoadsAPreviewWithoutItsBindings)
- **WHEN** config lacks the role, capacity and image rows only a preview names
- **THEN** config loads with the preview and its gaps; the same declaration made active fails

#### Scenario: Bindings staged early (step5: TestConfigAcceptsBindingsStagedForAPreview)
- **WHEN** a role bridge lists a preview; routing rows name it, its stage, or only its stage; a row names a stage it lacks
- **THEN** config loads; the last fails naming the stage

### Requirement: The dev.repo-lite preview
`dev.repo-lite` v1 SHALL ship as a preview (gaps `rw-workspace`, `harvest`, `check-stage`, `local-branch-delivery`) for one repo: `implement` (role `dev`, `rw` on `rw-main`, input from itself, `faro/result.dev.v1`), then `check` (input from `implement`), both on image key `repo-toolchain`, then `deliver` (target `local-branch`, leasing the primary repo, input from `check`), ending `checked`.

#### Scenario: Development graph (declaration: TestDevRepoLiteShipsAsPreview)
- **WHEN** the shipped declarations load
- **THEN** `implement` `done` goes to `check`, `blocked` to a decision gate; `check` `passed` to `deliver`, `failed` to a failure gate; `deliver` `delivered` ends `checked`, `rejected` opens a failure gate; capacities `agent-build`, `check`, `light`
