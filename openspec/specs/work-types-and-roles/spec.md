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
A new execution primitive SHALL need an enum value and — when it creates runs — a `StageAdapter` in `worker` (prompt, output contract, invocation kind), an external tool behind it a port adapter, and an unhandled kind SHALL fail the `exhaustive` lint.

#### Scenario: Exhaustive switches (step1: TestLintConfig)
- **WHEN** a switch over a kind misses a value but has `default`
- **THEN** the lint fails

### Requirement: The research work type (FR-15)
`research` (aliases `research.repo`, one repo; `research.multi`, two or more) SHALL be the read-only investigation type of `config/work-types/research.json`: `execute`, whose `blocked` asks a `decision` gate, then `deliver` of its result to target `vault` under the lease of configured repo `second-brain`, a rejected delivery opening a `failure` gate; its stages declare no `web`.

#### Scenario: Research declaration (step10: TestResearchDeclaresNoWeb, TestResearchIntakeRefusesWeb)
- **WHEN** the shipped declaration loads; a spec asks for web access; an alias is submitted
- **THEN** each agent stage is granted `ro` alone; intake refuses the web option, as no stage declares `web`; the alias expands while `submit_sha256` hashes the caller's request

#### Scenario: Declared needs (declaration: TestResearchDeclaresItsStageNeeds)
- **WHEN** the shipped declaration loads
- **THEN** each stage holds the declaration's capacity, lease, input, role, workspace, image and guidance, and a load changes nothing between two reads

### Requirement: Roles at the resolved commit (FR-19)
A role SHALL be `roles/<id>/role.yaml` in agent-skills with its ordered instruction files and its own bridge (`work_types`, `permission_ceiling`, `default_model`, `image`), read at the commit the job records by `git show --no-replace-objects` and validated when read (strict YAML, `status: active`, regular files, no `null`). Intake and prepare SHALL refuse an unknown or incompatible role, `rw` outside config's `roles.rw_allowed` and an image config lacks.

#### Scenario: Role loading (step5: TestRolesAtAppliedCommit, TestRoleManifestValidationAtLoad)
- **WHEN** the ref moves or the worktree is dirty; a manifest breaks a rule; a role.yaml asks for `rw` outside `roles.rw_allowed`
- **THEN** bytes and bridge still come from the job's commit; the load fails, naming the role and `rw_allowed` for rw

#### Scenario: Main is followed (step5: TestAPushToMainIsUsedOnceAMinuteHasPassed, TestABrokenRoleOnMainLeavesTheOtherRolesUsable)
- **WHEN** a commit is pushed to the agent-skills remote; the remote fails; a role.yaml on main is broken; a role is removed
- **THEN** faro fetches its clone at most once a minute and resolves `agent_skills.ref` (a branch or a commit) when a task is taken or a stage prepared, so the next stage uses the push with no restart and records its commit; the last fetched commit stands; only the broken role is left out; the removed role's work waits and the other work keeps scheduling

### Requirement: Workspaces by repo count
An agent stage SHALL declare its workspace kind per repo count, `dir` or `workdir` for 0, `ro-main` for 1, `ro-main-set` for 2+ repos or `rw-main` for one, a slot non-null exactly when `intake.repos` takes its count, each checkout private, pinned and read-only but `rw-main`'s; `workdir` sits in slot zero alone; a deliver stage's workspace SHALL be `dir`, its Deliverer working in the target's clone.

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
Every stage kind except `human` SHALL name a capacity key, resolved through `[capacity.<key>]` into the start job as `{key, cpu_tokens, mem_mib}`, the whole need with the wall budget as longest hold, mapped to resources only by the broker adapter; a `human` stage SHALL omit capacity; an agent or check stage SHALL name an image key through `[images.<key>]`, except reserved `repo-toolchain`; an unknown key on an active declaration SHALL fail config load.

#### Scenario: Needs in the job (h2: TestH2_AC_3_ResourceProfilesAndCompleteJob; step3: TestStartJobsCarryTheDeclaredNeeds)
- **WHEN** a start job is built for each stage kind, research's execute and deliver runs among them
- **THEN** each is complete and schema-valid and carries its stage's capacity row; the agent job the image reference, the guidance and the declared permissions; the deliver job the lease repo and fencing token

#### Scenario: A row of 0 cpu_tokens (step5: TestConfigLoadsZeroCPUTokenCapacityRow; step7: TestZeroCPUTokenRowIsRequestedAsZero)
- **WHEN** a capacity row, a stage's or the `remote-check` host share, asks for 0 `cpu_tokens`
- **THEN** config loads, the start job and the work-type read validate, and the broker request carries 0 tokens
- **AND** `mem_mib` stays at least 1

#### Scenario: Unknown keys (step5: TestConfigRefusesUnknownCapacityOrImageKey)
- **WHEN** a stage names a capacity or image key config lacks; any image row's reference, named by a stage or not, is not pinned by digest; a row key breaks the key rule
- **THEN** config load fails naming the key or reference

#### Scenario: Reserved toolchain key (step5: TestConfigLoadsAnRwStageWithoutAToolchainRow)
- **WHEN** an active `rw` stage on `rw-main` names image `repo-toolchain` and config has no such row; its role's ceiling lacks `rw`
- **THEN** config loads; config load fails naming `rw`

### Requirement: The repo contract's dev settings (NFR-16)
Faro code SHALL hold no repo-specific rule: per-repo behaviour comes from `faro-contract.toml` (`repo-contract.v1`) at the run's pin. An `rw-main` run SHALL take its toolchain (a config `[images.<key>]` key), protected paths, `/scratch` size and check argv from its `[dev]` on the main branch, never the task's base; without `[dev]` it SHALL end `protocol_error`, with a key config lacks `toolchain_missing`, before any container.

#### Scenario: Repo contract (step8: TestPrepareValidatesRepoTempRoot, TestPrepareRejectsOversizedRepoContractBeforeReading)
- **WHEN** the contract names a temp root; the contract blob is oversized or invalid
- **THEN** the run uses it; `protocol_error` before the blob is read
- **AND** residual: the contract's `env` is schema-checked only and never reaches the run

#### Scenario: The main branch decides (step10: TestRwRunReadsDevFromTheMainBranch)
- **WHEN** the task's `base_branch` holds a contract naming another toolchain and other protected paths
- **THEN** the container runs the main branch's toolchain image, whose ref the published job records, its paths are protected, and the checkout holds the base branch's files

#### Scenario: Missing dev or toolchain (step10: TestRwRunWithoutDevOrToolchainStartsNoContainer)
- **WHEN** the main branch's contract lacks `[dev]`; names a toolchain key config lacks
- **THEN** `failed(protocol_error)`, the worker's warning naming the repo and `[dev]`; `failed(toolchain_missing)` and a failure gate; neither creates a container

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

