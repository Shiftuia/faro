# result-delivery

## Purpose
How a deliver stage puts the latest succeeded result at its target through the Deliverer port, once across crashes.

## Requirements

### Requirement: The Deliverer takes a deliver job (FR-65)
`worker.Exec` SHALL hand a deliver job to the Deliverer its stage's `deliver.target` names in the payload registry, never to an agent runner; the run SHALL hold its declared repo lease with a `dir` workspace, and its job SHALL carry its stage input (the newest succeeded result of an `input_from` stage) verbatim, which the Deliverer decodes with its own types, and the repo's declared remote.

#### Scenario: G-3f stored result (step8: TestResearchTaskEndsDeliveredThroughItsDeliverer; delivertest: TestMemoryPassesTheDelivererSuite)
- **WHEN** a research task's execute run dir is already collected when `deliver` runs
- **THEN** the deliver job carries the stored result, the task ends `done(delivered)` with `ref@commit` as its outcome, and the in-memory adapter passes the same suite

### Requirement: Preflight mutates nothing remote
Before any push the vault adapter SHALL read and validate `origin/main:faro-contract.toml` (invalid → `failed(protocol_error)`), validate the candidate `ref` (at most 471 characters so `path@sha` fits 512) and the agent text (invalid → `failed(invalid_output)`), and validate the front matter (invalid → `rejected(front_matter_invalid)`).

#### Scenario: X-4 front matter and bounds (vault: TestNoteNameAndFrontMatter; step3: TestDeliveryOutcomeReferenceUsesCharacterBound)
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
