# work-types-and-roles

## Purpose
What a work type, a role and a repo contract define, how each is validated and pinned, what a stage may do.

## Requirements

### Requirement: A new work type is data (FR-13)
A new work type SHALL need only a declaration, its result schema file, a role, config rows for any new capacity or image key, and tests, with no Go, contract or DDL change: its outcomes and schema ids become reference rows at the next start, and each stage declares its own needs and guidance; a type needing a capability Faro has not built ships as a preview naming its gaps.

#### Scenario: Configured work types (step5: TestConfiguredWorkTypes; agentrun: TestANewReadOnlyRoleNeedsNoConfigChange)
- **WHEN** the configured declarations load; a task is submitted whose stage names a role agent-skills lacks
- **THEN** each loads as data and `config.applied` records it; intake answers `unknown_role`, nothing stored

#### Scenario: A second result schema (results: TestSecondResultSchemaIsData)
- **WHEN** a second work type with its own schema file is configured beside research
- **THEN** it loads, and the first start registers its schema with its routing keys, origin `declaration`

### Requirement: A new stage kind is code (FR-14)
A new execution primitive SHALL need an enum value and a `StageAdapter` in `worker` (prompt, output contract, invocation kind), an external tool behind it a port adapter, and an unhandled kind SHALL fail the `exhaustive` lint.

#### Scenario: Exhaustive switches (step1: TestLintConfig)
- **WHEN** a switch over a kind misses a value but has `default`
- **THEN** the lint fails

### Requirement: The research work type (FR-15)
`research` v5 (aliases `research.repo`, one repo; `research.multi`, two or more) SHALL run `execute` (capacity `agent`, image `agent`) with the read-only `research` role and result schema `faro/result.research.v2` (`done` → `deliver`, `blocked` → `decision` gate), then `deliver` (capacity `light`) to target `vault` holding the lease of configured repo `second-brain`, input from `execute` (`delivered` → `done(delivered)`, `rejected` → `failure` gate); its stages declare no `web`.

#### Scenario: Research declaration (step10: TestResearchDeclaresNoWeb, TestResearchIntakeRefusesWeb)
- **WHEN** the shipped declaration loads; a spec asks for web access; an alias is submitted
- **THEN** each agent stage is granted `ro` alone; intake refuses the web option, as no stage declares `web`; the alias expands while `submit_sha256` hashes the caller's request

#### Scenario: Declared needs (declaration: TestResearchDeclaresItsStageNeeds)
- **WHEN** the shipped declaration loads
- **THEN** each stage holds the capacity, lease, input, role, workspace, image and guidance above, and a load changes nothing between two reads

### Requirement: Roles at the resolved commit (FR-19)
A role SHALL be `roles/<id>/role.yaml` in agent-skills with its ordered instruction files and its own bridge (`work_types`, `permission_ceiling`, `default_model`, `image`), read at the commit the job records by `git show --no-replace-objects` and validated when read (strict YAML, `status: active`, regular files, no `null`). Intake and prepare SHALL refuse an unknown or incompatible role, `rw` outside config's `roles.rw_allowed` and an image config lacks.

#### Scenario: Role loading (step5: TestRolesAtAppliedCommit, TestRoleManifestValidationAtLoad, TestPrepareRefusesAnRwRoleOutsideRwAllowed)
- **WHEN** the ref moves or the worktree is dirty; a manifest breaks a rule; a role.yaml asks for `rw` outside `roles.rw_allowed`
- **THEN** bytes and bridge still come from the job's commit; the load fails, naming the role and `rw_allowed` for rw

#### Scenario: Main is followed (step5: TestAPushToMainIsUsedOnceAMinuteHasPassed, TestAFailedFetchKeepsTheLastFetchedCommit, TestABrokenRoleOnMainLeavesTheOtherRolesUsable; agentrun: TestAPushedRoleChangeIsUsedByTheNextStageWithoutARestart, TestARoleRemovedFromMainLeavesOtherWorkScheduling)
- **WHEN** a commit is pushed to the agent-skills remote; the remote fails; a role.yaml on main is broken; a role is removed
- **THEN** faro fetches its clone at most once a minute and resolves `agent_skills.ref` (a branch, default `main`, or a commit) when a task is taken or a stage prepared, so the next stage uses the push with no restart and records its commit; the last fetched commit stands; only the broken role is left out; the removed role's work waits and the other work keeps scheduling

### Requirement: Workspaces by repo count
An agent stage SHALL declare its workspace kind per repo count, `dir` or `workdir` for 0, `ro-main` for 1, `ro-main-set` for 2+ repos or `rw-main` for one, a slot non-null exactly when `intake.repos` takes its count, each checkout independent, pinned and read-only but `rw-main`'s; `workdir` sits in slot zero alone; a deliver stage's workspace SHALL be `dir`, its Deliverer working in the target's clone.

#### Scenario: Repo sets (step8: TestPrepareChecksOutRepoSet, TestPrepareValidatesPinnedExtraRepoContract)
- **WHEN** a run names a primary and an extra repo; the extra repo's contract is invalid
- **THEN** each gets its own checkout at its pin; Prepare fails

#### Scenario: Workspace params (faro: TestServeRefusesStageNeedsItsAdaptersReject)
- **WHEN** an agent stage declares non-empty `params` for a workspace kind that takes none
- **THEN** `faro serve` refuses to start naming the stage

#### Scenario: A writable stage at startup (daemon: TestServeStartsAnActiveRwMainType)
- **WHEN** config holds an active type whose `rw` stage on `rw-main` has empty `params`
- **THEN** `faro serve` starts and health lists the type active

### Requirement: Declared capacity
Each stage SHALL name a capacity key, resolved through its `[capacity.<key>]` config row into the start job as `{key, cpu_tokens, mem_mib}`, the whole need with the wall budget as longest hold, mapped to resources only by the broker adapter; an agent or check stage SHALL name an image key resolved the same way through `[images.<key>]`, but for the reserved `repo-toolchain`, which the repo contract resolves; an unknown key on an active declaration SHALL fail config load.

#### Scenario: Profiles in the job (h2: TestH2_AC_3_ResourceProfilesAndCompleteJob)
- **WHEN** a start job is built for each stage kind
- **THEN** it carries the stage's capacity row in a complete, schema-valid job

#### Scenario: A row of 0 cpu_tokens (step5: TestConfigLoadsZeroCPUTokenCapacityRow; step3: TestZeroCPUTokenCapacityRowBuildsValidStartJob; step7: TestZeroCPUTokenRowIsRequestedAsZero; step12: TestWorkTypeReadAllowsZeroCPUTokenCapacityRow)
- **WHEN** a capacity row, a stage's or the `remote-check` host share, asks for 0 `cpu_tokens`
- **THEN** config loads, the start job and the work-type read validate, and the broker request carries 0 tokens
- **AND** `mem_mib` stays at least 1

#### Scenario: Needs in the job (step3: TestStartJobsCarryTheDeclaredNeeds)
- **WHEN** research's execute and deliver runs are admitted
- **THEN** each job carries its stage's capacity row; the agent job the image reference, the guidance and the declared permissions; the deliver job the lease repo and fencing token

#### Scenario: Unknown keys (step5: TestConfigRefusesUnknownCapacityOrImageKey)
- **WHEN** a stage names a capacity or image key config lacks; any image row's reference, named by a stage or not, is not pinned by digest; a row key breaks the key rule
- **THEN** config load fails naming the key or reference

#### Scenario: Reserved toolchain key (step5: TestConfigLoadsAnRwStageWithoutAToolchainRow)
- **WHEN** an active `rw` stage on `rw-main` names image `repo-toolchain` and config has no such row; its role's ceiling lacks `rw`
- **THEN** config loads; config load fails naming `rw`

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
A stage's input SHALL be the stored result of the newest succeeded run of a stage its `input_from` lists, carried in its start job (an agent's typed inputs, a deliver job's source), and an `rw-main` or `ro-main` job's checkout the output commit of the newest such run that recorded one, an `ro-main` checkout also naming as `diff_base` the root of that output's chain of bases through the task's outputs; with none, the job SHALL carry no input or checkout and the run starts from its repos' pins.

#### Scenario: Newest listed result (step3: TestInputFromPicksTheNewestListedResult)
- **WHEN** a stage lists a stage that has not succeeded; a deliver stage lists two stages that both succeeded, the second listed first
- **THEN** its job carries no input; its source is the run that succeeded last, whatever the list order

