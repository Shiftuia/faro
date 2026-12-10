## ADDED Requirements

### Requirement: Declared outcome rules
An execute stage MAY declare `agent.outcomes`, one rule per outcome, as `work-type.v2` defines them. The loader SHALL check them last and refuse a rule naming an outcome or member (or `status`) its schema lacks, a precondition naming an outcome its stage cannot produce, a tree policy off `rw-main` or `protected_edit = "return"` off the `test_return` source. Config load SHALL need a rule per outcome of every active execute stage, with a `tree_policy` on `rw-main`.

#### Scenario: Loader rules (declaration: TestOutcomeRulesNameOnlyDeclaredMembersAndOutcomes, TestTreePolicyOnlyOnRwMainStages, TestProtectedReturnOnlyOnTheTestReturnSource)
- **WHEN** a rule names an outcome its schema lacks, a member it lacks or `status`; `only_after`, `not_after` or `tree_policy_after` names a stage the declaration lacks or an outcome its stage cannot produce; a read-only stage's rule sets `tree_policy` or `tree_policy_after`; `protected_edit = "return"` sits on the test author, the review or an implementer without a `test_return` edge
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
- **THEN** the job says not allowed and the result is `failed(invalid_output)` behind a failure gate; a question without an output keeps `rerun` allowed and integrate runs again

#### Scenario: Members (step10: TestRequiredAndForbiddenMembersAreCheckedByTheirOutcome)
- **WHEN** the test author ends `no_tests` with its reasons null; ends `done` carrying a `test_right`
- **THEN** each is `failed(invalid_output)` before any harvest write, its validator errors naming `/no_tests` with keyword `required`, `/test_right` with keyword `forbidden`

#### Scenario: Names are data (step3: TestRenamedOutcomesFollowTheirDeclaredRules)
- **WHEN** a declaration's test author keeps its tests with `tests_stand` instead of `test_right`, its rules renamed with it, and ends it on the entry run, then after a `test_wrong`
- **THEN** the first is `invalid_output`; the second answers the return, `implement` runs on the rerun side with `done` `empty_commit`

### Requirement: The shipped declarations declare their outcome rules
`dev.repo` v8, `dev.repo-lite` v9, `research` v7 and `agent.run` v2 SHALL ship today's outcome behaviour as declared rules, and each released version SHALL keep its digest.

#### Scenario: Shipped rules (declaration: TestShippedDeclarationsDeclareTodaysOutcomeRules, TestShippedDeclarationsKeepTheirReleasedDigests)
- **WHEN** the shipped declarations load
- **THEN** `write_tests`: `done` changed, `blocked` any, `test_right` unchanged requiring `test_right` only after `implement` `test_wrong`, `no_tests` unchanged requiring `no_tests` not after it; `implement`: `done` changed but `empty_commit` after `write_tests` `done` or `test_right`, returning protected edits, `blocked` any, `test_wrong` any requiring `test_wrong`, returning them, `rerun` unchanged requiring `rerun` only after `integrate` `failed`; `dev.repo-lite`: `done` changed, `blocked` any; `agent.run`: `done` requiring `output`, `declined` requiring `declined`; the rest empty
- **AND** each released version keeps its digest

### Requirement: The landing takes the change's summary
The integrate message's summary SHALL be that of the newest run of the change's stage that recorded an output, never a run that recorded none (a `rerun`, a question).

#### Scenario: After a question and a rerun (step3: TestALandingAfterAQuestionAndARerunKeepsTheChangesSummary, TestARerunAfterARedMergedCheckRunsIntegrateAgain)
- **WHEN** after a red merged check `implement` asks a question with no output, then ends `rerun`
- **THEN** the second integrate's message carries the change's own summary, neither the question's nor the rerun's

## MODIFIED Requirements

### Requirement: The test return
An edge MAY declare `test_return`: an implementing stage's outcome sends the task to the stage whose outputs it protects, which writes protected paths and answers back with an outcome whose `only_after` names that return; the declaration's only such edge, bounded. A return SHALL be outstanding, read from the task's runs, until the target ends an outcome routed straight back; which result each side may end with SHALL come from its stage's declared rules.

