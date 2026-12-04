## ADDED Requirements

### Requirement: What the writable prompt names
An `rw-main` run's prompt SHALL name its checkout's commit and source (the base branch, or the run whose output it continues), its protected entries as paths whose change fails the run, and its contract's check argv as one compact JSON array.

#### Scenario: Prompt names the rules (step10: TestRwTurnMountsTheWholeCheckoutWritable, TestRwCheckoutClonesTheJobCheckoutElseTheBasePin)
- **WHEN** an `rw-main` run is prepared from a run's output; from a base branch; with a check argument holding a space
- **THEN** its prompt names every protected entry and the argv as one JSON array; the commit and that run; the commit and that branch

## REMOVED Requirements

### Requirement: The writable prompt
**Reason**: replaced by What the writable prompt names: no path of the checkout is mounted read-only any more.
**Migration**: none.
