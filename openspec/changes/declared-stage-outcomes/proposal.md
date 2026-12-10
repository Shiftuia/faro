# Change: declared-stage-outcomes

## Why
What an execute stage's outcome means for its tree, its result's members and the history it may follow is Go code today, keyed by outcome name: `test_wrong`, `test_right`, `no_tests` and `rerun` in `core/graph`, `core/task` (`payloadFits`, `noTestsFits`, `rerunFits`), the worker (`outputPresence`, the converted return's schema versions and length bounds) and four interacting harvest flags (`RequireChange`, `DropProtectedExact`, `RecordUnchanged`, `RequireUnchanged`). Each live incident added one more name check or flag, so a new outcome or work type needs code in four packages, against ADR 0030 (a new work type is data). This is slice 1 of the 2026-12-10 architecture review's findings 3.1 and 4.2; the owner approved the split at the design gate.

## What Changes
- `work-type.v2` (additive): an execute stage's `agent.outcomes` holds one rule per outcome: `tree_policy` (`changed`, `unchanged`, `any`, `empty_commit`; rw-main only), `tree_policy_after` (another policy when the newest succeeded run before this one is a given `{stage, outcome}`), `required_members` (null on the stage's other outcomes), `only_after`, `not_after` and `protected_edit` (`refuse` or `return`; `return` only on the `test_return` edge's source). History skips the stage's own `blocked` runs that recorded no output. The loader checks rules after every other rule; config load needs a rule for every outcome, with `tree_policy` on rw-main.
- Core resolves the rules into `job.v1` `spec.agent.outcomes` (`allowed`, one `tree_policy`, required and forbidden members, the outcome a protected edit returns as). One validator replaces `payloadFits`, `noTestsFits`, `rerunFits` and `outputPresence`; the graph and worker name no outcome but `done` and `blocked`. The test return's answer is the target's outcome whose `only_after` names the return.
- `harvest.Request` takes one `TreePolicy`, `DropProtected` and the repo's test paths instead of the four flags. A converted return reads its bounds from the job's result schema; the single-test fallback goes.
- The repo contract may declare `[dev] test_paths`; only an edit of a test author's path inside them returns, any other is refused.
- `done` with code and a test edit ends `test_wrong`, the code kept as the run's unreviewed output and the next `implement` starts from it.
- New versions: `dev.repo` v8, `dev.repo-lite` v9, `research` v7, `agent.run` v2; released digests stay. Serve refuses a live (not backlog) task pinned to an execute stage without rules (ADR 0028: drain first).

## Backlog mapping (owner, 2026-12-10)
- This slice also closes #5979, #6731, #6733, #5166 and #5168, each with its own scenario:
  - #5979 (a tests-only task refused `no_change`): `implement`'s `done` is `empty_commit` right after the test author's `done` or `test_right`.
  - #6731 (a test author's contract edit returned as a test): `test_paths`.
  - #6733 (the `result.implement` v1 to v3 fallback): removed.
  - #5166 (a question with an output ignored by `answersFailedMergedCheck`): the history rule.
  - #5168 (`integrateMessage` keeping blocked runs): the landing takes the newest change run that recorded an output.
- Filed as their own tasks, not in this change: slice 2, explicit rebase base, is #7490 (with 5282, 5325, 5346, 5369, 5399, 5440 and 5463); slice 3, landing trailer and CommandSpec, is #7492; the step5 note is #7494. Their design text is at commit 9b33f62.

## Behaviour beyond the named defects
- A `rerun` or `test_right` after a question that recorded an output is `invalid_output`. Today a `rerun` there is accepted and the question's edit is lost.
- Tasks pinned to superseded declarations are drained before the upgrade.

## Kill metric and checkpoint
Production Go for outcome meaning (rules, resolver, validator, harvest policy) is no larger than the code it removes, and `TestExecuteOutcomeNamesStayData` passes; otherwise stop for a design review. Checkpoint 2026-12-17.

## Impact
- Contracts: `common.v1` `tree_policy`, `work-type.v2` outcome rules, `job.v1` `spec.agent.outcomes` and `dev.test_paths`, `repo-contract.v1` `[dev] test_paths` (all additive); generated models.
- Code: `core/graph`, `core/task`, `worker`, `worker/prepare`, `harvest`, `config`, `cmd/faro` (startup), `config/work-types/*`.
- Deploy: drain tasks pinned to superseded declarations; a repo may add `test_paths` to its contract.
