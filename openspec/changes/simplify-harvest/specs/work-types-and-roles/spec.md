## ADDED Requirements

### Requirement: Stage permissions within the role's ceiling (FR-20)
A run SHALL get exactly its stage's declared permissions, each within its role's ceiling: a stage permission outside the ceiling SHALL fail config load and a task role whose ceiling lacks one SHALL be refused at intake (`role_incompatible`); `ro` reads its checkouts, `rw` writes only its run's fresh `rw-main` checkout, whose writes leave the host only as a commit Faro builds; no agent stage SHALL get push, deploy, container mutations, sudo or writes to a live checkout.

#### Scenario: Read-only research turns (step10: TestResearchTurnsDenyWebAndContainerDefaults, TestPayloadAgentIsolationSettings)
- **WHEN** a research turn launches
- **THEN** web tools are denied, the checkout is read-only and nothing else of the host is writable

#### Scenario: Ceiling is a subset check (step5: TestConfigRefusesPermissionOutsideRoleCeiling; step10: TestRoleOverrideOutsideCeilingIsRefusedAtIntake)
- **WHEN** a role's ceiling lacks a permission its stage declares; a task names such a role for a stage allowing the override
- **THEN** config load fails naming the stage and permission; intake answers `role_incompatible`, nothing stored

#### Scenario: Writable checkout only (step10: TestRwTurnMountsTheWholeCheckoutWritable)
- **WHEN** an `rw` turn of a stage declaring no network launches
- **THEN** its own fresh checkout is the only writable host path besides its CLI directory, and the model proxy its only network

## REMOVED Requirements

### Requirement: Effective stage permission (FR-20)
**Reason**: re-added unchanged as Stage permissions within the role's ceiling, because its writable-checkout scenario names a renamed test and OpenSpec cannot rename a scenario in place.
**Migration**: none.
