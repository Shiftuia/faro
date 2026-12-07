# Acceptance tests: Ф3 step 3 (`0003-core-task`)

The pure task aggregate `core/task`, the stage graph `core/graph` and the work-type loader `worktype`, with the invariant oracle.

**The implementing run must not edit `acceptance/`.** If a test looks wrong, report it with evidence.

## Run
```
go test ./acceptance/step3/
go test -short ./acceptance/step3/                             # 12 instead of 60 seeds
go test ./acceptance/step3/ -run 'TestRandomSequences/seed=17'   # replay one seed
```
No network and no regex; databases and repositories live in `t.TempDir()`.

E3 (`rw_output_test.go`): an `rw-main` stage's start job carries `repos[0].base_branch` and every configured image in `dev.images`. Its `repos[0].checkout` is the newest listed run's recorded `output`, which core keeps on the run from `stage_run.ended`.

dev-repo-min (`devrepo_test.go`) drives the shipped `dev.repo` and `dev.repo-lite` through `task.Apply` with fake results (`faro/result.dev.v1`, `faro/result.check.v1`, `faro/result.review.v1`, a `local-branch` delivery). It assumes `ContextSourceEdgeBound`, `JobReposElemCheckout.DiffBase` (an `ro-main` job's checkout: the newest listed output, its diff base the `base` of the task's oldest output) `DevSpec.ProtectedOutputs []ProtectedOutput{Stage, FromRun, Base, Commit}` (every output of each named stage, oldest first; empty `ProtectedExact` in the start job) and `DevSpec.WritesProtectedPaths *bool` (true on every `write_tests` job, unset or false on `implement`). A bounded edge counts the task's succeeded runs of its stage on its outcome, the ending run included; past the bound the failure gate `{source: edge_bound, stage_run_id}` names the stage, the outcome and the bound in its question.

## Rules
The acceptance criteria and pinned rules (cited in the tests as AC-n, rule n or a scenario id) are in `.agents/skills/acceptance-tests/references/step3.md`; the shared harness rules are in that skill.

test-return (task 1679, `test_return_test.go`): the shipped `dev.repo` v2's `write_tests` reports `faro/result.tests.v1` (statuses `done`, `blocked`, `test_right`, member `test_right` {reason}) and `implement` `faro/result.implement.v1` (`done`, `blocked`, `test_wrong`, member `test_wrong` {test, reason, evidence}); `devrepo_test.go` uses them. It assumes the generated `Edge.TestReturn bool` and `DevSpec.TestReturn *TestReturn{Side, FromRun}` (`TestReturnSideAnswer`, `TestReturnSideRerun`). `implement`'s `test_wrong` edge (bounded 1, failure gate) leads to `write_tests`, whose `input_from` adds `implement`; core keeps the return outstanding (across a decision gate) until `write_tests` ends `done` or `test_right`, names it as `answer` on every `write_tests` job meanwhile and as `rerun` on the one `implement` run the answer creates. `test_right` with no return outstanding, and in that declaration a `test_wrong`/`test_right` member null on its own outcome or non-null on another, is an unfit result (`failed(invalid_output)`, failure gate). Other declarations, `dev.repo-lite` with either new schema on an ordinary edge and a task pinned to `testdata/dev.repo.v1.json` (the v1 bundle as released), route both outcomes as before and name no return.

rebase-retry (task 1522, `rebase_retry_test.go`): gate.v1 adds the failure option `rebase_retry` (effect `rebase_resume`, generated `contract.GateEffectRebaseResume`), common.v1 the class `rebase_conflict` and job.v1 `repos[].checkout.rebase`. A failure gate offers it only when its run is a check stage's (`TestGatesFollowGateKinds` and `TestR46FailureOptionsFollowTheContract` expect the other gates without it); answering it queues the check like `retry`, whose job carries `rebase: true` and the oldest output's base as `diff_base`, and a plain retry neither. A rebased check reports its rebased commit as an output (base main's pin) that the delivery and a following implement take; `rebase_conflict` gates at once.