#### Scenario: Schema load (results: TestResultSchemaProfileAtLoad, TestUnknownResultSchemaFailsTheLoad)
- **WHEN** a schema uses a refused keyword, a node without one `type`, an `anyOf` other than untyped over branches of distinct single types, an `anyOf` node holding any keyword but `anyOf`, `description` and `title`, or `x-faro-text` on a node not of type `string`, lacks the `status` enum, names another `$id` or no declaration names it; a declaration names an absent schema
- **THEN** the load fails naming the file or id (and the JSON pointer of a misplaced `x-faro-text` or `anyOf`)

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

### Requirement: Harvest settings for writable stages
Config load SHALL refuse an active declaration with an `rw` stage, naming the stage and the missing key, unless config has `[harvest]` with an absolute, clean `gitleaks` path and `[git] author` holding no `<`, `>`, NUL or line break, and SHALL default each harvest limit and `min_free_mib` absent or 0; core SHALL copy those values and the author into every `rw-main` start job, never inventing one.

#### Scenario: Settings required (step5: TestConfigRefusesAnRwStageWithoutHarvestSettings; daemon: TestServeStartsAnActiveRwMainType)
- **WHEN** an active `rw` stage meets a config without `[harvest]`; without `[git] author`; with a `gitleaks` name found on PATH; with an author whose name holds `<` or whose email a line break; with both, the limits left out or 0
- **THEN** each of the first two fails naming the stage and `harvest` or `author`, the next ones naming `gitleaks` or `author`; the last loads with `config.v1`'s default limits and floor, and `faro serve` starts green

### Requirement: The check stage
A `check` stage SHALL take no agent, route or slot and run its repo contract's `[dev.check]` `argv` once on a fresh clone of the output commit its `input_from` recorded, storing `faro/result.check.v1`: `passed` exactly when the command exits 0 within `timeout_s`, else `failed`, a verdict its edges route. A check that never ran SHALL end with a failure class and no result: `toolchain_missing`, `spawn_error`, `protocol_error` or `rebase_conflict`.

#### Scenario: A passing check (step10: TestCheckRunOnTheImplementOutputRoutesPassed)
- **WHEN** an `implement` run records an output and the check command exits 0
- **THEN** the check run succeeds with `passed`, the output's commit, the toolchain image, the argv, exit code 0 and no timeout; its checkout is a private clone at that commit; the task takes the `passed` edge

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
A check run SHALL read its toolchain and `[dev.check]` (`argv`, `timeout_s`, `output_bytes` and literal `env`, bounds and defaults in `repo-contract.v1`) from `faro-contract.toml` at its pin of the main branch. A check run's wall budget (the merged check's too) SHALL be the repo's, never the task tier's, and intake and release SHALL refuse a repo contract that cannot be applied or serve the work type.

#### Scenario: A check as long as the S budget (core/task: TestACheckRunsWallBudgetOutlastsAnyRepoCheckTimeoutInEveryTier; step10: TestAnSTaskLandsThroughARepoCheckAsLongAsTheSBudget)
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
- **THEN** the published job carries the toolchain's ref, the argv, that env and both defaults

### Requirement: Declarations validated at startup (FR-11)
Every declaration in `work_types_dir` SHALL validate against `work-type.v2` and its `x-faro-loader-rules`, which own the graph, stage, edge, alias and binding rules, its file named `<name>.json`, and an invalid one SHALL stop startup.

#### Scenario: X-1 loader rules (step3: TestLoaderRejects; core/graph: TestGateEdgeRequiresMatchingOutcomeContext)
- **WHEN** a declaration breaks one rule; an integer passes 2^53-1
- **THEN** the load fails naming the first error in `(instance path, keyword)` order, and startup stops

#### Scenario: Outcomes from the result schema (results: TestDeclarationOutcomesComeFromItsSchema)
- **WHEN** a schema's outcome has no edge; an edge leaves an outcome the schema lacks; a decision edge leaves a schema without the envelope question
- **THEN** each load fails naming the stage

#### Scenario: Stage needs (declaration: TestLoaderRefusesEachStageNeedRule)
- **WHEN** a stage sets another kind's sub-object or lacks its own; `input_from` names a missing, deliver or repeated stage, or a deliver or check stage lists none; a `task_primary` lease names a repo or meets an intake taking zero repos; a `config` lease names none; a deliver stage has no lease; a workspace slot disagrees with `intake.repos`; an alias names a count intake does not take
- **THEN** each load fails naming the stage or alias

#### Scenario: Writable workspace pairing (declaration: TestLoaderPairsRwWithTheRwMainWorkspace, TestRwPairsWithAWritableWorkspace)
- **WHEN** an active stage declares `rw` on `ro-main` or `dir`; `rw-main` with `ro` alone; `rw-main` in a zero or many slot, or in slot one beside a `dir` zero or `ro-main-set` many slot; image `repo-toolchain` on `ro-main` or `workdir`; `rw` on `rw-main` with a config image; `workdir` without `rw` or in slot one or many; `rw` on `rw-main` for one repo with image `repo-toolchain`; `rw` alone on `workdir`
- **THEN** each but the last two fails naming the stage; those load

### Requirement: Stage permissions within the role's ceiling (FR-20)
A run SHALL get exactly its stage's declared permissions, each within its role's ceiling (else config load fails, and intake refuses a task role `role_incompatible`): `ro` reads its checkouts, `rw` writes only its fresh `rw-main` checkout (leaving the host only as a commit Faro builds) or the task's workdir, `web` pre-approves the CLI's web tools. No agent stage SHALL get push, deploy, container mutations, sudo or writes to a live checkout, and no turn SHALL deny a tool.

#### Scenario: Read-only research turns (step10: TestResearchTurnsKeepTheContainerDefaults, TestPayloadAgentIsolationSettings)
- **WHEN** a research turn launches
- **THEN** no tool is denied, the checkout is read-only and nothing else of the host is writable

#### Scenario: Ceiling is a subset check (step10: TestRoleOverrideOutsideCeilingIsRefusedAtIntake; agentrun: TestARoleAskingForRwOutsideRwAllowedIsRefused)
- **WHEN** a role's ceiling lacks a permission its stage declares; a task names such a role for a stage allowing the override; a role asks for `rw` outside `roles.rw_allowed`
- **THEN** intake answers `role_incompatible` naming the stage and permission or `rw_allowed`, nothing stored

#### Scenario: Writable checkout only (step10: TestRwTurnMountsTheWholeCheckoutWritable)
- **WHEN** an `rw` turn launches
- **THEN** its own fresh checkout is the only writable host path besides its CLI directory

#### Scenario: A web stage (step10: TestAStageMayDeclareWeb; step9: TestClaudeRunnerPreapprovesWebForAWebStage)
- **WHEN** a copy of research whose `execute` declares `ro` and `web` is applied and a task asks for web; its turn is planned; a turn of a stage without `web` is planned
- **THEN** the declaration loads and the task is stored (`options.web` is `option_not_allowed` for a work type whose agent stages declare no `web`); `--allowedTools` names `WebSearch` and `WebFetch` and nothing is denied; neither web tool is named

