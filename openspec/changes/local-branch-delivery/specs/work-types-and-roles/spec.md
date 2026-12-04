## ADDED Requirements

### Requirement: The dev.repo-lite work type
`dev.repo-lite` v5 SHALL ship `active`, naming no gap, for one repo: `implement` (role `dev`, `rw` on `rw-main`, input from itself, `faro/result.dev.v1`), then `check` (input from `implement`), both on image key `repo-toolchain` with network `open`, then `deliver` (target `local-branch`, leasing the primary repo, input from `check`), ending `checked` with the outcome `faro/<seq>-<tail>@<commit>`.

#### Scenario: Development graph (declaration: TestDevRepoLiteShipsActive)
- **WHEN** the shipped declarations load
- **THEN** `implement` `done` goes to `check`, `blocked` to a decision gate; `check` `passed` to `deliver`, `failed` to a failure gate; `deliver` `delivered` ends `checked`, `rejected` opens a failure gate; capacities `agent-build`, `check`, `light`

#### Scenario: Released versions stay (declaration: TestShippedDeclarationsKeepTheirReleasedDigests; daemon: TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion)
- **WHEN** a shipped declaration has a released name and version; a database applied the released `dev.repo-lite` v1 and `faro serve` restarts on the shipped one with its bindings and a local clone per repo
- **THEN** its bundle digest is the released one; startup succeeds and health lists the shipped version active

## MODIFIED Requirements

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

## REMOVED Requirements

### Requirement: The dev.repo-lite preview
**Reason**: `dev.repo-lite` is active now that its last gap is built; re-added as The dev.repo-lite work type.
**Migration**: none.
