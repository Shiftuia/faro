# work-types-and-roles

## Purpose
What a work type, a role and a repo contract define, how each is validated and pinned, what a stage may do.

## Requirements

### Requirement: Declarations validated at startup (FR-11)
Every declaration in `config/work-types/` SHALL validate against `work-type.v1` and the loader rules (reachable stages, an execute stage's outcomes being its result schema's `status` enum, an edge per outcome, aliases unique, file name = name, keys under the `common.v1` key rule, a gate edge only from an outcome carrying its kind's context, no `escalate` edge), and an invalid one SHALL stop startup.

#### Scenario: X-1 loader rules (step3: TestLoaderRejects, TestRule5GateEdgeNeedsItsContext)
- **WHEN** a declaration breaks one rule; an integer passes 2^53-1
- **THEN** the load fails naming the first error in `(instance path, keyword)` order, and startup stops

#### Scenario: No escalation (step3: TestEscalateEdgeFailsLoad)
- **WHEN** an edge names an `escalate` target, or a null one
- **THEN** the schema refuses it and the load fails

#### Scenario: Outcomes from the result schema (results: TestDeclarationOutcomesComeFromItsSchema)
- **WHEN** a schema's outcome has no edge; an edge leaves an outcome the schema lacks; a decision edge leaves a schema without the envelope question
- **THEN** each load fails naming the stage

### Requirement: A task pins its declaration (FR-12)
A task SHALL pin its work type's name, version and bundle hash at intake, unaffected by later declaration or schema changes: the SHA-256 of the RFC 8785 canonical JSON of `{"declaration": D, "result_schemas": {id: sha256}}`, each id a result schema its stages name and each sha256 that schema's canonical digest.

#### Scenario: Pinned declaration (step3: TestRule5ContentHashIsJCS; step6: TestQueuedPinnedExecuteRole)
- **WHEN** a declaration reloads with reordered keys; it changes after intake
- **THEN** the same hash; the queued task keeps its pinned version and execute role

#### Scenario: Bundle hash (results: TestBundleHashCoversItsResultSchemas)
- **WHEN** only a declaration's result schema changes
- **THEN** its hash changes, and equals the bundle formula

### Requirement: A new work type is data (FR-13)
A new work type SHALL need only a declaration, its result schema file, a role and tests, with no Go, contract or DDL change: its outcomes and schema ids become reference rows at the next start; not yet: stage guidance is a Go map keyed by work type, version and stage, and a stage's kind decides its resources.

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
`research` (aliases `research.repo`, one repo; `research.multi`, two or more) SHALL run `execute` with the read-only `research` role and result schema `faro/result.research.v2` (`done` → `deliver`, `blocked` → `decision` gate), then `deliver` under its `deliver_repo` param (`delivered` → `done(delivered)`, `rejected` → `failure` gate), with no Internet access.

#### Scenario: Research declaration (step10: TestResearchDeclaresNoWeb, TestResearchIntakeRefusesWeb)
- **WHEN** the shipped declaration loads; a spec asks for web access; an alias is submitted
- **THEN** no stage has `web`; intake refuses it; the alias expands while `submit_sha256` hashes the caller's request

### Requirement: Roles at the pinned commit (FR-19)
A role SHALL be `roles/<id>/role.yaml` and its ordered instruction files read by `git show --no-replace-objects` at the commit `config.applied` records, plus a `[roles.<id>]` bridge, validated at load (strict YAML, `status: active`, in-repository regular files, no `null`); intake SHALL refuse an unknown or incompatible role.

#### Scenario: Role loading (step5: TestRolesAtAppliedCommit, TestRoleManifestValidationAtLoad)
- **WHEN** the ref moves or the worktree is dirty; a manifest breaks a rule; a replacement object targets an instruction
- **THEN** bytes still come from the pinned commit; the load fails; the pinned bytes stand

### Requirement: Effective stage permission (FR-20)
A stage's effective permission SHALL be its work-type permission (`ro`, `web`) intersected with its role ceiling, and no agent stage SHALL get push, deploy, container mutations, sudo or writes to a live checkout.

#### Scenario: Read-only research turns (step10: TestResearchTurnsDenyWebAndContainerDefaults, TestPayloadAgentIsolationSettings)
- **WHEN** a research turn launches
- **THEN** web tools are denied, the checkout is read-only and nothing else of the host is writable

### Requirement: Workspaces by repo count
A stage SHALL get a `dir`, `ro-main` or `ro-main-set` workspace for 0, 1 or 2+ repos, each checkout independent, pinned and read-only for read-only stages; a deliver stage's workspace SHALL be `dir`, its Deliverer working in the target's clone.

#### Scenario: Repo sets (step8: TestPrepareChecksOutRepoSet, TestPrepareValidatesPinnedExtraRepoContract)
- **WHEN** a run names a primary and an extra repo; the extra repo's contract is invalid
- **THEN** each gets its own checkout at its pin; Prepare fails

### Requirement: Resource profiles
Each stage SHALL take a generated profile from `x-faro-resource-profiles` (`execute`: `agent`, `deliver`: `light`) naming its whole need with the wall budget as longest hold, carried in its start job and mapped to resources only by the broker adapter.

#### Scenario: Profiles in the job (h2: TestH2_AC_3_ResourceProfilesAndCompleteJob)
- **WHEN** a start job is built for each stage kind
- **THEN** it carries the stage's profile in a complete, schema-valid job

### Requirement: Per-repo rules from the repo contract (NFR-16)
Faro code SHALL hold no repo-specific rule; per-repo behaviour SHALL come from `faro-contract.toml` (`repo-contract.v1`) read at the run's pin.

#### Scenario: Repo contract (step8: TestPrepareValidatesRepoTempRoot, TestPrepareRejectsOversizedRepoContractBeforeReading)
- **WHEN** the contract names a temp root; the contract blob is oversized or invalid
- **THEN** the run uses it; `protocol_error` before the blob is read
- **AND** residual: the contract's `env` is schema-checked only and never reaches the run

### Requirement: Prompt in fixed order (FR-21)
The worker SHALL assemble the prompt in fixed order (stage preamble, role instructions, stage instructions, task brief and `AC-n` list, typed stage inputs, each checkout's pinned commit), store its SHA-256 and the agent-skills commit on the run, and resolve text at the job's own commit and `(work_type, version, stage)`, failing closed without guidance.

#### Scenario: Prompt contents (step8: TestPromptNamesEachRepoAtItsPinnedCommit, TestWorkerLifecycleAcrossBrokers)
- **WHEN** a run with a repo is prepared after the daemon's ref moved
- **THEN** the parts come in order, the repo at its pinned commit after the typed inputs, the text the job's commit's

### Requirement: Result schemas are declaration data
Each `work_types_dir/schemas/<name>.json` SHALL load at startup as the result schema `faro/<name>`, using only the agent keywords (no `pattern`, `format` or `oneOf`), its root `status` a string enum and an optional `question` the envelope's; its wire copy SHALL be derived at load. A malformed, misnamed or unnamed schema, or a declaration naming a missing one, SHALL stop startup.

#### Scenario: Schema load (results: TestResultSchemaProfileAtLoad, TestUnknownResultSchemaFailsTheLoad, TestResearchWireIsTheGolden)
- **WHEN** a schema uses a refused keyword, a node without one `type`, an `anyOf` other than untyped over branches of distinct single types, or `x-faro-text` on a node not of type `string`, lacks the `status` enum, names another `$id` or no declaration names it; a declaration names an absent schema; research's schema loads
- **THEN** the load fails naming the file or id (and the JSON pointer of a misplaced `x-faro-text` or `anyOf`); it fails naming the id; its wire equals the recorded golden

### Requirement: Agent text rule
Every string an agent result holds SHALL be valid UTF-8 without NUL, C0, DEL or C1 controls, its schema's `x-faro-text` choosing `block` (the default: tab, newline and carriage return allowed), `line` (none of them) or `key` (the `common.v1` key rule), lengths counted in characters and the rule checked byte by byte, never by regex.

#### Scenario: X-7 agent text (results: TestAgentTextRuleOnAnySchema)
- **WHEN** a body of a non-research schema holds invalid UTF-8, NUL, a C0, DEL or C1 control, a newline under `line` (in a nullable or nested string too), whitespace under `key`, or a multibyte string at its length bound
- **THEN** each is refused at its path and the bound counts characters