#### Scenario: Newest listed output (step3: TestRwCheckoutStartsFromTheNewestListedOutput)
- **WHEN** an `rw-main` stage lists itself; no run of it has an output; one succeeded with an output and a later one without
- **THEN** the first job has no checkout and carries the task's `base_branch` and every configured image; the next job's checkout is that output's commit and run

#### Scenario: Output kept in the store (step10: TestRwOutputSurvivesTheStoreAndSeedsTheResume)
- **WHEN** an `rw-main` run ends blocked recording an output, and its gate is answered through a new engine over the same database
- **THEN** task detail shows the run's output and the resumed job's checkout is its commit and run

#### Scenario: Review input (step3: TestReviewJobChecksOutTheImplementOutputWithItsDiffBase; step10: TestReviewRunReadsTheJobCheckoutReadOnly)
- **WHEN** `dev.repo`'s `review` starts after `write_tests` recorded an output from the main pin and `implement` one on top of it; an `ro-main` job's checkout names a commit only an out ref holds
- **THEN** the review job's workspace is `ro-main`, its checkout `implement`'s output commit and run, its `diff_base` the `write_tests` output's base; the workspace is a clone detached at that commit, mounted read-only

#### Scenario: Diff base after a rebase (step3: TestDiffBaseIsTheRootOfTheNewestOutputsChain)
- **WHEN** an output was recorded on a conflict's main, or a rebased check's output on main's pin, and later outputs build on it
- **THEN** every later `diff_base` is that main commit, with no scan for integrate results

### Requirement: Preview work types
A declaration SHALL be `active` (the default) naming no gap, or `preview` naming at least one. A preview SHALL pass every structural, graph and schema rule, skip the binding checks (role bridge and ceiling, capacity and image rows, Deliverer and params, routing coverage) while config knows its name and stages, be applied like any declaration and never run. An active declaration needing a capability Faro has not built SHALL stop startup naming the stage and the capability.

#### Scenario: Status rules (declaration: TestDeclarationStatusRules)
- **WHEN** a preview copy of `dev.repo-lite` turns active with its gap; without it; a preview names no gap; an active declaration names one; a built type is a preview
- **THEN** the first fails naming the type and its gap; the second loads active; the next two fail naming the type; the last loads as a preview

#### Scenario: Preview bindings (step5: TestConfigLoadsAPreviewWithoutItsBindings)
- **WHEN** config lacks the role, capacity and image rows only a preview names
- **THEN** config loads with the preview and its gaps; the same declaration made active fails

#### Scenario: Bindings staged early (step5: TestConfigAcceptsBindingsStagedForAPreview)
- **WHEN** a role bridge lists a preview; routing rows name it, its stage, or only its stage; a row names a stage it lacks
- **THEN** config loads; the last fails naming the stage

### Requirement: The repo contract's dev settings
An `rw-main` run SHALL take its toolchain, protected paths, `/scratch` size and check argv from `[dev]` of `faro-contract.toml` at its pin of the main branch, never the task's base; the toolchain SHALL be a config `[images.<key>]` key whose ref the published job records. Without `[dev]` the run SHALL end `protocol_error`, and with a key config lacks `toolchain_missing`, before any container, the worker's warning naming the repo and the condition.

#### Scenario: The main branch decides (step10: TestRwRunReadsDevFromTheMainBranch)
- **WHEN** the task's `base_branch` holds a contract naming another toolchain and other protected paths
- **THEN** the container runs the main branch's toolchain image, the job records its key, its paths are protected, and the checkout holds the base branch's files

#### Scenario: Missing dev or toolchain (step10: TestRwRunWithoutDevOrToolchainStartsNoContainer)
- **WHEN** the main branch's contract lacks `[dev]`; names a toolchain key config lacks
- **THEN** `failed(protocol_error)`, the warning naming the repo and `[dev]`; `failed(toolchain_missing)` and a failure gate; neither creates a container

### Requirement: Harvest settings for writable stages
Config load SHALL refuse an active declaration with an `rw` stage, naming the stage and the missing key, unless config has `[harvest]` with an absolute, clean `gitleaks` path and `[git] author` holding no `<`, `>`, NUL or line break, and SHALL default each harvest limit and `min_free_mib` absent or 0; core SHALL copy those values and the author into every `rw-main` start job, never inventing one.

#### Scenario: Settings required (step5: TestConfigRefusesAnRwStageWithoutHarvestSettings; daemon: TestServeStartsAnActiveRwMainType)
- **WHEN** an active `rw` stage meets a config without `[harvest]`; without `[git] author`; with a `gitleaks` name found on PATH; with an author whose name holds `<` or whose email a line break; with both, the limits left out or 0
- **THEN** each of the first two fails naming the stage and `harvest` or `author`, the next ones naming `gitleaks` or `author`; the last loads with limits 400 paths, 8 MiB, 2 MiB and a 2048 MiB floor, and `faro serve` starts green

### Requirement: The check stage
A `check` stage SHALL take no agent, route or slot and run its repo contract's `[dev.check]` `argv` once on a fresh clone of the output commit its `input_from`, only `rw-main` execute stages, recorded, storing `faro/result.check.v1`: `passed` exactly when the command exits 0 within `timeout_s`, else `failed`, a verdict its edges route. A check that never ran SHALL end with a failure class and no result: `toolchain_missing`, `spawn_error`, `protocol_error` or `rebase_conflict`.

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
- **WHEN** the job's images lack the contract's toolchain; the container cannot start; the job carries no checkout commit
- **THEN** `failed(toolchain_missing)`; `failed(spawn_error)`; `failed(protocol_error)`; none stores a result, and only the second creates a check container

#### Scenario: Check inputs (declaration: TestCheckStageLoadsActiveOnAWritableInput)
- **WHEN** an active declaration's check stage takes the output of an `rw-main` execute stage; of a read-only one
- **THEN** it loads; the load fails naming the check stage

### Requirement: Check settings from the repo contract
A check run SHALL read its toolchain and `[dev.check]` from `faro-contract.toml` at its pin of the main branch: `argv`, `timeout_s` (1..14400, default 1800), `output_bytes` (1024..64 MiB, default 16 MiB) and `env` (unique names of ASCII letters, digits and underscore, values given literally). A check run's wall budget (the merged check's too) SHALL be the repo's, never the task tier's, and intake and release SHALL refuse a repo contract that cannot be applied or serve the work type.

#### Scenario: A check as long as the S budget (core/task: TestACheckRunsWallBudgetOutlastsAnyRepoCheckTimeoutInEveryTier; prepare: TestTheLargestCheckTimeoutIsPublishedAndOnePastItIsRefused; step10: TestAnSTaskLandsThroughARepoCheckAsLongAsTheSBudget, TestCheckRunOnTheImplementOutputRoutesPassed)
- **WHEN** an S task's repo declares `timeout_s` 3600 under an S budget of 3600
- **THEN** the check passes and the task ends `checked`; a check run's wall budget is the largest `timeout_s` plus a fixed margin whatever the tier, which bounds only agent turns

#### Scenario: A nonsense check timeout (daemon: TestServeRefusesATaskWhoseRepoCheckTimeoutIsNonsense)
- **WHEN** a spec's repo declares `timeout_s` 0 or 1000000 at its main branch
- **THEN** intake refuses it `repo_contract_unusable` naming the repo and `timeout_s` and stores no task; a contract unreadable for want of the network refuses nothing

#### Scenario: A repo contract that cannot serve the work type (daemon: TestServeRefusesADevRepoTaskWhoseRepoContractHasNoDevSettings, TestServeRefusesReleasingADevRepoTaskWhoseRepoContractBroke)
- **WHEN** a `dev.repo` task is submitted, queued or in backlog, or a backlog one is released, for a repo whose main has no `faro-contract.toml`, no `[dev]` table or an unknown toolchain
- **THEN** it is refused `repo_contract_unusable` naming the repo and what is missing, stores nothing and leaves a released task in backlog; a work type with no `[dev]` stage takes a repo with no contract

#### Scenario: Published settings (step10: TestCheckRunOnTheImplementOutputRoutesPassed)
- **WHEN** the main branch's contract names the argv and an env list and omits `timeout_s` and `output_bytes`
- **THEN** the published job carries the toolchain's ref, the argv, that env, 1800 and 16777216