### Requirement: The dev.repo-lite work type
`dev.repo-lite` SHALL ship `active`, naming no gap, for one repo, as `config/work-types/dev.repo-lite.json`: `implement` (role `dev`, writable), then `check`, both on the repo toolchain, then `deliver` to `local-branch`, ending `checked` with the outcome `faro/<seq>-<tail>@<commit>`; a failed check SHALL return to `implement` until its edge bound, then open a failure gate.

#### Scenario: Development graph (declaration: TestDevRepoLiteShipsActive)
- **WHEN** the shipped declarations load
- **THEN** its stages, edges, bound and capacities are the declaration's, `implement` `blocked` asking a decision gate and a rejected delivery opening a failure gate

#### Scenario: Released versions stay (declaration: TestShippedDeclarationsKeepTheirReleasedDigests; daemon: TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion)
- **WHEN** a shipped declaration has a released name and version; a database applied the released `dev.repo-lite` v1 and `faro serve` restarts on the shipped one with its bindings and a local clone per repo
- **THEN** its bundle digest is the released one; startup succeeds and health lists the shipped version active

### Requirement: Task-end notification by declaration
A declaration MAY set `notify_on_end` (default false) and a task spec MAY override it with a boolean; intake SHALL record the effective value on the task, which alone decides whether its end notifies. Every shipped work type but `agent.run` SHALL declare `true`.

#### Scenario: Notify on end (step6: TestTaskEndNotificationFollowsTheWorkTypeAndTheTask; declaration: TestShippedTypesNotifyOnEnd)
- **WHEN** queued tasks are cancelled under each pair of declaration default and task override (none, true, false); the shipped declarations load
- **THEN** a `task_ended` per sink exactly where the override, else the default, is true; each shipped type but `agent.run` declares it

#### Scenario: Machine traffic is quiet (agentrun: TestAgentRunSucceedsWithTheValidatedOutput, TestOutputBreakingTheClientSchemaEndsTheTaskFailed)
- **WHEN** an `agent.run` task ends `done(succeeded)` or `done(failed)`
- **THEN** no `send_notification` is queued

### Requirement: Bounded edges
An edge to a stage MAY declare `max_traversals` with an `exhausted` target, a `failure` gate or an end. The task SHALL take the edge while its succeeded runs of the edge's stage that ended on the edge's outcome, the ending run included, number at most `max_traversals`, and `exhausted` past it. Removing every bounded edge SHALL leave the graph acyclic.

#### Scenario: Bounded edge rules (declaration: TestBoundedEdgesLoadOnlyWhereTheyBreakEveryCycle)
- **WHEN** a cycle has no bounded edge; one of its edges is bounded; a bound lacks `exhausted` or `exhausted` lacks a bound; a bounded edge targets a gate or an end; `exhausted` names a decision gate, a kind `gate_kinds` lacks, both a gate and an end, or neither; `max_traversals` is 0 or above the schema's maximum; an `exhausted` end is missing from `terminal_outcomes`
- **THEN** the first fails naming a stage on the cycle, never one that only leaves it; the second loads; each other load fails

#### Scenario: Traversals counted (step3: TestBoundedEdgeCountsTraversalsThenOpensItsGate)
- **WHEN** `dev.repo-lite`'s check fails past its bound, then its gate is answered `retry` and the check fails again
- **THEN** each failure within the bound starts an `implement` run whose input is that check's result and whose checkout is the newest `implement` output; the next opens a failure gate on that check run; `retry` queues the check, whose next failure opens the gate again

#### Scenario: Exhausted end (step3: TestExhaustedEdgeMayEndTheTask)
- **WHEN** a bounded edge's `exhausted` is an end and its outcome comes once more than its bound
- **THEN** the task ends `done` with that outcome and opens no gate

### Requirement: Protected outputs
An `rw-main` agent stage MAY declare `protect_outputs_of`, other `rw-main` execute stages, each once; its start job SHALL carry as `dev.protected_outputs` every output the named stages' runs recorded in the task, oldest first, each as stage, run, `base` and `commit`, whose changed paths the run may not change (run-isolation: "Protected outputs match exactly").

#### Scenario: Declared protection (declaration: TestProtectOutputsOfNamesWritableStages)
- **WHEN** `protect_outputs_of` names an `rw-main` execute stage; sits on an `ro-main` stage; names an unknown stage, a check stage, a read-only stage, the stage itself or one stage twice
- **THEN** the first loads; each other load fails naming the stage

#### Scenario: Outputs in the job (step3: TestImplementJobCarriesTheTestsOutput, TestImplementProtectsEveryTestsOutputAcrossAGate)
- **WHEN** a `dev.repo` whose `implement` protects `write_tests` starts it after the tests recorded an output; again after `implement` recorded its own; after one output ending `blocked` and, once answered, another
- **THEN** both jobs carry that `write_tests` output alone as protected, the first job's checkout is that output, the second's `implement`'s, and neither sets `writes_protected_paths`; the job carries both outputs, oldest first

### Requirement: A test author writes protected paths
An `rw-main` agent stage that some `protect_outputs_of` names, or that the `test_return` edge or a `protected_return` edge targets, MAY declare `writes_protected_paths`; its start job SHALL set it, so the run may change the repo contract's protected paths (run-isolation: "Protected paths from the repo contract"). Where a stage protects its output, what it writes stays protected as that output.

#### Scenario: Who writes protected paths (declaration: TestWritesProtectedPathsOnlyWhereItsOutputIsProtected; step3: TestDevRepoWalksTestsImplementCheckReviewDeliver)
- **WHEN** the shipped `dev.repo` loads; `writes_protected_paths` sits on a stage nothing protects and no test return targets, on a read-only stage, or stays on `write_tests` once nothing protects it and no test or protected return targets it; `write_tests` starts and resumes after a gate
- **THEN** only `write_tests` declares it; each load fails naming the stage; both jobs set it

### Requirement: The protected handoff
An edge declaring `protected_return` SHALL leave an `rw-main` agent stage on `protected_edit` or an integrate stage on `conflict_protected`, and lead to a stage that declares `writes_protected_paths` or to a decision gate. `dev.repo` routes both to `write_tests`, bounded and then a failure gate, which applies the change, resolves the conflict or refuses it, and the task continues through `implement`.

#### Scenario: The loader's rules (declaration: TestAProtectedHandoffLoadsOnItsMarkedEdges, TestProtectedReturnMarksExactlyTheHandoffEdges, TestAProtectedHandoffGoesOnlyWhereProtectedPathsMayChange)
- **WHEN** a declaration routes the handoff to the test author or to a decision gate; omits its edge or its marker; marks another edge; leads it back to `implement` or to a failure gate; returns from the read-only review; or declares none
- **THEN** the first two load, each other load but the last fails naming the stage and outcome or `protected_return`, and a declaration without a handoff loads

