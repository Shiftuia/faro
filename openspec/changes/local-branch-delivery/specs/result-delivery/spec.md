## ADDED Requirements

### Requirement: Local branch delivery
The `local-branch` Deliverer SHALL take only a `faro/result.check.v1` source with `status` `passed` and write its `commit` C from Faro's clone, create-only and with hooks and user config off, to `refs/heads/faro/<task seq>-<last 8 hex digits of the task id>` in the repo's `live_path`, the owner's own clone, touching no other ref, HEAD, index or work tree there. Any other source, a commit Faro's clone lacks or no `live_path` SHALL fail `protocol_error` with nothing written.

#### Scenario: First delivery (localbranch: TestFirstDeliveryCreatesTheTaskBranchAtTheCheckedCommit)
- **WHEN** a passed check of C is delivered for task seq 7 into a clone with `main` checked out
- **THEN** `faro/7-<tail>` holds C, the outcome is delivered with ref `faro/7-<tail>` and `recovered` false, and the clone's HEAD, index and work tree are unchanged

#### Scenario: Only a passed check (localbranch: TestOnlyAPassedCheckIsDelivered)
- **WHEN** the source is a failed check or a research result; the job's repo has no `live_path`
- **THEN** each fails `protocol_error` and the clone has no `faro/*` branch

### Requirement: Local branch replay
Before its first push the adapter SHALL fsync `intent.json {ref, commit}` in the delivery dir. A branch already at C SHALL be `delivered {recovered: true}`, one at another commit `rejected(branch_exists)` naming the held commit in `detail`, each writing nothing; an unreachable clone SHALL fail `spawn_error` before an intent exists and `unreconciled` after. `branch_exists` SHALL be its only declared rejection.

#### Scenario: Replay and an occupied branch (localbranch: TestReplayIsRecoveredAndABranchElsewhereIsRejected, TestLocalBranchPassesTheDelivererSuite)
- **WHEN** one delivery runs again; another delivery dir finds the branch at C; the branch holds another commit
- **THEN** both replays are recovered after one write; the last is `rejected(branch_exists)` with the held commit and the branch unchanged

### Requirement: The local branch result
A delivered local branch SHALL carry ref `faro/<seq>-<tail>` and commit C, so the task outcome is `faro/<seq>-<tail>@<C>`, and the detail `{clone, branch, sensitive}`, `sensitive` listing in order the paths C's `Faro-Sensitive` trailers name, empty when none, so `faro task show` shows the owner what to read before the merge.

#### Scenario: Sensitive paths named (localbranch: TestFirstDeliveryCreatesTheTaskBranchAtTheCheckedCommit)
- **WHEN** C's message ends with `Faro-Sensitive` trailers for an env file and a CI workflow; another commit has none
- **THEN** the first detail's `sensitive` lists both paths in trailer order; the second's is empty

### Requirement: Repo needs at startup
A Deliverer MAY refuse a repo through the port's `CheckRepo`. Before it opens its database, `faro serve` SHALL ask it about every configured repo an active deliver stage can lease: a `config` lease's repo, or every configured repo for a `task_primary` lease. Serve SHALL refuse to start naming the work type, the stage and the repo. `local-branch` SHALL admit a repo with a null `live_path` (not a dev target; a delivery into it fails as `protocol_error`) and SHALL refuse a `live_path` that is not an existing git checkout.

#### Scenario: A local clone per repo (localbranch: TestCheckStageAndRepoNeeds; faro: TestServeAdmitsTheShippedDevRepoLiteOnlyWithALocalClone; daemon: TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion)
- **WHEN** the shipped `dev.repo-lite` meets config whose repos have a git checkout or no `live_path`; one repo names a missing path or a plain directory
- **THEN** startup admits the first; the other refuses naming `dev.repo-lite`, `deliver` and the repo