#### Scenario: Loader rule (declaration: TestTestReturnEdgeLoadsOnlyBetweenAnImplementerAndItsTestAuthor; worktype: TestTestReturnNeedsEachSideToReadTheOthersOutput, TestTestReturnNeedsBothAnswersToGoStraightBackUnbounded)
- **WHEN** `test_return` sits on a `test_right` or a `failed` edge, targets a stage the source does not protect, has no unbounded `test_right` or `done` edge straight back (a bound or an exhausted gate on either), targets a stage without `test_right`, or leaves a side's `input_from` without the other stage or, for the source, without itself; two stages name `test_wrong` and `test_right` with no such edge
- **THEN** each of the first load fails naming `test_return`; the last loads with ordinary edges

#### Scenario: The round trip (step3: TestTestWrongReturnsTheTaskToTheTestAuthor, TestFixedTestsRunImplementFreshOnThem, TestTestRightKeepsTheTestsAndRunsImplementFresh)
- **WHEN** `implement` ends `test_wrong` after tests were written; the author then ends `done` or `test_right`
- **THEN** no gate opens (a `test_wrong` listing 20 tests included: the one return carries them all); the author's job holds the implementer's result, its recorded tree and the `answer` return; `implement` runs fresh with the author's result, every tests output protected and the `rerun` return, and a later `implement` run names none

#### Scenario: Answers need a return (step3: TestTestRightWithoutAReturnIsInvalidOutput, TestQuestionDuringAReturnKeepsItOutstanding, TestTestsAcrossAGateAreNoReturn)
- **WHEN** the entry author, or one resumed after a question with no return, ends `test_right`; the author asks a question while answering a return; two tests outputs surround a question
- **THEN** the first two runs fail `invalid_output` behind a failure gate, as `test_right`'s `only_after` decides; the question keeps the return outstanding and its resumed job names it; no job names a return

#### Scenario: Questions during a return (core/task: TestTestRightAfterAnEditLeftBehindByAQuestionIsUnfit, TestAnAuthorAfterAQuestionSeesItsQuestionAndTheDispute)
- **WHEN** the author asks a question after editing a test and then ends `test_right`; the author resumed after a question is given its input
- **THEN** the `test_right` is `invalid_output` behind a failure gate and no `implement` run follows, a question that recorded an output breaking `only_after`; the input is the author's own question with the implementer's `test_wrong` alongside, and the owner's answer is kept

#### Scenario: Typed payloads (step3: TestTestReturnPayloadsArePresentExactlyOnTheirOutcome)
- **WHEN** `test_wrong` lacks its tests (`dev.repo` v7 and later: 1 to 50 entries of `test` and `reason`, with one `evidence`), `done` names one, `test_right` lacks its reason
- **THEN** each body is `invalid_output`

#### Scenario: Opt-in (step3: TestOutcomesOfTheSameNameWithoutAReturnEdgeFollowTheirEdge, TestDevRepoV1TasksRouteAsBefore; results: TestAMemberNamedAfterAnOutcomeIsAnOrdinaryMember)
- **WHEN** a declaration without the edge and without rules for them ends `test_right` or `test_wrong` on an ordinary edge; a task pinned to `dev.repo` v1 ends `test_wrong`; a schema has members named after its outcomes
- **THEN** the ordinary edge is followed from the first run whatever the payload; the v1 result is `invalid_output`; the schema validates by its own keywords

#### Scenario: A stopping author (step6: TestStoppingTestAuthorsResultFitsByTheTaskHistory)
- **WHEN** the entry author is stopped for a capacity loss and reports `test_right`, or `done`
- **THEN** the first counts for nothing and the capacity loss retries it with no gate; the second stands

### Requirement: The test author may need no tests
A test author's stage MAY declare a `no_tests` outcome whose rule requires its reasons, an unchanged tree and no outstanding return (`not_after` the return), routed to `implement` as `done` is. Every job of a later stage SHALL carry those reasons while the author's newest succeeded run ended `no_tests`, and the `dev.repo` review SHALL judge them and block a change that needed tests.

#### Scenario: no_tests runs implement (step3: TestNoTestsRunsImplementAndShowsTheReasonsToTheReview, TestTestedTasksCarryNoNoTestsInput; results: the no_tests payload tests)
- **WHEN** the author ends `no_tests` with reasons and no output; a task whose author wrote tests
- **THEN** `implement` runs from the main pin with nothing protected and its inputs, the review's and a later `implement`'s name the reasons; no job of the tested task does