#### Scenario: The handoff runs (step3: TestAProtectedEditHandsTheTestAuthorItsDiff, TestAConflictOnAProtectedPathGoesToTheTestAuthorRebased)
- **WHEN** an implementer's `protected_edit` or an integrate `conflict_protected` is routed, the author answers, and one past the bound follows; a result names an outcome whose rule returns none
- **THEN** `write_tests`' job takes faro's result whole as its input (rebased onto the conflict's main for a conflict) and keeps `done` unchanged right after a protected edit; the one past the bound opens the edge-bound failure gate on its run; the other result is `invalid_output`

#### Scenario: Producing the outcomes (step10: TestAConflictOnAProtectedPathGoesToTheTestAuthorWithItsMarkers, TestAConflictOnOrdinaryPathsStillGoesToImplement)
- **WHEN** an integrate job's declaration routes `conflict_protected`, and the merge conflicts on a path the job protects or on others alone
- **THEN** the job's `integrate.members[]` entry carries `conflict_protected`; the first ends `conflict_protected`, the second `conflict`; a stage produces `protected_edit` or `conflict_protected` only where its rule or such an edge allows

#### Scenario: The owner decides instead (step3: TestAProtectedHandoffToADecisionGateAsksTheOwner)
- **WHEN** both edges lead to a decision gate and a protected edit and a protected conflict end
- **THEN** each opens a decision gate of source `protected_edit` on its run naming the paths, offering `owner_resolved` and `cancel` (offered on no other decision gate), `cancel` the default; `owner_resolved` runs the run's stage again with the answer as input

### Requirement: The dev.repo work type
`dev.repo` SHALL ship `active` for one repo, as `config/work-types/dev.repo.json`: `design` (M and L), `write_tests` (role `test-author`, writing protected paths), `implement` (role `dev`), `check`, `review` (role `reviewer`, read-only on implement's output), `deliver` to `local-branch`, then `integrate` with `merged_check`. Every loop back except `integrate/unchecked` is bounded; `implement/rerun` returns to `integrate`; no `implement` job protects the test author's output.

#### Scenario: Development graph (declaration: TestDevRepoShipsActive; step3: TestDevRepoWalksTestsImplementCheckReviewDeliver)
- **WHEN** the shipped declarations load; fake runs report tests written, code done, a passing check, review `changes`, code done again, a passing check, review `approve`, a delivery and a landing
- **THEN** `dev.repo` is active with no gap and the declaration's graph, every agent stage's `blocked` asking a decision gate and a rejected delivery opening a failure gate; the stages run in that order, the second `implement`'s input is the review's findings, and the task ends `landed`; review findings name a path, a line and a severity

#### Scenario: Review loops (step3: TestReviewChangesAreBoundedAndBlockedAsks)
- **WHEN** a task pinned to `dev.repo` v8 has review answer `changes` three times; review answers `blocked` with a question
- **THEN** the third opens a failure gate on that review run with source `edge_bound`; a decision gate asks the question, and its answer runs review again

#### Scenario: Bounds end the task (step3: TestDevRepoV9ExhaustedReviewBoundEndsReviewExhausted, TestDevRepoV9ExhaustedBoundsEndTheTask)
- **WHEN** review `changes`, failed checks, `test_wrong`, integrate conflicts or red merged checks come once more than their edge's bound
- **THEN** each ends the task `done` as `review_exhausted`, `check_exhausted`, `test_return_exhausted`, `conflict_exhausted` or `integrate_failed`, with no gate and no run; its `delivery_ref` is the `ref@commit` of the newest recorded output, `refs/faro/out/<implement run>@<commit>`, so a resubmit continues from that tree until retention

#### Scenario: A pinned version keeps its bounds (step3: TestSecondTestWrongOpensAFailureGate, TestDevRepoV8TaskKeepsV8Rules)
- **WHEN** a task pinned to `dev.repo` v8 has `implement` end `test_wrong` a second time
- **THEN** a failure gate (`edge_bound`) opens on that run and `write_tests` does not run again

#### Scenario: Unprotected tests (step3: TestDevRepoV9ImplementerMayChangeTheTests; step10: TestAV9ImplementersEditOfTheTestsLandsWithoutAGate)
- **WHEN** `implement` starts after the tests, after a failed check and after a review's `changes`; the implementer deletes a test the author wrote
- **THEN** no job lists a protected output or an exact protected path, only `done` returns a protected edit, and `test_wrong` stays allowed, an optional return; the edit lands with no gate, while the repo contract's protected paths stay out of reach

#### Scenario: Design first (step3: TestDevRepoMAndLTasksDesignFirstAndHandTheNoteToTestsImplementAndReview, TestDevRepoSTaskSkipsDesignAndRunsAsBefore)
- **WHEN** an M or L task and an S task run; a design ends `blocked`
- **THEN** the M or L task runs `design`, a read-only `architect`, whose `done` goes to `write_tests` with no gate, and its note reaches the tests, implement and review jobs as context; the S task starts at `write_tests`; the blocked design opens a decision gate whose answer reruns it

#### Scenario: Design result (results: TestDesignResultCarriesABoundedNoteOrAQuestion, TestReviewV3AddsRedesign)
- **WHEN** a design ends `done` with a note over `result.design.v1`'s bound, or without one; `blocked` with a question; review answers `redesign`
- **THEN** only a bounded note on `done` and the question on `blocked` fit; `redesign` is a review outcome

#### Scenario: Redesign bound (step3: TestDevRepoReviewRedesignReturnsToDesignOnceThenOpensAFailureGate)
- **WHEN** a review answers `redesign`, for a finding that holds the design note itself wrong, twice
- **THEN** the first reruns design, which reads the findings and its earlier note, and the new note reaches the next tests, implement and review; the second opens a failure gate on that review run with no new run; a `changes` round never reruns `design`

### Requirement: The test return
An edge MAY declare `test_return`: an implementing stage's outcome sends the task to another stage, which writes protected paths and answers back with an outcome whose `only_after` names that return; the declaration's only such edge, bounded. A return SHALL be outstanding, read from the task's runs, until the target ends an outcome routed straight back; which result each side may end with SHALL come from its stage's declared rules.

#### Scenario: Loader rule (declaration: TestTestReturnEdgeLoadsOnlyBetweenAnImplementerAndItsTestAuthor; worktype: TestTestReturnNeedsEachSideToReadTheOthersOutput)
- **WHEN** `test_return` sits on a `test_right` or a `failed` edge, targets the source itself or a stage that does not write protected paths, has no unbounded `test_right` or `done` edge straight back (a bound or an exhausted gate on either), targets a stage without `test_right`, or leaves a side's `input_from` without the other stage or, for the source, without itself; two stages name `test_wrong` and `test_right` with no such edge
- **THEN** each of the first load fails naming `test_return`; the last loads with ordinary edges

#### Scenario: The round trip (step3: TestTestWrongReturnsTheTaskToTheTestAuthor, TestFixedTestsRunImplementFreshOnThem)
- **WHEN** `implement` ends `test_wrong` after tests were written; the author then ends `done` or `test_right`
- **THEN** no gate opens (a `test_wrong` listing 20 tests included: the one return carries them all); the author's job holds the implementer's result, its recorded tree and the `answer` return; `implement` runs fresh with the author's result and the `rerun` return, every protected tests output still protected, and a later `implement` run names none

#### Scenario: Answers need a return (step3: TestTestRightWithoutAReturnIsInvalidOutput, TestQuestionDuringAReturnKeepsItOutstanding)
- **WHEN** the entry author, or one resumed after a question with no return, ends `test_right`; the author asks a question while answering a return; two tests outputs surround a question
- **THEN** the first two runs fail `invalid_output`, each retried once by the ladder, as `test_right`'s `only_after` decides; the question keeps the return outstanding and its resumed job names it; no job names a return

#### Scenario: Questions during a return (core/task: TestTestRightAfterAnEditLeftBehindByAQuestionIsUnfit, TestAnAuthorAfterAQuestionSeesItsQuestionAndTheDispute)
- **WHEN** the author asks a question after editing a test and then ends `test_right`; the author resumed after a question is given its input
- **THEN** the `test_right` is `invalid_output`, retried once by the ladder, and no `implement` run follows, a question that recorded an output breaking `only_after`; the input is the author's own question with the implementer's `test_wrong` alongside, and the owner's answer is kept

#### Scenario: Typed payloads (step3: TestTestReturnPayloadsArePresentExactlyOnTheirOutcome)
- **WHEN** `test_wrong` lacks its tests or evidence, `done` names one, `test_right` lacks its reason
- **THEN** each body is `invalid_output`

#### Scenario: Opt-in (step3: TestOutcomesOfTheSameNameWithoutAReturnEdgeFollowTheirEdge; results: TestAMemberNamedAfterAnOutcomeIsAnOrdinaryMember)
- **WHEN** a declaration without the edge and without rules for them ends `test_right` or `test_wrong` on an ordinary edge; a task pinned to `dev.repo` v1 ends `test_wrong`; a schema has members named after its outcomes
- **THEN** the ordinary edge is followed from the first run whatever the payload; the v1 result is `invalid_output`; the schema validates by its own keywords

#### Scenario: A stopping author (step6: TestStoppingTestAuthorsResultFitsByTheTaskHistory)
- **WHEN** the entry author is stopped for a capacity loss and reports `test_right`, or `done`
- **THEN** the first counts for nothing and the capacity loss retries it with no gate; the second stands

### Requirement: The test author may need no tests
A test author's stage MAY declare a `no_tests` outcome whose rule requires its reasons, an unchanged tree, so no output, and no outstanding return (`not_after` the return), routed to `implement` as `done` is; any other outcome SHALL carry no reasons. Every job of a later stage SHALL carry them while the author's newest succeeded run ended `no_tests`, and the `dev.repo` review SHALL judge them and block a change that needed tests.

#### Scenario: no_tests runs implement (step3: TestNoTestsRunsImplementAndShowsTheReasonsToTheReview, TestTestedTasksCarryNoNoTestsInput)
- **WHEN** the author ends `no_tests` with reasons and no output; a task whose author wrote tests
- **THEN** `implement` runs from the main pin with nothing protected and its inputs, the review's and a later `implement`'s name the reasons; no job of the tested task does

#### Scenario: Outside the rule (step3: TestNoTestsOutsideItsRuleIsInvalidOutput)
- **WHEN** `no_tests` lacks its reasons, records an output or answers a return; `done` carries reasons
- **THEN** each is `invalid_output`, retried once by the ladder, and no `implement` run follows it

### Requirement: The review reads the test weakening
A read-only job SHALL carry in `inputs.test_weakening` the `test_weakening` items (run-isolation: "The harvest names test weakening") of every succeeded run of a stage it reads, oldest first. The `dev.repo` review SHALL block an item the implement summary gives no written reason for, which returns the task to `implement` on `changes`. It is information, never a gate.

#### Scenario: A deleted test reaches the review (step3: TestDevRepoV9ReviewReadsTheTestWeakeningOfTheChange)
- **WHEN** an output records a deleted test, the review answers `changes`, a fixed output records none and a later review runs; another change weakens nothing
- **THEN** the first review job names the run and its items, `changes` goes back to `implement`, the later review reads the earlier items too, and the other job carries none

### Requirement: A later review round judges the delta
A read-only job whose stage has an earlier succeeded run on another output SHALL carry that run's result as `inputs.previous_review` and the commit it read as `repos[0].checkout.delta_base`. Its prompt SHALL put the delta before the whole patch, labelled context only, and ask whether the earlier blocking findings are fixed and the delta breaks a criterion; test_weakening and symptom-patch rules apply. Every review prompt SHALL call an input beyond realistic shipped sizes `non_blocking`.

#### Scenario: A second round (step3: TestALaterReviewRoundReadsThePreviousFindingsAndTheDeltaSinceTheCommitItRead; step10: TestALaterReviewRoundPromptPutsTheDeltaAndThePreviousFindingsBeforeTheContext)
- **WHEN** a review answers `changes`, a fix follows a failed check and a second review runs
- **THEN** its job carries the first review's result and, as `delta_base`, the commit the first read, not a later output no round read; its prompt holds the delta before the whole patch and the narrowed question, and a first round's prompt holds neither
- **AND** `diff_base` stays the task's base, and a first round, another stage's job, a review rerun on the output the earlier one read (a decision gate's answer), or a change rebased onto a newer main by an integrate conflict carries neither field

### Requirement: A recheck reruns the check
`dev.repo`'s `implement` SHALL end `recheck` only right after a failed check, on an unchanged tree, with its `recheck` member naming the flaky tests and the evidence; its edge SHALL run `check` again on the same commit, bounded. A task that lands after a recheck SHALL file, in the landing's transaction, one backlog task `flaky: <test>` per distinct test, a `defect` at tier S in the parent's repo whose brief is the evidence.

#### Scenario: A flaky check (step3: TestDevRepoV9RecheckRunsTheCheckAgainOnTheSameTree, TestDevRepoV9RecheckOutsideAFailedCheckIsInvalidOutput; step6: TestATaskThatLandsAfterARecheckFilesItsFlakyTest)
- **WHEN** a failed check is answered `recheck` and passes on its rerun, the task landing; a second recheck; `recheck` after the tests, a review, a red merged check, with an output or without its member
- **THEN** the check reruns on the same commit with no gate and the landing files one `flaky: <test>` task; the second ends `check_exhausted`; each other is `invalid_output` and no check runs

#### Scenario: Failing-test evidence needs no full run (step3: TestDevRepoV11RerunWithFailingTestEvidenceAndNoFullRunIsAccepted, TestDevRepoV11RecheckWithFailingTestEvidenceAndNoFullRunIsAccepted)
- **WHEN** `implement` ends `rerun` or `recheck` with only the failing tests, their FAIL or timeout lines and why the failure is not the change's, and no full run
- **THEN** it is accepted with no gate: Faro's check and integrate stages re-run the full suite themselves

### Requirement: The agent.run work type
`agent.run` SHALL be, as `config/work-types/agent.run.json`, one `execute` stage with no repo and `rw` and `web` on `workdir` (role `agent-run`, override allowed) for a client's result: `done` ends `succeeded`, `declined` ends `declined`, and `invalid_output` ends the task `failed` in place of a gate; its only gate kind is `failure` and it notifies nobody.

#### Scenario: Declined presence (step10: TestAgentRunDeclinedIsPresentExactlyWhenDeclined)
- **WHEN** a turn returns declined without a reason, done with one, or declined with an output
- **THEN** the run fails `invalid_output` at `/declined` or `/output` (`declined` is present exactly on `declined`, `output` exactly on `done`), and declined with its reason ends the task `declined`

#### Scenario: Declaration (declaration: TestAgentRunDeclaresOneExecuteStageWithoutDelivery)
- **WHEN** the shipped declaration loads
- **THEN** it holds that stage, its edges, outcomes, `intake.client_result` and `intake.mcp`, and its envelope's `output` and `declined` are nullable members

#### Scenario: MCP is opted into (declaration: TestAgentRunAndResearchTakeMCPEntries)
- **WHEN** the shipped declarations load
- **THEN** `agent.run` and `research` alone set `intake.mcp`

#### Scenario: Loader rules (declaration: TestEndsOnFailureNeedsAFailedEndAndNoWait)
- **WHEN** a declaration lists `ends_on_failure` without the terminal outcome `failed`, or lists `limit`
- **THEN** the load fails naming `ends_on_failure`

### Requirement: A client result schema at intake
A task spec MAY carry `inputs` and `result_schema` only for a declaration with `intake.client_result` (else `option_not_allowed`), which SHALL require `result_schema`, an object of the agent keyword profile within its size bound (else `result_schema_invalid`), both hashed into `submit_sha256` and kept. A run SHALL validate the envelope's `output` against it with the agent text rule, ending `failed(invalid_output)` naming each violation's pointer.

#### Scenario: Intake refusals (agentrun: TestAgentRunIntakeRefusesAMissingOrUnfitResultSchema, TestOtherWorkTypesRefuseInputsAndResultSchema)
- **WHEN** an `agent.run` spec lacks `result_schema`, or carries one with `pattern`, `oneOf`, an open object, a root that is no object or over 64 KiB; a `research` spec carries either member
- **THEN** `422 result_schema_invalid` with a detail at `/result_schema`; `422 option_not_allowed`; nothing is recorded and the key stays free

#### Scenario: Idempotent resubmit (agentrun: TestAgentRunResubmitWithTheSameKeyIsIdempotent)
- **WHEN** a spec with files is resubmitted with the same key and bytes; with the same key and another `result_schema` or another file's bytes
- **THEN** `200`, the first task's id and no second copy of its files; `409 idempotency_conflict`

#### Scenario: Output checked (step10: TestAgentRunOutputIsCheckedAgainstTheClientSchema; agentrun: TestAgentRunJobCarriesTheClientSchemaAndInputs)
- **WHEN** the agent ends `done` with an output the schema accepts; with one missing a required member; the start job is read
- **THEN** a succeeded run whose result holds the output; `failed(invalid_output)` with a violation under `/output`; the job holds the schema and the manifest

### Requirement: Declared outcome rules
An execute stage MAY declare `agent.outcomes`, one rule per outcome as `work-type.v2` defines them, checked by the loader last against its schema, stage outcomes and workspace; config load SHALL need a rule per outcome of every active execute stage, with a `tree_policy` on `rw-main`.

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

#### Scenario: Preconditions (step3: TestRerunOutsideARedMergedCheckIsInvalidOutput, TestARerunAfterAQuestionThatRecordedAnOutputIsInvalidOutput)
- **WHEN** `rerun` follows anything but a red merged check, or a question of implement's own that recorded an output; `no_tests` answers an outstanding return; `test_right` answers none
- **THEN** the job says not allowed and the result is `failed(invalid_output)`, retried once by the ladder; a question without an output keeps `rerun` allowed and integrate runs again

#### Scenario: Members (outcomerule: TestViolationsJudgeAResultByItsOutcomesRule; step10: TestARequiredMemberIsCheckedByItsOutcome)
- **WHEN** the test author ends `no_tests` with its reasons null; ends `done` carrying a `test_right`
- **THEN** each is `failed(invalid_output)` before any harvest write, its validator errors naming `/no_tests` with keyword `required`, `/test_right` with keyword `forbidden`, which the retry's job names

#### Scenario: Names are data (step3: TestRenamedOutcomesFollowTheirDeclaredRules)
- **WHEN** a declaration's test author keeps its tests with `tests_stand` instead of `test_right`, its rules renamed with it, and ends it on the entry run, then after a `test_wrong`
- **THEN** the first is `invalid_output`; the second answers the return, `implement` runs on the rerun side with `done` `empty_commit`

### Requirement: The shipped declarations declare their outcome rules
The shipped declarations under `config/work-types/` SHALL declare their outcome behaviour as rules, and each released version SHALL keep its digest.

#### Scenario: Shipped rules (declaration: TestShippedDeclarationsDeclareTodaysOutcomeRules, TestShippedDeclarationsKeepTheirReleasedDigests)
- **WHEN** the shipped declarations load
- **THEN** every execute stage's rules are the declaration file's, `dev.repo`'s `implement` `done` alone returning protected edits
- **AND** each released version keeps its digest

### Requirement: A role may declare its toolchain image
A role's role.yaml MAY declare `image`, the key of a configured `[images.<key>]` row (never `repo-toolchain`), checked at intake; an `agent.run` execute run in that role, whose stage does not declare `repo-toolchain`, SHALL start on that row's ref instead of the stage's declared image, with the stage's permissions, workspace and network unchanged.

#### Scenario: A role's image (agentrun: TestAgentRunInARoleWithAnImageLaunchesOnThatImage, TestARoleAskingForRwOutsideRwAllowedIsRefused)
- **WHEN** a role declares `image = "video"` and an `agent.run` task names it; a role declares an image with no row, or `repo-toolchain`
- **THEN** the start job's agent image is the video row's ref, read-only with no repo; roles without `image` stay on `agent`, and the same role on another work type keeps that type's image; intake answers `role_incompatible` naming the image

### Requirement: A task enters at its tier's stage
A declaration MAY map a task tier to an entry stage (`entry_by_tier`); a task SHALL be claimed at that stage, or at `entry` for an unlisted tier. The loader SHALL refuse a tier other than S, M or L and a stage the declaration lacks, and count a stage reachable from `entry` or any tier's entry.

#### Scenario: Tier entry (declaration: TestEntryByTierIsAValidatedDeclarationRule, TestDevRepoV13EntersMAndLTasksAtDesignAndSTasksAtWriteTests)
- **WHEN** a tier names a stage the declaration lacks, an unknown tier, or a stage no entry reaches; a stage only a tier's entry reaches; the shipped `dev.repo` loads
- **THEN** the first three fail naming what is wrong, the fourth loads; `dev.repo` enters M and L tasks at `design` and S tasks at `write_tests`

### Requirement: A stage carries earlier results as context
An execute stage MAY list execute stages, itself included, in `context_from`; each of its jobs SHALL carry as `inputs.context` the stored result of the newest succeeded run before it of each listed stage that has one, in listed order, beside its `input_from` result. The loader SHALL refuse the key on another kind, a stage the declaration lacks, a non-execute stage or a stage listed twice.

#### Scenario: Context rules (declaration: TestContextFromIsAValidatedDeclarationRule; step3: TestDevRepoReviewChangesDoNotRerunDesign)
- **WHEN** a stage lists a missing, a check or a deliver stage, sits on a check stage, or lists one twice; another execute stage and itself are listed; review answers `changes`
- **THEN** each refusal names the stage and `context_from`, the others load; the implement job keeps the first note

### Requirement: A task pins its declaration and its bundle (FR-12)
A task SHALL pin its work type's name, version and bundle hash at intake, unaffected by later declaration or schema changes, so it keeps that version's graph, bounds and schemas: the SHA-256 of the RFC 8785 canonical JSON of `{"declaration": D, "result_schemas": {id: sha256}}`, each id a result schema its stages name and each sha256 that schema's canonical digest.

#### Scenario: Pinned declaration (step6: TestQueuedPinnedExecuteRole; step3: TestDevRepoV10PinnedTaskKeepsResultImplementV5)
- **WHEN** a declaration changes after intake
- **THEN** the queued task keeps its pinned version, execute role and result schemas

#### Scenario: Bundle hash (results: TestBundleHashCoversItsResultSchemas)
- **WHEN** only a declaration's result schema changes
- **THEN** its hash changes, and equals the bundle formula

### Requirement: The integrate stage lands a checked tree
`dev.repo` SHALL end with `integrate` and `merged_check` after `deliver`. Per repo, ready tasks SHALL batch up to `[[repos]].landing_batch_max` (default 5) on one carrier run folding each change onto remote `main`, storing `faro/result.integrate.v5` for carrier and riders. Only a tree matching the newest passed check SHALL push fast-forward once, move `live_path` and delete branches; main conflicts leave, batch-mate conflicts defer, red shared tips bisect uncharged.

#### Scenario: Two tasks land in sequence (step10: TestTwoTasksOnOneRepoLandOnMainInSequence)
- **WHEN** two tasks of one repo run in parallel and both pass check, review and delivery
- **THEN** their integrate runs are never admitted together; the second squashes onto the first's commit and lands through a merged check, the remote's main and the `live_path`'s only move fast-forward and no task branch is left

#### Scenario: Batched landing and queue cap (step10: TestMergeQueueTwoReadyTasksLandAfterOneMergedCheck, TestMergeQueueBatchCapAndTaskReadyDuringCheckJoinsNextBatch)
- **WHEN** ready tasks wait together, up to `landing_batch_max`, and another task becomes ready while a batch is checking
- **THEN** the queued tasks land together after one `merged_check`, each keeping its own squash commit and branch cleanup while riders settle without starting a unit; tasks past the cap or ready during a check join the next batch

#### Scenario: Batch conflicts, bisection and outside pushes (step10: TestMergeQueueConflictingTaskLeavesBatchWhileOthersLand, TestMergeQueueBatchMateConflictDefersWithoutReworkUntilMateLands, TestMergeQueueFailingBatchOfThreeBisectsAndReturnsOnlyCulprit, TestMergeQueueOutsidePushRebuildsBatchWithoutChargingTasks)
- **WHEN** a batch holds a main-conflicting task, a batch-mate-conflicting task, one culprit among three, or sees an outside push during `merged_check`
- **THEN** a main conflict returns to `implement` while the rest land; a batch-mate conflict defers until its mate resolves; a failing batch bisects uncharged until only the culprit returns with its log; an outside push rebuilds and rechecks uncharged

#### Scenario: An unmoved main lands the checked tree (step3: TestIntegrateOnAnUnmovedMainLandsReusingTheCheck; step10: TestTheCheckArchivesTheTasksOpenSpecChangeAndIntegrateLandsThatTree)
- **WHEN** the task adds a built OpenSpec change and main did not move since its check ran
- **THEN** the check archived the change before its command, so the landed commit's tree is exactly the checked one, with the archived spec and neither the change nor the archive folder; the landing names that check as `checked_by` and no integrate container, archive or second check ran

#### Scenario: A moved main sends the merged commit to a check (step3: TestAMovedMainSendsTheMergedCommitToTheMergedCheckThenLands, TestMainMovingManyTimesNeverEndsUncheckedExhausted, TestV18PinKeepsItsUncheckedBoundOfThree)
- **WHEN** main moves after the check passed, and repeatedly while merged checks run on current `dev.repo` or a v18 pin
- **THEN** each integrate ends `unchecked` with the merged tip as its output and nothing pushed, `merged_check` checks that commit, and the integrate after it lands only the tree that check passed, naming it; `unchecked` is unbounded on current `dev.repo`, while a v18 pin keeps its bound of 3

#### Scenario: The merged check is a placed check (step6: TestAMergedCheckIsPlacedOnTheFirstNodeThatFits, TestAMergedCheckNoExecutorHasRoomForWaitsInFaro)
- **WHEN** an integrate ends `unchecked` and the merged check, a check-kind stage on the `check` capacity, is placed with a node that fits, and with no executor that has room
- **THEN** the first runs on that node and the second waits in faro as one run until the host has room; every integrate job and broker request carries `light` and no placement

#### Scenario: The landed tree is on record (step10: TestTwoTasksOnOneRepoLandOnMainInSequence, TestMergeQueueTwoReadyTasksLandAfterOneMergedCheck; step12: TestUITaskShowsWhichCheckPassedTheLandedTree)
- **WHEN** a merged tree equals a checked one, or differs from it; a batch lands
- **THEN** no `merged_check` runs in the first case and one runs in the second; each check records the hash of the tree it ran on, each integrate and rider the tree it landed or left `unchecked`, as `tree_sha`; the task page names the landed tree and the check that passed it

#### Scenario: Returns (step10: TestAConflictReturnsToImplementAndTheRebasedChangeLands, TestARedMergedCheckReturnsToImplementOnTheMergedCommitAndItsFixLands)
- **WHEN** the change conflicts with main, or a solo merged commit's check is red
- **THEN** nothing lands, `implement` takes the result as its input (a red merged check on the merged commit, where it may end `rerun`) and its rework lands; past its bound a conflict ends the task `conflict_exhausted`, a red merged check `integrate_failed`, with no gate

#### Scenario: Rerun after a red merged check (step3: TestARerunAfterARedMergedCheckRunsTheMergedCheckAgain, TestDevRepoV19RerunReentersIntegrate; step10: TestARerunAfterARedMergedCheckLandsTheMergedTree)
- **WHEN** a solo merged check is red for a reason that is not the change's and `implement` ends `rerun` with evidence and no output
- **THEN** current `dev.repo` returns to `integrate` to re-enter the queue (v8 runs `merged_check` directly), a second solo red merged check ends `integrate_failed`, and `rerun` elsewhere, with an output or without evidence is `invalid_output`

#### Scenario: The change's own summary (step3: TestALandingAfterAQuestionAndARerunKeepsTheChangesSummary)
- **WHEN** after a red merged check `implement` asks a question with no output, then ends `rerun`
- **THEN** the integrate message's summary stays that of the newest run of the change's stage that recorded an output, neither the question's nor the rerun's

#### Scenario: Opting out (step10: TestARepoThatOptsOutKeepsItsBranchAndEndsChecked, TestMergeQueueOptedOutRepoEndsEveryMemberSkipped; step3: TestDevRepoV2TasksEndCheckedAtTheirDelivery)
- **WHEN** the repo contract says `integrate = "none"` for a solo task or batch; a task is pinned to `dev.repo` v2
- **THEN** every member ends `checked` with no container and its branch kept; the v2 task ends `checked` at its delivery

#### Scenario: Integrate rules (declaration: TestIntegrateStageLoaderRules, TestUnboundedUncheckedCycleLoadsWhileOtherUnboundedCyclesAreRefused)
- **WHEN** an integrate stage breaks a loader rule, or leaves `unchecked` unbounded while every other cycle stays bounded
- **THEN** rule breakers fail naming the stage; an unbounded `unchecked` cycle loads while any other unbounded cycle is refused

#### Scenario: Retry after a push and rider cancel (step10: TestARetryAfterALandedPushFinishesOnTheLandedCommit, TestARetryAfterTheRemotePushMovesTheLiveCheckoutToTheLanding, TestMergeQueueCrashAfterBatchPushLandsEveryMemberWithNoDuplicateCommit, TestMergeQueueRiderCancelledDuringCheckDoesNotLand, TestMergeQueueWorkerRefusesLegacyIntegrateJobWithoutMembers)
- **WHEN** a solo or batch integrate dies after pushing; a rider is cancelled during `merged_check`; an integrate job omits `members`
- **THEN** the retry lands every member on its pushed commit with no duplicate commit, `live_path` following and branches deleted; a cancelled rider never lands; a job without `members` fails `protocol_error`

#### Scenario: Conflict commit kept (step10: TestAConflictKeepsMainsCommitReadableWhileTheReturnedImplementRuns)
- **WHEN** main's head conflicts with the change and exists only on the remote
- **THEN** from the start to the end of the returned implement run a ref of Faro's clone holds that commit and the run's workspace reads it

#### Scenario: Remote first (step10: TestALandingBuildsOnTheRemotesMainAndTheLiveCheckoutFollows, TestADirtyLiveCheckoutFailsTransientAfterTheRemoteHoldsTheLanding)
- **WHEN** the owner pushed to the remote and the `live_path` lags; or the `live_path` has uncommitted edits
- **THEN** the landing's parent is the remote's head and the `live_path` fast-forwards to it; with a dirty `live_path` the remote holds the landing, the run ends `failed(transient)` and the owner's edits stay

### Requirement: A check run archives the OpenSpec changes it checks
A check run SHALL, before its argv, archive each built OpenSpec change its commit adds or edits over the main branch's pin (`openspec archive <id> -y`, in byte order, on the host, a fresh container each), leaving others open; after any archive it SHALL record the archived tree, without the changes archive folder, as one commit on its checkout commit: held by the run's out ref, its output and result's commit, and the tree its argv checks. A failed archive SHALL be the check's failed verdict.

#### Scenario: The check archives (step10: TestTheCheckArchivesTheTasksOpenSpecChangeAndIntegrateLandsThatTree, TestATaskOnABaseBranchArchivesTheBaseBranchsOpenSpecChange)
- **WHEN** the task, or its base branch, adds a built OpenSpec change
- **THEN** the check ran `openspec archive` once and then its argv, on the archived tree, which is the delivered and landed one

#### Scenario: An unbuilt change stays open (step10: TestTheCheckLeavesADesignOnlyOpenSpecChangeOpen, TestTheCheckArchivesOnlyTheCompletedOpenSpecChange; worker: TestATaskBoxOpenSpecCountsIsATask, TestAChangeLeftOpenIsNamedInTheVerdictNotInTheCommandsOutput)
- **WHEN** a change is not built, that is its tasks.md is missing, lists no task or has one not ticked
- **THEN** the check runs no `openspec archive` for it, its folder and the live specs stay as the commit has them, and the result's `log_tail` ends naming it and why, also after a failed archive

### Requirement: Data terms are config data
A routing candidate SHALL declare `data_use` (`none`, `retains`, `trains`) when its model runs under third-party terms and none when it runs under its account's own paid terms; config load SHALL refuse a routing row with no candidate lacking `data_use`, and a role's `default_model` that declares one SHALL be refused at intake and in the scheduler, so no repo is left without a route.

#### Scenario: Refusals (deploy: TestValidateRefusesRoutingRowWithOnlyDataUseCandidates; opencode: TestCheckRoleRefusesDefaultModelWithDataUse)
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
A stage agent SHALL take a task's model request only when its declaration sets `model_override`; `agent.run` sets it on `execute`, and no `dev.repo`, `dev.repo-lite` or `research` stage does, so one request never puts tests, implement and review on one family.

#### Scenario: The flag is data (declaration: TestOnlyAgentRunLetsATaskRequestItsModel)
- **WHEN** the shipped declarations are loaded
- **THEN** only `agent.run`'s `execute` sets `model_override`

### Requirement: The human stage and owner.action work type
A `human` stage SHALL set `human: {gate}` alone with no capacity, lease, `input_from` or `context_from`, name a listed gate kind with an `advance` option, be entered only as `entry` or `entry_by_tier` with no edge targeting it, and route its `advance` options to `end` only; `owner.action` (`config/work-types/owner.action.json`) SHALL declare one active `human` stage `act` opening gate `action` with `done` ending `done` and `notify_on_end: false`.

#### Scenario: Human stage rules and owner.action declaration (declaration: TestOwnerActionDeclaresOneHumanStage, TestHumanStageLoaderRules; core/graph: TestHumanStageGraphRules)
- **WHEN** `owner.action` loads; a `human` stage breaks a loader rule or a plain edge targets gate `action`
- **THEN** `owner.action` loads active with no schema or capacity; every rule violation is refused
