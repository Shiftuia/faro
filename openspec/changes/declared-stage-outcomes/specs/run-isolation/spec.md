## ADDED Requirements

### Requirement: The harvest applies the outcome's tree policy
An `rw-main` run's harvest SHALL apply the `tree_policy` its job resolved for the result's outcome: `changed` refuses an unchanged tree (`harvest_refused`, `no_change`) with nothing written; `unchanged` refuses a changed one `invalid_output` before any commit or ref and records nothing otherwise; `any` records only a changed tree; `empty_commit` records an unchanged tree as an empty commit on the checkout.

#### Scenario: Each policy (harvest: TestHarvestTreePolicies; step10: TestNoTestsOnAnUnchangedTreeRunsImplement, TestNoTestsWithAChangedTreeIsRefused, TestARerunOnAChangedTreeIsRefused, TestRwRunOfAnUnchangedTreeIsRefused)
- **WHEN** a harvest runs once per policy on an unchanged and on a changed tree; the author ends `no_tests` unchanged and changed; `implement` ends `rerun` changed; `done` unchanged on a first run
- **THEN** `changed` refuses the unchanged tree with the clone's object count unchanged; `unchanged` refuses the changed tree with no ref; `any` records only the changed tree; `empty_commit` records both, the unchanged one as a commit whose tree is the checkout's; `no_tests` unchanged succeeds with no output and `implement` runs; the changed `no_tests` and `rerun` fail `invalid_output` behind a failure gate; `done` is `no_change`

#### Scenario: Outcomes no shipped declaration has (step10: TestTheWorkerAppliesTheJobsRulesWithoutTheDeclaration)
- **WHEN** a declaration's `implement` may end `adopt` (`empty_commit`) or `keep` (`unchanged`), and ends `adopt` unchanged, or `keep` on a changed tree
- **THEN** `adopt` records an empty commit on the tests that the check passes on; `keep` fails `invalid_output` with no output

#### Scenario: A tests-only task (step10: TestATestsOnlyTaskReachesTheCheckThroughAnUnchangedDone)
- **WHEN** `implement` ends `done` unchanged right after the tests, or after tests written across a question
- **THEN** its output is an empty commit on the newest tests output, the check passes on it and no job names a return

### Requirement: A protected test edit returns by declared rule
A protected test edit SHALL become a return when the outcome's rule says `return`: the harvest leaves the edit out of its commit, the run ends on the return's outcome and its evidence is the diff cut to the job's result schema bounds; its other changes are the run's output, never reviewed or landed. Under `[dev] test_paths` only an edit of a test author's path inside them returns; any other is refused.

#### Scenario: Unchanged tree after an answer (step10: TestFixedTestReachesTheCheckThroughAnUnchangedDone, TestTestRightReachesTheCheckThroughAnUnchangedDone, TestQuestionDuringAReturnStillReachesTheCheck)
- **WHEN** the run after an answer ends `done` without changing its tree, after fixed tests, after `test_right`, and after a question during the return
- **THEN** each output is one commit on the checkout with the checkout's tree under the run's out ref, and the check passes on that commit

#### Scenario: A protected test edit is a return (step10: TestImplementersProtectedTestEditReturnsToTheTestAuthorWithItsDiff, TestAnImplementerThatOnlyEditsAProtectedTestReturnsIt, TestATestWrongWithItsOwnFixOfTheTestKeepsItsReturn, TestALongProtectedDiffStillFitsTheReturnsEvidence, TestAnImplementersProtectedContractEditIsStillRefused)
- **WHEN** an implementer ends `done` with its code and a corrected protected test, or with the test alone, and again with a protected contract edit beside it
- **THEN** the first two succeed on `test_wrong` with no gate, the output holding the code alone, and the returned author's job carries the diff and the implementer's reason; the contract edit fails `permission_violation` naming it, with no output

#### Scenario: Code and a test edit together (step10: TestDoneWithCodeAndATestEditReturnsAndTheRerunStartsFromTheCode)
- **WHEN** an implementer ends `done` with its code and a protected test edit, and the author answers `test_right`
- **THEN** no check, review or integrate run follows that run; the evidence says it ended `done` and names the code it kept; the next `implement` checks out that run's output and its unchanged `done` is an empty commit the check passes

#### Scenario: Bounds from the job's schema (step10: TestTheConvertedReturnTakesItsBoundsFromTheJobsSchema, TestALongProtectedDiffStillFitsTheReturnsEvidence)
- **WHEN** the job's implement schema allows two tests of 40 characters, reasons of 60 and evidence of 300, and three long protected tests are edited; the schema's `test_wrong` holds one test, reason and evidence
- **THEN** the return fits those bounds and the run succeeds on `test_wrong`; the single-test schema carries no return and the edit fails `permission_violation` naming the test

#### Scenario: Declared test paths (harvest: TestHarvestReturnsOnlyDeclaredTestPaths; step10: TestAnImplementersEditOfATestAuthorsContractIsRefused)
- **WHEN** the repo contract declares `test_paths = ["tests"]` and the implementer edits the test author's test under it, or the contract the test author wrote beside it
- **THEN** the test edit returns; the contract edit fails `permission_violation` naming it, records nothing and never reaches the author; without `test_paths` both return

#### Scenario: Tests kept means unchanged (step10: TestTestRightWithAChangedTreeIsRefused)
- **WHEN** the returned author edits a protected test and ends `test_right`
- **THEN** `failed(invalid_output)` with no output and no out ref, behind a failure gate, and no `implement` run follows

## REMOVED Requirements

### Requirement: A test return's harvest
**Reason**: The harvest no longer reads the job's test return; each outcome's declared `tree_policy` and `protected_edit` decide, and a tests-only task's unchanged `done` is now an empty commit (task 5979), which drops the scenario "No return, no empty commit".
**Migration**: "A protected test edit returns by declared rule" and "The harvest applies the outcome's tree policy" hold its other scenarios and tests.

### Requirement: no_tests harvests an unchanged tree
**Reason**: `no_tests`' unchanged tree is its declared `tree_policy`, applied by the generic harvest requirement.
**Migration**: "The harvest applies the outcome's tree policy" holds its scenario and tests.