### Requirement: Declarations validated at startup (FR-11)
Every declaration in `work_types_dir` SHALL validate against `work-type.v2` and its `x-faro-loader-rules` (reachable stages, a kind's own sub-object only, outcomes from the result schema, an edge per outcome, aliases unique, file name = name, keys under the `common.v1` key rule, a gate edge only from an outcome carrying its kind's context, no `escalate` edge, an agent stage's `rw`, `rw-main` and `repo-toolchain` all together for one repo), and an invalid one SHALL stop startup.

#### Scenario: X-1 loader rules (step3: TestLoaderRejects; core/graph: TestGateEdgeRequiresMatchingOutcomeContext)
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

### Requirement: Stage permissions within the role's ceiling (FR-20)
A run SHALL get exactly its stage's declared permissions, each within its role's ceiling: one outside it SHALL fail config load and a task role whose ceiling lacks one SHALL be refused at intake (`role_incompatible`); `ro` reads its checkouts, `rw` writes only its run's writable workspace, a fresh `rw-main` checkout (whose writes leave the host only as a commit Faro builds) or the task's workdir; no agent stage SHALL get push, deploy, container mutations, sudo or writes to a live checkout.

#### Scenario: Read-only research turns (step10: TestResearchTurnsKeepTheContainerDefaults, TestPayloadAgentIsolationSettings)
- **WHEN** a research turn launches
- **THEN** no tool is denied, the checkout is read-only and nothing else of the host is writable

#### Scenario: Ceiling is a subset check (step10: TestRoleOverrideOutsideCeilingIsRefusedAtIntake; agentrun: TestARoleAskingForRwOutsideRwAllowedIsRefused)
- **WHEN** a role's ceiling lacks a permission its stage declares; a task names such a role for a stage allowing the override; a role asks for `rw` outside `roles.rw_allowed`
- **THEN** intake answers `role_incompatible` naming the stage and permission or `rw_allowed`, nothing stored

#### Scenario: Writable checkout only (step10: TestRwTurnMountsTheWholeCheckoutWritable)
- **WHEN** an `rw` turn launches
- **THEN** its own fresh checkout is the only writable host path besides its CLI directory

#### Scenario: Rw pairs with a writable workspace (declaration: TestRwPairsWithAWritableWorkspace)
- **WHEN** a declaration pairs `rw` with a `dir`, `workdir` without `rw`, `workdir` in slot one or many, or `workdir` on the repo toolchain
- **THEN** the loader refuses it; `rw` alone on `workdir` loads

### Requirement: Web is a declared permission
An agent stage MAY declare permission `web`, within its role's ceiling like any permission, and each of its turns SHALL pre-approve the CLI's own web tools; no turn SHALL deny a tool. A task's `options.web` SHALL be accepted only for a work type with an agent stage declaring `web`, and refused `option_not_allowed` otherwise.

#### Scenario: A web stage (step10: TestAStageMayDeclareWeb; step9: TestClaudeRunnerPreapprovesWebForAWebStage)
- **WHEN** a copy of research whose `execute` declares `ro` and `web` is applied and a task asks for web; its turn is planned; a turn of a stage without `web` is planned
- **THEN** the declaration loads and the task is stored; `--allowedTools` names `WebSearch` and `WebFetch` and nothing is denied; neither web tool is named

### Requirement: The dev.repo-lite work type
`dev.repo-lite` v7 SHALL ship `active`, naming no gap, for one repo: `implement` (role `dev`, `rw` on `rw-main`, input from `check` and itself, `faro/result.dev.v1`), then `check` (input from `implement`), both on image key `repo-toolchain`, then `deliver` (target `local-branch`, leasing the primary repo, input from `check`), ending `checked` with the outcome `faro/<seq>-<tail>@<commit>`; a failed check SHALL return to `implement` at most twice.

#### Scenario: Development graph (declaration: TestDevRepoLiteShipsActive)
- **WHEN** the shipped declarations load
- **THEN** `implement` `done` goes to `check`, `blocked` to a decision gate; `check` `passed` to `deliver`, `failed` to `implement` at most twice, then to a failure gate; `deliver` `delivered` ends `checked`, `rejected` opens a failure gate; capacities `agent-build`, `check`, `light`

#### Scenario: Released versions stay (declaration: TestShippedDeclarationsKeepTheirReleasedDigests; daemon: TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion)
- **WHEN** a shipped declaration has a released name and version; a database applied the released `dev.repo-lite` v1 and `faro serve` restarts on the shipped one with its bindings and a local clone per repo
- **THEN** its bundle digest is the released one; startup succeeds and health lists the shipped version active

### Requirement: Task-end notification by declaration
A declaration MAY set `notify_on_end` (default false) and a task spec MAY override it with a boolean; intake SHALL record the effective value on the task, which alone decides whether its end notifies. Every shipped work type but `agent.run` SHALL declare `true`.

#### Scenario: Notify on end (step6: TestTaskEndNotificationFollowsTheWorkTypeAndTheTask; declaration: TestShippedTypesNotifyOnEnd, TestShippedDeclarationsKeepTheirReleasedDigests)
- **WHEN** queued tasks are cancelled under each pair of declaration default and task override (none, true, false); the shipped declarations load
- **THEN** a `task_ended` per sink exactly where the override, else the default, is true; each shipped type but `agent.run` declares it

#### Scenario: Machine traffic is quiet (agentrun: TestAgentRunSucceedsWithTheValidatedOutput, TestOutputBreakingTheClientSchemaEndsTheTaskFailed)
- **WHEN** an `agent.run` task ends `done(succeeded)` or `done(failed)`
- **THEN** no `send_notification` is queued

### Requirement: Bounded edges
An edge to a stage MAY declare `max_traversals` (1..9) with an `exhausted` target, a `failure` gate or an end. The task SHALL take the edge while its succeeded runs of the edge's stage that ended on the edge's outcome, the ending run included, number at most `max_traversals`, and `exhausted` past it. Removing every bounded edge SHALL leave the graph acyclic.

#### Scenario: Bounded edge rules (declaration: TestBoundedEdgesLoadOnlyWhereTheyBreakEveryCycle)
- **WHEN** a cycle has no bounded edge; one of its edges is bounded; a bound lacks `exhausted` or `exhausted` lacks a bound; a bounded edge targets a gate or an end; `exhausted` names a decision gate, a kind `gate_kinds` lacks, both a gate and an end, or neither; `max_traversals` is 0 or 10; an `exhausted` end is missing from `terminal_outcomes`
- **THEN** the first fails naming a stage on the cycle, never one that only leaves it; the second loads; each other load fails

#### Scenario: Traversals counted (step3: TestBoundedEdgeCountsTraversalsThenOpensItsGate)
- **WHEN** `dev.repo-lite`'s check fails three times in a row, then its gate is answered `retry` and the check fails again
- **THEN** each of the first two failures starts an `implement` run whose input is that check's result and whose checkout is the newest `implement` output; the third opens a failure gate on that check run; `retry` queues the check, whose next failure opens the gate again

#### Scenario: Exhausted end (step3: TestExhaustedEdgeMayEndTheTask)
- **WHEN** a bounded edge's `exhausted` is an end and its outcome comes once more than its bound
- **THEN** the task ends `done` with that outcome and opens no gate

### Requirement: Protected outputs
An `rw-main` agent stage MAY declare `protect_outputs_of`, other `rw-main` execute stages, each once; its start job SHALL carry as `dev.protected_outputs` every output the named stages' runs recorded in the task, oldest first, each as stage, run, `base` and `commit`, whose changed paths the run may not change (run-isolation: "Protected outputs match exactly").

#### Scenario: Declared protection (declaration: TestProtectOutputsOfNamesWritableStages)
- **WHEN** `protect_outputs_of` names an `rw-main` execute stage; sits on an `ro-main` stage; names an unknown stage, a check stage, a read-only stage, the stage itself or one stage twice
- **THEN** the first loads; each other load fails naming the stage

#### Scenario: Outputs in the job (step3: TestImplementJobCarriesTheTestsOutput, TestImplementProtectsEveryTestsOutputAcrossAGate)
- **WHEN** `dev.repo`'s `implement` starts after `write_tests` recorded an output; starts again after `implement` recorded its own; starts after `write_tests` recorded one output ending `blocked` and, once answered, another
- **THEN** both jobs carry that `write_tests` output alone as protected, the first job's checkout is that output, the second's `implement`'s, and neither sets `writes_protected_paths`; the job carries both outputs, oldest first

### Requirement: A test author writes protected paths
An `rw-main` agent stage that some `protect_outputs_of` names, or that the `test_return` edge or a `protected_return` edge targets, MAY declare `writes_protected_paths`; its start job SHALL set it, so the run may change the repo contract's protected paths (run-isolation: "Protected paths from the repo contract"). Where a stage protects its output, what it writes stays protected as that output; `dev.repo` v9 protects none.

#### Scenario: Who writes protected paths (declaration: TestWritesProtectedPathsOnlyWhereItsOutputIsProtected; step3: TestDevRepoWalksTestsImplementCheckReviewDeliver, TestImplementProtectsEveryTestsOutputAcrossAGate)
- **WHEN** the shipped `dev.repo` loads; `writes_protected_paths` sits on a stage nothing protects and no test return targets, on a read-only stage, or stays on `write_tests` once nothing protects it and no test or protected return targets it; `write_tests` starts and resumes after a gate
- **THEN** only `write_tests` declares it; each load fails naming the stage; both jobs set it

### Requirement: The protected handoff
An edge declaring `protected_return` SHALL leave an `rw-main` agent stage on `protected_edit` or an integrate stage on `conflict_protected`, and lead to a stage that declares `writes_protected_paths` or to a decision gate. `dev.repo` v12 SHALL route both to `write_tests`, bounded twice and then a failure gate, which applies the change, resolves the conflict or refuses it, and the task continues through `implement`.

#### Scenario: The loader's rules (declaration: TestAProtectedHandoffLoadsOnItsMarkedEdges, TestAReturnRuleNeedsAProtectedReturnEdge, TestProtectedReturnMarksExactlyTheHandoffEdges, TestAProtectedHandoffGoesOnlyWhereProtectedPathsMayChange, TestAProtectedHandoffMayAskTheOwnerInstead, TestADeclarationWithoutAHandoffStillLoads)
- **WHEN** a declaration routes the handoff to the test author or to a decision gate; omits its edge or its marker; marks another edge; leads it back to `implement` or to a failure gate; returns from the read-only review; or declares none
- **THEN** the first two load, each other load but the last fails naming the stage and outcome or `protected_return`, and a declaration without a handoff loads as before

#### Scenario: The handoff runs (step3: TestAProtectedEditHandsTheTestAuthorItsDiff, TestTheTestAuthorRefusesAHandedEditWithAnUnchangedDone, TestAThirdProtectedEditOpensTheEdgeBoundGate, TestAConflictOnAProtectedPathGoesToTheTestAuthorRebased, TestAThirdProtectedConflictOpensTheEdgeBoundGate, TestAProtectedEditTheRulesDoNotReturnIsInvalidOutput)
- **WHEN** an implementer's `protected_edit` or an integrate `conflict_protected` is routed, the author answers, and a third one follows; a result names an outcome whose rule returns none
- **THEN** `write_tests`' job takes faro's result whole as its input (rebased onto the conflict's main for a conflict) and keeps `done` unchanged right after a protected edit; the third opens the edge-bound failure gate on its run; the other result is `invalid_output`

#### Scenario: Producing the outcomes (step10: TestAConflictOnAProtectedPathGoesToTheTestAuthorWithItsMarkers, TestAConflictOnOrdinaryPathsStillGoesToImplement)
- **WHEN** an integrate job's declaration routes `conflict_protected`, and the merge conflicts on a path the job protects or on others alone
- **THEN** the job carries `integrate.conflict_protected`; the first ends `conflict_protected`, the second `conflict`; a stage produces `protected_edit` or `conflict_protected` only where its rule or such an edge allows

#### Scenario: The owner decides instead (step3: TestAProtectedHandoffToADecisionGateAsksTheOwner)
- **WHEN** both edges lead to a decision gate and a protected edit and a protected conflict end
- **THEN** each opens a decision gate of source `protected_edit` on its run naming the paths, offering `owner_resolved` and `cancel` (offered on no other decision gate), `cancel` the default; `owner_resolved` runs the run's stage again with the answer as input

### Requirement: The dev.repo work type
`dev.repo` v2 SHALL ship `active` for one repo: `write_tests` (role `test-author`, writing the repo's protected paths) and `implement` (role `dev`, protecting `write_tests`' outputs), both `rw` on `rw-main` with `faro/result.tests.v1` and `faro/result.implement.v1`; `check`; `review` (role `reviewer`, `ro` on `ro-main` over `implement`'s output, `faro/result.review.v1`); `deliver` to `local-branch` from `check`, ending `checked`.

#### Scenario: Development graph (declaration: TestDevRepoShipsActive)
- **WHEN** the shipped declarations load
- **THEN** `dev.repo` is active with no gap: `write_tests` `done` and `test_right` go to `implement`, `implement` `done` to `check` and `test_wrong` to `write_tests` once, then a failure gate; `check` `passed` to `review` and `failed` to `implement` twice, then a failure gate; `review` `approve` to `deliver`, `changes` to `implement` twice, then a failure gate; every agent stage's `blocked` to a decision gate; `deliver` `delivered` ends `checked`, `rejected` opens a failure gate; review findings name a path, a line and a severity

#### Scenario: A scripted run (step3: TestDevRepoWalksTestsImplementCheckReviewDeliver)
- **WHEN** fake runs report tests written, code done, a passing check, review `changes`, code done again, a passing check, review `approve` and a delivery
- **THEN** the stages run in that order, the second `implement`'s input is the review's findings, and the task ends `checked` with the delivery's ref

#### Scenario: Review loops (step3: TestReviewChangesAreBoundedAndBlockedAsks)
- **WHEN** review answers `changes` three times; review answers `blocked` with a question
- **THEN** the third opens a failure gate on that review run with source `edge_bound`; a decision gate asks the question, and its answer runs review again

### Requirement: The test return
An edge MAY declare `test_return`: an implementing stage's outcome sends the task to another stage, which writes protected paths and answers back with an outcome whose `only_after` names that return; the declaration's only such edge, bounded. A return SHALL be outstanding, read from the task's runs, until the target ends an outcome routed straight back; which result each side may end with SHALL come from its stage's declared rules.

#### Scenario: An optional return (step3: TestDevRepoV9ImplementerMayChangeTheTests)
- **WHEN** a `dev.repo` v9 `implement` starts
- **THEN** `test_wrong` is allowed though no stage protects the test author's output: an implementer may fix a test itself

#### Scenario: Loader rule (declaration: TestTestReturnEdgeLoadsOnlyBetweenAnImplementerAndItsTestAuthor; worktype: TestTestReturnNeedsEachSideToReadTheOthersOutput, TestTestReturnNeedsBothAnswersToGoStraightBackUnbounded)
- **WHEN** `test_return` sits on a `test_right` or a `failed` edge, targets the source itself or a stage that does not write protected paths, has no unbounded `test_right` or `done` edge straight back (a bound or an exhausted gate on either), targets a stage without `test_right`, or leaves a side's `input_from` without the other stage or, for the source, without itself; two stages name `test_wrong` and `test_right` with no such edge
- **THEN** each of the first load fails naming `test_return`; the last loads with ordinary edges

#### Scenario: The round trip (step3: TestTestWrongReturnsTheTaskToTheTestAuthor, TestFixedTestsRunImplementFreshOnThem, TestTestRightKeepsTheTestsAndRunsImplementFresh)
- **WHEN** `implement` ends `test_wrong` after tests were written; the author then ends `done` or `test_right`
- **THEN** no gate opens (a `test_wrong` listing 20 tests included: the one return carries them all); the author's job holds the implementer's result, its recorded tree and the `answer` return; `implement` runs fresh with the author's result, every tests output protected and the `rerun` return, and a later `implement` run names none

#### Scenario: Answers need a return (step3: TestTestRightWithoutAReturnIsInvalidOutput, TestQuestionDuringAReturnKeepsItOutstanding, TestTestsAcrossAGateAreNoReturn)
- **WHEN** the entry author, or one resumed after a question with no return, ends `test_right`; the author asks a question while answering a return; two tests outputs surround a question
- **THEN** the first two runs fail `invalid_output`, each retried once by the ladder, as `test_right`'s `only_after` decides; the question keeps the return outstanding and its resumed job names it; no job names a return

#### Scenario: Questions during a return (core/task: TestTestRightAfterAnEditLeftBehindByAQuestionIsUnfit, TestAnAuthorAfterAQuestionSeesItsQuestionAndTheDispute)
- **WHEN** the author asks a question after editing a test and then ends `test_right`; the author resumed after a question is given its input
- **THEN** the `test_right` is `invalid_output`, retried once by the ladder, and no `implement` run follows, a question that recorded an output breaking `only_after`; the input is the author's own question with the implementer's `test_wrong` alongside, and the owner's answer is kept

#### Scenario: Typed payloads (step3: TestTestReturnPayloadsArePresentExactlyOnTheirOutcome)
- **WHEN** `test_wrong` lacks its tests (`dev.repo` v7 and later: 1 to 50 entries of `test` and `reason`, with one `evidence`), `done` names one, `test_right` lacks its reason
- **THEN** each body is `invalid_output`

#### Scenario: Opt-in (step3: TestOutcomesOfTheSameNameWithoutAReturnEdgeFollowTheirEdge, TestDevRepoV1TasksRouteAsBefore; results: TestAMemberNamedAfterAnOutcomeIsAnOrdinaryMember)
- **WHEN** a declaration without the edge and without rules for them ends `test_right` or `test_wrong` on an ordinary edge; a task pinned to `dev.repo` v1 ends `test_wrong`; a schema has members named after its outcomes
- **THEN** the ordinary edge is followed from the first run whatever the payload; the v1 result is `invalid_output`; the schema validates by its own keywords

#### Scenario: A stopping author (step6: TestStoppingTestAuthorsResultFitsByTheTaskHistory)
- **WHEN** the entry author is stopped for a capacity loss and reports `test_right`, or `done`
- **THEN** the first counts for nothing and the capacity loss retries it with no gate; the second stands

### Requirement: dev.repo's loops are bounded
A failed check and a review's `changes` SHALL each return `dev.repo` to `implement` at most twice; `test_wrong`, a red merged check and `recheck` once; from v10 an integrate conflict twice (v9 once). Past its bound a v9 edge SHALL end the task `done` with the outcome naming it and open no gate; a v8 task keeps its failure gate (`edge_bound`).

#### Scenario: Return once (step3: TestSecondTestWrongOpensAFailureGate; TestDevRepoV8TaskKeepsV8Rules)
- **WHEN** a `dev.repo` v8 `implement` ends `test_wrong` a second time; a v8 review answers `changes` three times
- **THEN** the failure gate opens on that run and `write_tests` does not run again

#### Scenario: Bounds end the task (step3: TestDevRepoV9ExhaustedReviewBoundEndsReviewExhausted, TestDevRepoV9ExhaustedBoundsEndTheTask, TestDevRepoV9PinnedTaskEndsOnItsSecondConflict)
- **WHEN** a v9 review answers `changes` three times; checks fail three times; `implement` ends `test_wrong` twice; integrate conflicts three times (a v9-pinned task: twice); the check on the merged tree fails twice
- **THEN** each ends the task `done` as `review_exhausted`, `check_exhausted`, `test_return_exhausted`, `conflict_exhausted` or `integrate_failed`, with no gate and no run; its `delivery_ref` is the `ref@commit` of the newest recorded output, `refs/faro/out/<implement run>@<commit>`, so a resubmit continues from that tree until retention

### Requirement: The test author may need no tests
A test author's stage MAY declare a `no_tests` outcome whose rule requires its reasons, an unchanged tree and no outstanding return (`not_after` the return), routed to `implement` as `done` is. Every job of a later stage SHALL carry those reasons while the author's newest succeeded run ended `no_tests`, and the `dev.repo` review SHALL judge them and block a change that needed tests.

#### Scenario: no_tests runs implement (step3: TestNoTestsRunsImplementAndShowsTheReasonsToTheReview, TestTestedTasksCarryNoNoTestsInput; results: the no_tests payload tests)
- **WHEN** the author ends `no_tests` with reasons and no output; a task whose author wrote tests
- **THEN** `implement` runs from the main pin with nothing protected and its inputs, the review's and a later `implement`'s name the reasons; no job of the tested task does

### Requirement: The implementer may change the tests
`dev.repo` v9 SHALL declare no `protect_outputs_of` on `implement`, so no implement job protects the test author's output and the harvest records an implementer's test edit as ordinary work; the repo contract's protected paths stay out of reach, an edit of them handed on since v12 ("The protected handoff"). `test_wrong` and its edge remain an optional return to the test author.

#### Scenario: Unprotected tests (step3: TestDevRepoV9ImplementerMayChangeTheTests; step10: TestAV9ImplementersEditOfTheTestsLandsWithoutAGate)
- **WHEN** a v9 `implement` starts after the tests, after a failed check and after a review's `changes`; the implementer deletes a test the author wrote
- **THEN** no job lists a protected output or an exact protected path, only `done` returns a protected edit, and `test_wrong` stays allowed; the edit lands with no gate

### Requirement: The review reads the test weakening
A read-only job SHALL carry in `inputs.test_weakening` the `test_weakening` items (run-isolation: "The harvest names test weakening") of every succeeded run of a stage it reads, oldest first. The `dev.repo` v9 review SHALL block an item the implement summary gives no written reason for, which returns the task to `implement` on `changes`. It is information, never a gate.

#### Scenario: A deleted test reaches the review (step3: TestDevRepoV9ReviewReadsTheTestWeakeningOfTheChange)
- **WHEN** an output records a deleted test, the review answers `changes`, a fixed output records none and a later review runs; another change weakens nothing
- **THEN** the first review job names the run and its items, `changes` goes back to `implement`, the later review reads the earlier items too, and the other job carries none

### Requirement: A later review round judges the delta
A read-only job whose stage has an earlier succeeded run on another output SHALL carry that run's result as `inputs.previous_review` and the commit it read as `repos[0].checkout.delta_base`. Its prompt SHALL put the delta before the whole patch, labelled context only, and ask whether the earlier blocking findings are fixed and the delta breaks a criterion; test_weakening and symptom-patch rules apply. Every review prompt SHALL call an input beyond realistic shipped sizes `non_blocking`.

#### Scenario: A second round (step3: TestALaterReviewRoundReadsThePreviousFindingsAndTheDeltaSinceTheCommitItRead; step10: TestALaterReviewRoundPromptPutsTheDeltaAndThePreviousFindingsBeforeTheContext; core/task: TestEarlierRoundIsTheReviewOfAnOlderOutputOnTheSameDiffBase, TestEarlierRoundIsNoneWhenTheReviewRerunsOnTheSameOutput; worker: TestALaterRoundPromptKeepsTheWeakeningAndSymptomPatchRulesOnTheDelta)
- **WHEN** a review answers `changes`, a fix follows a failed check and a second review runs
- **THEN** its job carries the first review's result and, as `delta_base`, the commit the first read, not a later output no round read; its prompt holds the delta before the whole patch and the narrowed question, and a first round's prompt holds neither
- **AND** `diff_base` stays the task's base, and a first round, another stage's job, a review rerun on the output the earlier one read (a decision gate's answer), or a change rebased onto a newer main by an integrate conflict carries neither field

### Requirement: A recheck reruns the check
`dev.repo` v9's `implement` SHALL end `recheck` only right after a failed check, on an unchanged tree, with a `recheck` member of 1 to 20 flaky tests and the evidence; its edge SHALL run `check` again on the same commit, bounded once. A task that lands after a recheck SHALL file, in the landing's transaction, one backlog task `flaky: <test>` per distinct test, a `defect` at tier S in the parent's repo whose brief is the evidence.

#### Scenario: A flaky check (step3: TestDevRepoV9RecheckRunsTheCheckAgainOnTheSameTree, TestDevRepoV9RecheckOutsideAFailedCheckIsInvalidOutput; step6: TestATaskThatLandsAfterARecheckFilesItsFlakyTest)
- **WHEN** a failed check is answered `recheck` and passes on its rerun, the task landing; a second recheck; `recheck` after the tests, a review, a red merged check, with an output or without its member
- **THEN** the check reruns on the same commit with no gate and the landing files one `flaky: <test>` task; the second ends `check_exhausted`; each other is `invalid_output` and no check runs

#### Scenario: Failing-test evidence needs no full run (step3: TestDevRepoV11RerunWithFailingTestEvidenceAndNoFullRunIsAccepted, TestDevRepoV11RecheckWithFailingTestEvidenceAndNoFullRunIsAccepted, TestDevRepoV10PinnedTaskKeepsResultImplementV5; results: failing_test_evidence_test.go)
- **WHEN** `dev.repo` v11's `implement` ends `rerun` or `recheck` with only the failing tests, their FAIL or timeout lines and why the failure is not the change's, and no full run
- **THEN** it is accepted with no gate, as `faro/result.implement.v6` (v5's shape, new descriptions) says: Faro's check and integrate stages re-run the full suite themselves; a task pinned to v10 keeps v5

### Requirement: The agent.run work type
`agent.run` v3 (zero repos, `notify_on_end` false, `intake.client_result` true, `ends_on_failure` `invalid_output`, gate kinds `failure` alone) SHALL run one `execute` stage (capacity `agent`, image `agent`, `rw` and `web`, workspace `workdir`, role `agent-run`, role override allowed) on `faro/result.agent-run.v1`, `done` ending `succeeded` and `declined` ending `declined`, with terminal outcomes `succeeded`, `declined` and `failed`.

#### Scenario: Declined presence (step10: TestAgentRunDeclinedIsPresentExactlyWhenDeclined)
A result's `declined` is present exactly when its `status` is `declined`, as its `output` exactly when `done`.
- **WHEN** a turn returns declined without a reason, done with one, or declined with an output
- **THEN** the run fails `invalid_output` at `/declined` or `/output`, and declined with its reason ends the task `declined`

#### Scenario: Declaration (declaration: TestAgentRunDeclaresOneExecuteStageWithoutDelivery)
- **WHEN** the shipped declaration loads
- **THEN** it holds the stage, edges, outcomes and intake above, its stage declares `rw` and `web` on `workdir`, and its envelope's `output` and `declined` are nullable members

#### Scenario: Loader rules (declaration: TestEndsOnFailureNeedsAFailedEndAndNoWait)
- **WHEN** a declaration lists `ends_on_failure` without the terminal outcome `failed`, or lists `limit`
- **THEN** the load fails naming `ends_on_failure`

### Requirement: A client result schema at intake
A task spec MAY carry `inputs` and `result_schema` only for a declaration with `intake.client_result`, else `option_not_allowed`; such a declaration SHALL require `result_schema`, an object node of the agent keyword profile at most 64 KiB canonical, else `result_schema_invalid`; both SHALL be hashed into `submit_sha256` and kept on the task.

#### Scenario: Intake refusals (agentrun: TestAgentRunIntakeRefusesAMissingOrUnfitResultSchema, TestOtherWorkTypesRefuseInputsAndResultSchema)
- **WHEN** an `agent.run` spec lacks `result_schema`, or carries one with `pattern`, `oneOf`, an open object, a root that is no object or over 64 KiB; a `research` spec carries either member
- **THEN** `422 result_schema_invalid` with a detail at `/result_schema`; `422 option_not_allowed`; nothing is recorded and the key stays free

#### Scenario: Idempotent resubmit (agentrun: TestAgentRunResubmitWithTheSameKeyIsIdempotent)
- **WHEN** a spec with files is resubmitted with the same key and bytes; with the same key and another `result_schema` or another file's bytes
- **THEN** `200`, the first task's id and no second copy of its files; `409 idempotency_conflict`

### Requirement: The client schema checks the output
A run of a client-result task SHALL carry the task's schema in its job, validate the envelope's `output` against it with the agent text rule, and end `failed(invalid_output)` naming each violation's pointer when `output` breaks it or is missing on `done`.

#### Scenario: Output checked (step10: TestAgentRunOutputIsCheckedAgainstTheClientSchema; agentrun: TestAgentRunJobCarriesTheClientSchemaAndInputs)
- **WHEN** the agent ends `done` with an output the schema accepts; with one missing a required member; the start job is read
- **THEN** a succeeded run whose result holds the output; `failed(invalid_output)` with a violation under `/output`; the job holds the schema and the manifest

### Requirement: Declared outcome rules
An execute stage MAY declare `agent.outcomes`, one rule per outcome, as `work-type.v2` defines them. The loader SHALL check them last and refuse a rule naming an outcome or member (or `status`) its schema lacks, a precondition naming an outcome its stage cannot produce, a tree policy off `rw-main` or `protected_edit = "return"` off an `rw-main` stage;  Config load SHALL need a rule per outcome of every active execute stage, with a `tree_policy` on `rw-main`.

#### Scenario: Loader rules (declaration: TestOutcomeRulesNameOnlyDeclaredMembersAndOutcomes, TestTreePolicyOnlyOnRwMainStages, TestProtectedReturnOnlyWhereAProtectedReturnEdgeLeaves)
- **WHEN** a rule names an outcome its schema lacks, a member it lacks or `status`; `only_after`, `not_after` or `tree_policy_after` names a stage the declaration lacks or an outcome its stage cannot produce; a read-only stage's rule sets `tree_policy` or `tree_policy_after`; `protected_edit = "return"` sits on a stage no `protected_return` edge leaves (the test author, an implementer without one) or on the read-only review
- **THEN** each load fails naming the stage and what it got wrong; today's rules load

#### Scenario: Config needs every rule (step5: TestConfigRefusesAnActiveDeclarationWithoutOutcomeRules)
- **WHEN** an active declaration's execute stage declares no outcomes, no rule for one outcome, or an `rw-main` rule without `tree_policy`
- **THEN** config load fails naming the stage and what it lacks; with every rule declared it loads

#### Scenario: A stored declaration without rules (declaration: TestStoredDeclarationsWithoutOutcomeRulesStillLoad; daemon: TestServeRefusesALiveTaskPinnedToAStageWithoutOutcomeRules)
- **WHEN** a released declaration stored without `outcomes` loads; `faro serve` starts with a queued task pinned to one
- **THEN** it loads for history; startup is refused naming the task, the work type and the stage, appending nothing and leaving no socket

### Requirement: Core resolves outcome rules into the start job
Core SHALL carry each rule of an execute run's stage in its start job: `allowed` from `only_after` and `not_after` read on the newest succeeded run before it, the stage's own `blocked` runs without output aside; one `tree_policy`, `tree_policy_after` applied; required members, and as forbidden every member another outcome requires; and the outcome a protected edit returns as. Worker and core SHALL refuse a result breaking them `invalid_output`.

#### Scenario: Resolved rules (step3: TestStartJobCarriesTheResolvedOutcomeRules)
- **WHEN** jobs are built for the first author, the first `implement`, a returned author, `implement` after its `test_right`, after `no_tests`, after a review's `changes`, after a red merged check, and the review
- **THEN** `no_tests` is allowed and `test_right` not before a return, the reverse during it; `done` is `empty_commit` right after `done` or `test_right` of the author and `changed` otherwise; `rerun` is allowed only after the red check; the review's rules have no tree policy

#### Scenario: Preconditions (step3: TestRerunOutsideARedMergedCheckIsInvalidOutput, TestARerunAfterAQuestionThatRecordedAnOutputIsInvalidOutput, TestNoTestsOutsideItsRuleIsInvalidOutput, TestTestRightWithoutAReturnIsInvalidOutput)
- **WHEN** `rerun` follows anything but a red merged check, or a question of implement's own that recorded an output; `no_tests` answers an outstanding return; `test_right` answers none
- **THEN** the job says not allowed and the result is `failed(invalid_output)`, retried once by the ladder; a question without an output keeps `rerun` allowed and integrate runs again

#### Scenario: Members (outcomerule: TestViolationsJudgeAResultByItsOutcomesRule; step10: TestARequiredMemberIsCheckedByItsOutcome)
- **WHEN** the test author ends `no_tests` with its reasons null; ends `done` carrying a `test_right`
- **THEN** each is `failed(invalid_output)` before any harvest write, its validator errors naming `/no_tests` with keyword `required`, `/test_right` with keyword `forbidden`, which the retry's job names

#### Scenario: Names are data (step3: TestRenamedOutcomesFollowTheirDeclaredRules)
- **WHEN** a declaration's test author keeps its tests with `tests_stand` instead of `test_right`, its rules renamed with it, and ends it on the entry run, then after a `test_wrong`
- **THEN** the first is `invalid_output`; the second answers the return, `implement` runs on the rerun side with `done` `empty_commit`

### Requirement: The shipped declarations declare their outcome rules
`dev.repo` v9, `dev.repo-lite` v9, `research` v7 and `agent.run` v3 SHALL ship today's outcome behaviour as declared rules, and each released version SHALL keep its digest, `agent.run` v2's included.

#### Scenario: Shipped rules (declaration: TestShippedDeclarationsDeclareTodaysOutcomeRules, TestShippedDeclarationsKeepTheirReleasedDigests)
- **WHEN** the shipped declarations load
- **THEN** `write_tests`: `done` changed, `blocked` any, `test_right` unchanged requiring `test_right` only after `implement` `test_wrong`, `no_tests` unchanged requiring `no_tests` not after it; `implement`: `done` changed but `empty_commit` after `write_tests` `done` or `test_right`, `blocked` any, `test_wrong` any requiring `test_wrong`, `rerun` unchanged requiring `rerun` only after `merged_check` `failed` (v14; earlier versions: `integrate` `failed`), `recheck` unchanged requiring `recheck` only after `check` `failed`; none returns protected edits; `dev.repo-lite`: `done` changed, `blocked` any; `agent.run`: `done` requiring `output`, `declined` requiring `declined`; the rest empty
- **AND** each released version keeps its digest

### Requirement: A role may declare its toolchain image
A role's role.yaml MAY declare `image`, the key of a configured `[images.<key>]` row (never `repo-toolchain`), checked at intake; an `agent.run` execute run in that role, whose stage does not declare `repo-toolchain`, SHALL start on that row's ref instead of the stage's declared image, with the stage's permissions, workspace and network unchanged.

#### Scenario: A role's image (agentrun: TestAgentRunInARoleWithAnImageLaunchesOnThatImage, TestARoleAskingForRwOutsideRwAllowedIsRefused)
- **WHEN** a role declares `image = "video"` and an `agent.run` task names it; a role declares an image with no row, or `repo-toolchain`
- **THEN** the start job's agent image is the video row's ref, read-only with no repo; roles without `image` stay on `agent`, and the same role on another work type keeps that type's image; intake answers `role_incompatible` naming the image

### Requirement: A task enters at its tier's stage
A declaration MAY map a task tier to an entry stage (`entry_by_tier`); a task SHALL be claimed at that stage, or at `entry` for an unlisted tier. The loader SHALL refuse a tier other than S, M or L and a stage the declaration lacks, and count a stage reachable from `entry` or any tier's entry.

#### Scenario: Tier entry (declaration: TestEntryByTierIsAValidatedDeclarationRule, TestDevRepoV13EntersMAndLTasksAtDesignAndSTasksAtWriteTests; step3: TestDevRepoV11PinnedMTaskEntersAtWriteTests)
- **WHEN** a tier names a stage the declaration lacks, an unknown tier, or a stage no entry reaches; a stage only a tier's entry reaches; an M task is pinned to v11
- **THEN** the first three fail naming what is wrong, the fourth loads; v11 enters the M task at `write_tests`

### Requirement: A stage carries earlier results as context
An execute stage MAY list execute stages, itself included, in `context_from`; each of its jobs SHALL carry as `inputs.context` the stored result of the newest succeeded run before it of each listed stage that has one, in listed order, beside its `input_from` result. The loader SHALL refuse the key on another kind, a stage the declaration lacks, a non-execute stage or a stage listed twice.

#### Scenario: Context rules (declaration: TestContextFromIsAValidatedDeclarationRule; step3: TestDevRepoReviewChangesDoNotRerunDesign)
- **WHEN** a stage lists a missing, a check or a deliver stage, sits on a check stage, or lists one twice; another execute stage and itself are listed; review answers `changes`
- **THEN** each refusal names the stage and `context_from`, the others load; the implement job keeps the first note

### Requirement: dev.repo designs M and L tasks first
From v13 an M or L `dev.repo` task SHALL start at `design`, a read-only `architect` run on `ro-main` writing `faro/result.design.v1`, whose `done` goes to `write_tests` with no gate and whose `blocked` opens a decision gate; an S task SHALL start at `write_tests`. `write_tests`, `implement` and `review` carry the note as context.

#### Scenario: Design first (step3: TestDevRepoMAndLTasksDesignFirstAndHandTheNoteToTestsImplementAndReview, TestDevRepoSTaskSkipsDesignAndRunsAsBefore, TestDevRepoBlockedDesignOpensTheDecisionGate; step6: TestTheWriterRunsAnMDevRepoTasksDesignFirstAndHandsItsNoteOn, TestTheWriterRunsAnSDevRepoTaskFromWriteTests)
- **WHEN** an M or L task and an S task run; a design ends `blocked`
- **THEN** the M or L task designs first and its note reaches the tests, implement and review jobs; the S task never runs design; the blocked design opens a decision gate whose answer reruns it

#### Scenario: Design result (results: TestDesignResultCarriesABoundedNoteOrAQuestion, TestReviewV3AddsRedesign)
- **WHEN** a design ends `done` with a note of 12000 characters or more, or without one; `blocked` with a question; review answers `redesign`
- **THEN** only a note of 1 to 12000 characters on `done` and the question on `blocked` fit; `redesign` is review v3's outcome

### Requirement: A review may send the task back to design once
`dev.repo` v13 `review` SHALL end `redesign` when a finding holds the design note itself wrong; the task SHALL return to `design`, which reads the findings and its own earlier note, at most once, and a second `redesign` SHALL open a `failure` gate. A `changes` round SHALL never rerun `design`.

#### Scenario: Redesign bound (step3: TestDevRepoReviewRedesignReturnsToDesignOnceThenOpensAFailureGate)
- **WHEN** a review answers `redesign` twice
- **THEN** the first reruns design, whose new note reaches the next tests, implement and review; the second opens a failure gate on that review run with no new run

### Requirement: A task pins its declaration and its bundle (FR-12)
A task SHALL pin its work type's name, version and bundle hash at intake, unaffected by later declaration or schema changes: the SHA-256 of the RFC 8785 canonical JSON of `{"declaration": D, "result_schemas": {id: sha256}}`, each id a result schema its stages name and each sha256 that schema's canonical digest.

#### Scenario: Pinned declaration (step6: TestQueuedPinnedExecuteRole)
- **WHEN** a declaration changes after intake
- **THEN** the queued task keeps its pinned version and execute role

#### Scenario: Bundle hash (results: TestBundleHashCoversItsResultSchemas)
- **WHEN** only a declaration's result schema changes
- **THEN** its hash changes, and equals the bundle formula

### Requirement: The integrate stage lands a checked tree
`dev.repo` from v16 SHALL end with an `integrate` stage after `deliver`, on the `light` capacity with no container and the task's repo lease. It SHALL squash the checked change onto the remote's main and push it, the `live_path` and the branch deletion only when that tree is exactly the passed check's, storing `faro/result.integrate.v4`: `landed` naming that check as `checked_by`, `skipped`, `conflict`, `conflict_protected` (where routed) or `unchecked`.

#### Scenario: Two tasks land in sequence (step10: TestTwoTasksOnOneRepoLandOnMainInSequence)
- **WHEN** two tasks of one repo run in parallel and both pass check, review and delivery
- **THEN** their integrate runs are never admitted together; the second squashes onto the first's commit and lands through a merged check, the remote's main and the `live_path`'s only move fast-forward and no task branch is left

#### Scenario: An unmoved main lands the checked tree (step3: TestIntegrateOnAnUnmovedMainLandsReusingTheCheck; step10: TestTheCheckArchivesTheTasksOpenSpecChangeAndIntegrateLandsThatTree)
- **WHEN** the task adds an OpenSpec change and main did not move since its check ran
- **THEN** the check archived the change before its command, so the landed commit's tree is exactly the checked one, with the archived spec and neither the change nor the archive folder; the landing names that check as `checked_by` and no integrate container, archive or second check ran

#### Scenario: A moved main sends the merged commit to a check (step3: TestAMovedMainSendsTheMergedCommitToTheMergedCheckThenLands, TestALandingAfterAMergedCheckNamingTheEarlierCheckIsInvalidOutput, TestMainMovingAFourthTimeEndsTheTaskUncheckedExhausted; step10: TestMainMovingAfterEachCheckSendsTheNewerMergedCommitToAnotherMergedCheck)
- **WHEN** main moves after the check passed, and again while the merged check runs
- **THEN** each integrate ends `unchecked` with the merged commit as its output and nothing pushed, `merged_check` checks that commit, and the integrate after it lands only the tree that check passed, naming it; a landing naming any other check is `invalid_output`; a fourth `unchecked` ends the task `unchecked_exhausted` with no gate

#### Scenario: Returns (step10: TestAConflictReturnsToImplementAndTheRebasedChangeLands, TestASecondConflictOpensAFailureGate, TestARedMergedCheckReturnsToImplementOnTheMergedCommitAndItsFixLands)
- **WHEN** the change conflicts with main, or the merged commit's check is red
- **THEN** nothing lands, `implement` takes the result as its input (a red merged check on the merged commit) and its rework lands; a second conflict opens a failure gate, a second red merged check ends the task `integrate_failed`

#### Scenario: Rerun after a red merged check (step3: TestARerunAfterARedMergedCheckRunsTheMergedCheckAgain, TestASecondRedMergedCheckAfterARerunOpensTheGate; step10: TestARerunAfterARedMergedCheckLandsTheMergedTree, TestNoTestsWithAChangedTreeIsRefused)
- **WHEN** the merged check is red for a reason that is not the change's and `implement` re-runs it green on the unchanged tree
- **THEN** it ends `rerun` with the evidence, the merged check runs once more on the same commit and then integrate lands it with the change's own summary in its message, and a second red merged check ends the task `integrate_failed`; a `done` with no change is still refused, a `rerun` anywhere else, with an output or without its evidence is `invalid_output`

#### Scenario: Opting out (step10: TestARepoThatOptsOutKeepsItsBranchAndEndsChecked; step3: TestDevRepoV2TasksEndCheckedAtTheirDelivery)
- **WHEN** the repo contract says `integrate = "none"`; a task is pinned to `dev.repo` v2
- **THEN** the first ends `checked` with no container and its branch kept; the second ends `checked` at its delivery

#### Scenario: Integrate rules (declaration: TestIntegrateStageLoaderRules)
- **WHEN** an integrate stage lacks the task's repo lease, names an image, takes a stage but a check, sets another sub-object, or a read-only stage takes its result
- **THEN** the load fails naming the stage

#### Scenario: Retry after a push (step10: TestARetryAfterALandedPushFinishesOnTheLandedCommit, TestARetryAfterTheRemotePushMovesTheLiveCheckoutToTheLanding)
- **WHEN** an integrate run dies after its push to the remote, before its result and before deleting the task's branch
- **THEN** its run ends `lost`; the retry ends `landed` on the pushed commit, whose tree is the checked one, with no new commit, the `live_path` follows and the branch is deleted

#### Scenario: Conflict commit kept (step10: TestAConflictKeepsMainsCommitReadableWhileTheReturnedImplementRuns)
- **WHEN** main's head conflicts with the change and exists only on the remote
- **THEN** from the start to the end of the returned implement run a ref of Faro's clone holds that commit and the run's workspace reads it

#### Scenario: Remote first (step10: TestALandingBuildsOnTheRemotesMainAndTheLiveCheckoutFollows, TestADirtyLiveCheckoutFailsTransientAfterTheRemoteHoldsTheLanding)
- **WHEN** the owner pushed to the remote and the `live_path` lags; or the `live_path` has uncommitted edits
- **THEN** the landing's parent is the remote's head and the `live_path` fast-forwards to it; with a dirty `live_path` the remote holds the landing, the run ends `failed(transient)` and the owner's edits stay

### Requirement: The landing takes the change's own summary
The integrate message's summary SHALL be that of the newest run of the change's stage that recorded an output, never a run that recorded none (a `rerun`, a question).

#### Scenario: After a question and a rerun (step3: TestALandingAfterAQuestionAndARerunKeepsTheChangesSummary, TestAMovedMainSendsTheMergedCommitToTheMergedCheckThenLands)
- **WHEN** after a red merged check `implement` asks a question with no output, then ends `rerun`
- **THEN** the second integrate's message carries the change's own summary, neither the question's nor the rerun's

### Requirement: The merged check stage
`dev.repo` from v16 SHALL declare `merged_check`, a check-kind stage on the `check` capacity reading integrate: `unchecked` goes to it at most three times, `passed` back to `integrate`, `failed` to `implement` once. Its run SHALL check out the merged commit integrate recorded and be placed like the check stage.

#### Scenario: The merged check is a placed check (step6: TestAMergedCheckIsPlacedOnTheFirstNodeThatFits, TestAMergedCheckNoNodeFitsWaitsInTheHostQueueOnOneRun)
- **WHEN** an integrate ends `unchecked` and the merged check is admitted with a node that fits, and with none
- **THEN** the first runs on that node and the second waits as one run of the host queue; every integrate job and broker request carries `light` and no placement

#### Scenario: A red merged check (step3: TestARedMergedCheckReturnsToImplementOnTheMergedCommit, TestASecondRedMergedCheckEndsTheTaskIntegrateFailed)
- **WHEN** the merged check fails
- **THEN** `implement` starts on the merged commit with the check's verdict as its input and may end `rerun` there; a second red merged check ends the task `integrate_failed` with no gate

### Requirement: A check run archives the OpenSpec changes it checks
A check run SHALL, before its argv, archive every OpenSpec change its commit adds or edits over the main branch's pin (`openspec archive <id> -y`, in byte order, each on the host in a fresh container), and when any was archived record the archived tree, without the changes archive folder, as one commit on its checkout commit: held by the run's out ref, its output and its result's commit, and the tree its argv checks. A failed archive SHALL be the check's failed verdict.

#### Scenario: The check archives (step10: TestTheCheckArchivesTheTasksOpenSpecChangeAndIntegrateLandsThatTree, TestATaskOnABaseBranchArchivesTheBaseBranchsOpenSpecChange)
- **WHEN** the task, or its base branch, adds an OpenSpec change
- **THEN** the check ran `openspec archive` once and then its argv, on the archived tree, which is the delivered and landed one

### Requirement: Data terms are config data
A routing candidate SHALL declare `data_use` (`none`, `retains`, `trains`) when its model runs under third-party terms and none when it runs under its account's own paid terms; config load SHALL refuse a routing row with no candidate lacking `data_use`, and a role's `default_model` that declares one SHALL be refused at intake and in the scheduler, so no repo is left without a route.

#### Scenario: Refusals (deploy: TestValidateRefusesRoutingRowWithOnlyDataUseCandidates, TestValidateAdmitsAnOpencodeAccountByItsHome, TestNoShippedWorkTypeRoutesToOpencode; opencode: TestCheckRoleRefusesDefaultModelWithDataUse)
- **WHEN** a row lists only candidates with `data_use`, an opencode account is named by its home, the shipped work types are read, a role default declares `data_use`
- **THEN** the row and the role are refused, the account admitted, and no shipped work type routes to opencode

### Requirement: A client's working folder
A task spec MAY carry `workdir` only for a work type with an agent stage on workspace `workdir` (`option_not_allowed` elsewhere): a canonical existing directory strictly under a `workdir_roots` root of its submitting client, else `422 workdir_refused` at `/workdir` and nothing recorded, judged again at release against the submitter's roots. It SHALL be hashed into `submit_sha256`, and the job SHALL carry it with those roots as `paths.workdir`.

#### Scenario: A workdir under the client's root (agentrun: TestAgentRunTakesAWorkdirUnderTheClientsRoot)
- **WHEN** a client's `agent.run` task names a folder under its root; another names none
- **THEN** the first is stored with its workdir and its job runs `rw` and `web` on `workdir` with `paths.workdir` naming the folder and the client's roots; the second's job names none

#### Scenario: Refused at intake (agentrun: TestAgentRunIntakeRefusesAWorkdirOutsideTheClientsRoot, TestOtherWorkTypesRefuseAWorkdir)
- **WHEN** a task names a folder outside every root, through a symlink out of the root or inside it, missing, a file, the root itself, another client's root, or any folder from a client with no row; a `research` task names one
- **THEN** each agent.run task is `422 workdir_refused` at `/workdir` and nothing is recorded; research is `422 option_not_allowed`

#### Scenario: Release checks the submitter's roots (agentrun: TestReleaseChecksTheWorkdirAgainstTheSubmittersRoots)
- **WHEN** the owner releases a backlog task of client A; a task whose folder was removed meanwhile is released
- **THEN** the first is queued; the second is `workdir_refused` and stays in backlog

#### Scenario: The path rule (agentrun: TestGrantedDirGrantsACanonicalDirStrictlyUnderARoot)
- **WHEN** `GrantedDir` judges a folder under a root, a deeper one, a relative or unclean path, a sibling whose name extends a root's, a symlink or a path through one, a missing folder, a file, a root itself, and any folder with no roots
- **THEN** it returns the granting root for the first three and refuses the rest with its reason

### Requirement: Only a declared stage takes a model request
A stage agent SHALL take a task's model request only when its declaration sets `model_override`; `agent.run` v4 sets it on `execute`, and no `dev.repo`, `dev.repo-lite` or `research` stage does, so one request never puts tests, implement and review on one family.

#### Scenario: The flag is data (declaration: TestOnlyAgentRunLetsATaskRequestItsModel)
- **WHEN** the shipped declarations are loaded
- **THEN** only `agent.run`'s `execute` sets `model_override`, and `agent.run` is version 4
