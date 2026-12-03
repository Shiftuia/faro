# store-and-startup

## Purpose
The single writer over SQLite: one transaction per input, ids, timestamps, costs, the schema fingerprint, config and startup checks.

## Requirements

### Requirement: One writer, one transaction per input (INV-9, NFR-9, FR-70)
Only the engine SHALL write the database, holding the data-directory lock so a second writer fails to start; each input with its derived events, state rows and outbox rows SHALL commit in one `BEGIN IMMEDIATE` transaction, every state change being an `event.v1` record.

#### Scenario: Writer and lock (step6: TestWriterTransactions, TestOutboxFailureRollsBackAdmission)
- **WHEN** an outbox insert fails inside an admission; a second `faro serve` starts on the data directory
- **THEN** the whole input rolls back; the second fails before opening the store

### Requirement: Snapshot reads (INV-10)
A read that decides or reports (startup checks, `/v1` reads, waits) SHALL run on one `store.ReadTx` snapshot.

#### Scenario: Snapshot (step5: TestReadTxSnapshot; step12: TestReadsUseOneSnapshot)
- **WHEN** a peer commits between two reads of one transaction
- **THEN** both reads see the earlier state

### Requirement: Ids and order (INV-6, NFR-20)
Identities SHALL be UUIDv7 generated outside the pure core and order nothing; the writer's `seq` SHALL order events, outbox rows, queues, cursors and fencing tokens; the k-th id derived for an input SHALL come from its id and one cursor shared by every aggregate and `notify.For`.

#### Scenario: Derived ids (step4: TestFR27ProductionDerivedIDs; step1: TestFaroIdentitiesAreUUIDv7)
- **WHEN** one input is applied twice; a non-v7 identity is decoded
- **THEN** identical ids (the input's `ts` in Unix ms, then 74 bits of `sha256(input_id || k)`); refused, but for kernel `boot_id` and CLI session ids

### Requirement: Canonical UTC timestamps (INV-7, NFR-12)
Timestamps SHALL be UTC from the injected clock, stored and compared only as `2006-01-02T15:04:05.000000000Z` through `store.CanonicalTS`, the only codec for stored values and query parameters, each column checked.

#### Scenario: X-2 codec (step5: TestCanonicalTS, TestSoleTimestampCodec)
- **WHEN** a timestamp of another width, zone or precision reaches a column or query; a fraction finer than nanoseconds arrives
- **THEN** canonicalised or refused; refused at the decoder and core

### Requirement: Exact numbers (INV-8)
Every schema `number` SHALL be an exact `contract.Decimal`, and `invocations.cost_usd` SHALL be nullable `TEXT` of 1..32 characters, never negative, summed only in Go.

#### Scenario: Cost storage (h2: TestH2_AC_2_ExactCostUSDStorage; step1: TestNumbersRoundTripExactly)
- **WHEN** `2^53+1`, `1e400` or a 32-character cost is stored and read back
- **THEN** the exact literal; SQLite sums no cost
- **AND** X-17: DDL checks cannot see NUL or `NaN` in text; only the Go codecs write those columns

### Requirement: One writer per column group (NFR-3)
The schema SHALL be relational with no key-value table, every enum column SHALL carry a `CHECK` equal to its contract enum, and each column group SHALL have exactly one writer.

#### Scenario: Parity (h2: TestH2_AC_10_SchemaSQLParityAndStep3CarryOvers; step1: TestMigrationLoadsAndMatchesTheContract)
- **WHEN** migration, queries and contract enums are compared
- **THEN** every `-- enum:` marker matches; only `store` holds the generated handle

### Requirement: Schema fingerprint (INV-23)
Only a database whose `PRAGMA user_version` matches the fingerprint of the embedded migrations (names and bytes) SHALL start; a missing or different fingerprint or an inconsistent goose ledger SHALL be refused before any recovery write, so a schema change is a new forward migration.

#### Scenario: Refusals (step7: TestStartupChecksSchemaAtGooseVersionOne; daemon: TestServePreservesIncompatibleSQLiteFile)
- **WHEN** a database from another build, an empty one or one at goose version 0 opens
- **THEN** refused, the file untouched; migrated and stamped
- **AND** startup classifies a non-empty database on a private copy first (TestKfix6PreflightRejectsChangingSidecar)

### Requirement: Strict config (FR-75)
Config with an unknown key, a type error, a duplicate identity or an invalid path, key or digest SHALL fail load and stop startup; `broker` and `gates.allowed_actors` are required, an adapter's settings exactly when selected; after the startup checks and before any claim one `config.applied` SHALL record config, skills commit and declarations.

#### Scenario: Load (step5: TestTOMLConfig, TestConfigFailsClosed)
- **WHEN** each kind of bad config loads; a valid one starts twice unchanged
- **THEN** load fails naming the field; one `config.applied`, not repeated
- **AND** X-42 residual: `timeouts.git_s` is not range-checked, so a huge value wraps

### Requirement: Startup integrity checks
Startup SHALL refuse, naming every conflict: another schema; a non-terminal task with an unconfigured role or repo or no `repos`; a queued task whose pinned declaration cannot resolve its role; an active execute run with a bad role or, unless waiting, no account; a route-pinned run on a missing or disabled account; a corrupt backoff retry.

#### Scenario: Integrity (step5: TestStartupReferencesInReadTx, TestStartupRetryPins)
- **WHEN** each conflict is present at startup
- **THEN** startup refuses before requeue or serving, naming all; delivery runs and unpinned retries are exempt from account rules

### Requirement: Internal inputs
`Submit` SHALL take `stage_run.started`, `stage_run.unit_quiesced`, `stage_run.ended` and `command.finished`, checking strings for UTF-8 before the first marshal (a bad result body ends the run `invalid_output`, other bad text is `schema_invalid`); an unknown input kind SHALL append only `event.rejected`.

#### Scenario: R-6 unknown input (step6: TestUnknownInput, TestSubmitValidatesOriginalResultText)
- **WHEN** an unknown kind; invalid UTF-8 in a result; a maintenance success for another kind
- **THEN** one `event.rejected {rejected_kind, schema_invalid}`, no outbox row; `invalid_output`, the text never stored; refused

### Requirement: Maintenance from the operator's timer (FR-82)
Backup and GC SHALL run only from `faro maintenance backup|gc` on an operator's timer, waiting for its kind's one open command, exiting 1 on error; a backup SHALL pass a restore check (integrity, event count) and keep `backup_keep` copies; Faro SHALL queue no `run_maintenance`.

#### Scenario: Trigger (step4: TestNoMaintenanceWithoutAnOperator; step12: TestHealthMaintenanceTimes, TestTriggerReusesTheOpenCommand, TestTriggerNeedsControl; daemon: TestBackupFromTheCLI, TestFailedBackupFailsTheCLI)
- **WHEN** a kind is triggered while open, then after; by a read-only client; with a bad backup dir; any maintenance ends
- **THEN** the open one, then a new one; `forbidden`; exit 1, `unavailable`; no successor; health shows it
- **AND** residual: a trigger has no event
