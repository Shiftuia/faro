## ADDED Requirements

### Requirement: Stored history reads tolerate removed fields
A document Faro stored in an earlier release (a pinned declaration, a task spec, a start job) SHALL be read through `decode.DecodeHistory`, which drops a member today's schema no longer declares and is otherwise as strict as the write paths; config load, intake and new commands SHALL keep the strict decoder.

#### Scenario: Removed fields (engine: TestReadsOfATaskPinnedToAnOldDeclarationIgnoreRemovedFields, TestBrokerRunReadsAStartJobWithARemovedField; decode: TestHistoryDropsMembersALaterReleaseRemoved)
- **WHEN** a task is pinned to a declaration stored with members since removed, such as a stage's `network`; its run's stored start job carries one too
- **THEN** the task list, the queue and task show succeed with its pipeline; the run's capacity state, which manifest repair reads, loads; the same bytes through the strict decoder are refused

#### Scenario: Broken history (engine: TestReadsOfATaskPinnedToABrokenDeclarationFail; decode: TestHistoryStillRefusesBrokenDocuments)
- **WHEN** a stored declaration lacks a stage's `kind`, has a wrong type or an unknown enum value, or is not JSON; a stored start job lacks `paths`
- **THEN** the read fails naming the violation
- **AND** residual: a member one `anyOf` branch declares is kept even where another branch applies, so that document still fails
