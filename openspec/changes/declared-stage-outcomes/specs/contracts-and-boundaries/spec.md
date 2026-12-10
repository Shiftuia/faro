## MODIFIED Requirements

### Requirement: Work-type names stay data
A work type's name and aliases, its delivery targets and the repos it leases by id SHALL appear only in declarations, config, adapters and the composition root, never in the production Go of generic packages; its execute stages' outcome names but `done` and `blocked` SHALL never be a string literal of the graph, the worker or the harvest.

#### Scenario: Work-type vocabulary (boundary: TestWorkTypeVocabulary)
- **WHEN** the production Go of core, engine, store, api, dispatch, notify, ui, cli, resultschema and worker with its subpackages (the conformance kits aside) is scanned for every shipped declaration's names
- **THEN** none appears

#### Scenario: Outcome vocabulary (boundary: TestExecuteOutcomeNamesStayData)
- **WHEN** the production Go of `core/graph`, the worker with its subpackages (the conformance kits aside) and `harvest` is scanned for string literals equal to a shipped execute stage's outcome name but `done` and `blocked`
- **THEN** none appears
