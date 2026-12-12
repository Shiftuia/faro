# result-delivery

## Purpose
How a deliver stage puts the latest succeeded result at its target through the Deliverer port, once across crashes.

## Requirements

### Requirement: The Deliverer takes a deliver job (FR-65)
`worker.Exec` SHALL hand a deliver job to the Deliverer its stage's `deliver.target` names in the payload registry, never to an agent runner; the run SHALL hold its declared repo lease with a `dir` workspace, and its job SHALL carry its stage input (the newest succeeded result of an `input_from` stage) verbatim, which the Deliverer decodes with its own types, the repo's declared remote and the task's id, seq, title and creation time.

#### Scenario: G-3f stored result (step8: TestResearchTaskEndsDeliveredThroughItsDeliverer; delivertest: TestMemoryPassesTheDelivererSuite)
- **WHEN** a research task's execute run dir is already collected when `deliver` runs
- **THEN** the deliver job carries the stored result and the task's id, the task ends `done(delivered)` with `ref@commit` as its outcome, and the in-memory adapter passes the same suite

### Requirement: Preflight mutates nothing remote
Before any push the vault adapter SHALL read and validate `origin/main:faro-contract.toml` (invalid → `failed(protocol_error)`), validate the candidate `ref` (at most 471 characters so `path@sha` fits 512) and the agent text (invalid → `failed(invalid_output)`), and validate the front matter (invalid → `rejected(front_matter_invalid)`).

#### Scenario: X-4 front matter and bounds (vault: TestNoteNameAndFrontMatter; core/task: TestDeliveryOutcomeReferenceIsBoundInCharacters)
- **WHEN** the vault contract adds a required key or drops an allowed status; a path nears the bound in multibyte characters
- **THEN** `rejected(front_matter_invalid)` naming the field, nothing written; lengths count characters

### Requirement: Stable note path (FR-102)
The note path SHALL be `<notes_dir>/<created date>-<slug(title)>-<task_seq>.md`, path and bytes a pure function of the job and `notes_dir`, reused from `<delivery_dir>/intent.json` when it exists; `slug` SHALL lowercase, transliterate Russian to ASCII, keep `[a-z0-9]`, collapse other runs to `-`, trim, cap at 64 and fall back to `note`, without regex.

#### Scenario: Note names (vault: TestNoteNameAndFrontMatter, TestPilotResultRendersTheGoldenNote)
- **WHEN** titles are Russian, punctuation only, over 64 characters or carry quotes and newlines; the pilot's real result is rendered
- **THEN** the expected slugs and escaped front matter; the golden note byte for byte
- **AND** G-3c not yet pinned: a retry across UTC midnight keeps path and bytes, as the date is the task's creation
- **AND** G-3g not yet pinned: a `notes_dir` change before a retry reuses the path read from `intent.json`

### Requirement: Intent before push
The adapter SHALL commit blob `B` onto tip `T0` as commit `C`, write and fsync `intent.json {ref, expected_old, commit, path, blob}` in `deliveries/<32 hex of task id>`, then `git push --porcelain`, so a delivery with no intent pushes once.

#### Scenario: G-3b first delivery (delivertest: TestMemoryPassesTheDelivererSuite; vault: TestVaultPassesTheDelivererSuite)
- **WHEN** a delivery runs with no `intent.json`; its replay runs in the same delivery dir
- **THEN** it lands once with `recovered: false`; the replay writes nothing

### Requirement: Probe after ambiguity
After an ambiguous push the adapter SHALL fetch `origin/main` and report `delivered {recovered: true}` without pushing when `C` is an ancestor or `P` already holds `B`, `rejected(path_exists)` when `P` holds another blob, and `failed(unreconciled)` when the remote is unreachable during the probe.

#### Scenario: G-3, G-3d and G-1e (vault: TestVaultPassesTheDelivererSuite)
- **WHEN** `C` was pushed and the run lost before its result while another commit landed; the path holds another blob; the push reply is lost and the probe cannot reach the remote
- **THEN** the next attempt reports `delivered {recovered: true}` with no second push; `rejected(path_exists)` → `failure` gate with nothing written; `failed(unreconciled)` → `failure` gate

### Requirement: Non-fast-forward retries
On a non-fast-forward the adapter SHALL fetch, recommit onto the new tip and rewrite `intent.json`, up to 4 push attempts, then end `rejected(push_raced)`; a server refusal SHALL be `push_refused`.

#### Scenario: G-3e races (vault: TestVaultPassesTheDelivererSuite)
- **WHEN** `main` moves before one push; before four
- **THEN** the race is absorbed; `rejected(push_raced)`
- **AND** residual: a refusal with no porcelain ref line is probed as ambiguous and ends `push_raced`; local IO faults end `lost` instead of `spawn_error`

### Requirement: A refused delivery is retried from the kept result
A `failure` gate opened by a deliver run SHALL offer `retry`, and its answer SHALL create only a new deliver attempt whose job carries the same latest succeeded result; no execute run SHALL be created.

