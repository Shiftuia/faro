## MODIFIED Requirements

### Requirement: The research work type (FR-15)
`research` v5 (aliases `research.repo`, one repo; `research.multi`, two or more) SHALL run `execute` (capacity `agent`, image `agent`) with the read-only `research` role and result schema `faro/result.research.v2` (`done` → `deliver`, `blocked` → `decision` gate), then `deliver` (capacity `light`) to target `vault` holding the lease of configured repo `second-brain`, input from `execute` (`delivered` → `done(delivered)`, `rejected` → `failure` gate); its stages declare no `web`.

#### Scenario: Research declaration (step10: TestResearchDeclaresNoWeb, TestResearchIntakeRefusesWeb)
- **WHEN** the shipped declaration loads; a spec asks for web access; an alias is submitted
- **THEN** each agent stage is granted `ro` alone; intake refuses the web option, as no stage declares `web`; the alias expands while `submit_sha256` hashes the caller's request

#### Scenario: Declared needs (declaration: TestResearchDeclaresItsStageNeeds)
- **WHEN** the shipped declaration loads
- **THEN** each stage holds the capacity, lease, input, role, workspace, image and guidance above, and a load changes nothing between two reads

## ADDED Requirements

### Requirement: Web is a declared permission
An agent stage MAY declare permission `web`, within its role's ceiling like any permission, and each of its turns SHALL pre-approve the CLI's own web tools; no turn SHALL deny a tool. A task's `options.web` SHALL be accepted only for a work type with an agent stage declaring `web`, and refused `option_not_allowed` otherwise.

#### Scenario: A web stage (step10: TestAStageMayDeclareWeb; step9: TestClaudeRunnerPreapprovesWebForAWebStage)
- **WHEN** a copy of research whose `execute` declares `ro` and `web` is applied and a task asks for web; its turn is planned; a turn of a stage without `web` is planned
- **THEN** the declaration loads and the task is stored; `--allowedTools` names `WebSearch` and `WebFetch` and nothing is denied; neither web tool is named