#### Scenario: X-50 retry delivery (step8: TestDeliverRetryReusesKeptResult)
- **WHEN** a research task's delivery is `rejected(push_refused)` and the owner answers the failure gate `retry`
- **THEN** deliver attempt 2 carries the execute result verbatim, the task ends `done(delivered)`, one execute run and one CLI run

### Requirement: A Deliverer checks its stages at startup
Before it opens its database, `faro serve` SHALL refuse to start when a deliver stage names a target the payload registry lacks, a lease repo config lacks, or params or source schemas (those of its `input_from` stages) its Deliverer's `CheckStage` refuses; the vault adapter SHALL accept only empty params and research results.

#### Scenario: Startup check (faro: TestServeAdmitsExactlyTheRegistrysDeliverTargets, TestServeRefusesStageNeedsItsAdaptersReject; vault: TestVaultCheckStageAcceptsOnlyWhatItRenders)
- **WHEN** a deliver stage names an unbuilt target, an unconfigured lease repo, vault params, or an input stage whose schema vault cannot render
- **THEN** startup fails naming the work type, stage and the refused need; vault refuses each such check and accepts research's

#### Scenario: Any Deliverer's input check (faro: TestServeRefusesADeliverStageWhoseInputItsDelivererCannotTake)
- **WHEN** a branch-shaped Deliverer taking only a check verdict is fed research, then a check
- **THEN** startup refuses the first naming the work type and stage, and admits the second

### Requirement: The Deliverer answers with a typed result
A Deliverer SHALL answer a delivery with exactly one of `delivered {ref, commit, recovered, detail}`, `rejected {reason, detail}` naming a reason it declares under the key rule (nothing written), or `failed {class}`; the worker SHALL store the first two as `faro/delivery.v2` with routing key `status`, and end any other answer (an undeclared reason, none or two set, a ref outside 1..471 characters, no 40-hex commit) `failed(protocol_error)`, storing nothing.

#### Scenario: X-56 undeclared rejection (step8: TestUndeclaredRejectionEndsTheDeliveryProtocolError, TestResearchTaskEndsDeliveredThroughItsDeliverer)
- **WHEN** a Deliverer rejects for a reason it does not declare; a delivery lands
- **THEN** the run ends `failed(protocol_error)` with no result and the ladder opens a `failure` gate; the run stores `delivery.v2` with the adapter's detail whole

### Requirement: Core routes a delivery by its envelope
Of a `delivery.v2` result core SHALL read only the target (its stage's), `status` as the routing key, `ref` and `commit` on `delivered` (the outcome `ref@commit`) and, on `rejected`, a `rejection` under the key rule, which opens the `failure` gate with that key as `delivery_rejection` and the question `deliver rejected: <key>`; core SHALL keep no list of rejection values and never read `detail`.

#### Scenario: X-55 any declared rejection (step3: TestCoreRoutesAnyRejectionKeyToAFailureGate; step8: TestDeclaredRejectionOpensAFailureGateNamingIt)
- **WHEN** a delivery is rejected for a key no Faro code names, with any detail; for a reason with a space, none or over 64 bytes; naming another target
- **THEN** one `failure` gate whose context and question name the key, the task `blocked`; each of the others ends `invalid_output`

#### Scenario: Outcome reference (core/task: TestDeliveryOutcomeReferenceIsBoundInCharacters, TestAnUnfitResultTakesTheInvalidOutputPath)
- **WHEN** a delivered `ref` has 471 characters; 472; a `ref` or `commit` is null
- **THEN** the outcome is the 512-character `ref@commit`; each of the others ends `invalid_output` with no outcome

### Requirement: Deliverers are adapters behind one suite
Every Deliverer SHALL pass the `worker/delivertest` suite: its declared rejections are distinct keys and it accepts its own source; a first delivery lands once; a replay of one delivery dir writes nothing and is `recovered`; an occupied place is a declared rejection writing nothing; an unreachable target fails `spawn_error` or `git_fetch_timeout` unwritten; a reply lost at the write is `failed(unreconciled)` and the retry recovers; races apply where others write the place.

#### Scenario: One suite, any shape (vault: TestVaultPassesTheDelivererSuite; delivertest: TestMemoryPassesTheDelivererSuite, TestBranchShapedDelivererPassesTheDelivererSuite)
- **WHEN** the vault, the in-memory notes branch and a branch-shaped fake (one create-only `refs/heads/faro/<seq>-<task id tail>` per task, rejection `branch_exists`, no races) run the suite
- **THEN** each passes, so a local-branch or forge Deliverer is one more adapter behind the port, not a change to it

### Requirement: The vault declares its rejections
The vault adapter SHALL declare exactly `front_matter_invalid`, `path_exists`, `push_refused` and `push_raced`, put the note's blob in a delivered `detail` and the front matter problems in a `front_matter_invalid` one, and keep its notes, commits, outcomes and gate questions as under `delivery.v1`.

#### Scenario: Same vault behaviour (vault: TestVaultDeclaresItsFormerRejections, TestNoteNameAndFrontMatter, TestPilotResultRendersTheGoldenNote)
- **WHEN** the vault's rejections are listed; a front matter key is missing or a status unknown; the pilot's result is delivered
- **THEN** the four keys; `rejected(front_matter_invalid)` naming each field in `detail`, nothing written; the golden note, its blob in `detail`

### Requirement: delivery.v1 history stays readable
A stored `faro/delivery.v1` result and a gate whose `delivery_rejection` holds one of its values SHALL stay valid history that core loads and answers like any other, a retry creating the next deliver attempt; no build SHALL write `delivery.v1`, and `delivery.v2` SHALL be registered as reference rows with no DDL change.

#### Scenario: X-57 a pre-v2 database (step3: TestStoredDeliveryV1HistoryStaysValid)
- **WHEN** a deliver run's stored result is `delivery.v1` `rejected(push_refused)` and its failure gate is answered `retry`
- **THEN** the answer applies and deliver attempt 2 is created

### Requirement: Local branch delivery
The `local-branch` Deliverer SHALL take only a `faro/result.check.v1` source with `status` `passed` and write its `commit` C from Faro's clone, create-only and with hooks and user config off, to `refs/heads/faro/<task seq>-<last 8 hex digits of the task id>` in the repo's `live_path`, the owner's own clone, touching no other ref, HEAD, index or work tree there. Any other source, a commit Faro's clone lacks or no `live_path` SHALL fail `protocol_error` with nothing written.

#### Scenario: First delivery (localbranch: TestFirstDeliveryCreatesTheTaskBranchAtTheCheckedCommit)
- **WHEN** a passed check of C is delivered for task seq 7 into a clone with `main` checked out
- **THEN** `faro/7-<tail>` holds C, the outcome is delivered with ref `faro/7-<tail>` and `recovered` false, and the clone's HEAD, index and work tree are unchanged

#### Scenario: Only a passed check (localbranch: TestOnlyAPassedCheckIsDelivered)
- **WHEN** the source is a failed check or a research result; the job's repo has no `live_path`
- **THEN** each fails `protocol_error` and the clone has no `faro/*` branch

### Requirement: Local branch replay
Before its first push the adapter SHALL fsync `intent.json {ref, commit}` in the delivery dir. A branch already at C SHALL be `delivered {recovered: true}`; one at the commit this delivery dir's own earlier delivery wrote SHALL move to C; one at another commit `rejected(branch_exists)` naming the held commit in `detail`; an unreachable clone SHALL fail `spawn_error` before an intent exists and `unreconciled` after. `branch_exists` SHALL be its only declared rejection.

#### Scenario: Replay and an occupied branch (localbranch: TestReplayIsRecoveredAndABranchElsewhereIsRejected, TestLocalBranchPassesTheDelivererSuite)
- **WHEN** one delivery runs again; another delivery dir finds the branch at C; the branch holds another commit
- **THEN** both replays are recovered after one write; the last is `rejected(branch_exists)` with the held commit and the branch unchanged

#### Scenario: Redelivery after a return (localbranch: TestARedeliveryMovesTheTasksOwnBranchAndNoOtherCommit)
- **WHEN** a task delivers a reworked commit after its first; the branch is then moved by someone else and a third commit follows
- **THEN** the branch moves to the reworked commit and a replay of it is recovered; the third is `rejected(branch_exists)`

### Requirement: The local branch result
A delivered local branch SHALL carry ref `faro/<seq>-<tail>` and commit C, so the task outcome is `faro/<seq>-<tail>@<C>`, and the detail `{clone, branch, sensitive}`, `sensitive` listing in order the paths C's `Faro-Sensitive` trailers name, empty when none, so `faro task show` shows the owner what to read before the merge.

#### Scenario: Sensitive paths named (localbranch: TestFirstDeliveryCreatesTheTaskBranchAtTheCheckedCommit)
- **WHEN** C's message ends with `Faro-Sensitive` trailers for an env file and a CI workflow; another commit has none
- **THEN** the first detail's `sensitive` lists both paths in trailer order; the second's is empty

### Requirement: Repo needs at startup
A Deliverer MAY refuse a repo through the port's `CheckRepo`. Before it opens its database, `faro serve` SHALL ask it about every configured repo an active deliver stage can lease: a `config` lease's repo, or every configured repo for a `task_primary` lease. Serve SHALL refuse to start naming the work type, the stage and the repo. `local-branch` SHALL refuse a `live_path` that is not an existing git checkout; a null one is no dev target.

#### Scenario: A local clone per repo (localbranch: TestCheckStageAndRepoNeeds; faro: TestServeAdmitsTheShippedDevRepoLiteOnlyWithALocalClone; daemon: TestServeAppliesTheShippedDevRepoLiteOverItsReleasedVersion)
- **WHEN** the shipped `dev.repo-lite` meets config whose repos have a git checkout or no `live_path`; one repo names a missing path or a plain directory
- **THEN** startup admits the first; the other refuses naming `dev.repo-lite`, `deliver` and the repo
