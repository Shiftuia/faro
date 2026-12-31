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

#### Scenario: Cost storage (h2: TestH2_AC_2_ExactCostUSDStorage; decode: TestSchemaValidNumbersRoundTripExactly)
- **WHEN** `2^53+1`, `1e400` or a 32-character cost is stored and read back
- **THEN** the exact literal; SQLite sums no cost
- **AND** X-17: DDL checks cannot see NUL or `NaN` in text; only the Go codecs write those columns

### Requirement: One writer per column group (NFR-3)
The schema SHALL be relational with no key-value table, every closed enum column SHALL carry a `CHECK` equal to its contract enum and every open vocabulary column a foreign key to the reference table its contract names (`x-faro-ref`), and each column group SHALL have exactly one writer.

#### Scenario: Parity (h2: TestH2_AC_10_SchemaSQLParityAndStep3CarryOvers; step1: TestMigrationLoadsAndMatchesTheContract)
- **WHEN** migration, queries and contract enums are compared
- **THEN** every `-- enum:` marker matches its closed enum and every `-- ref:` marker its reference table; only `store` holds the generated handle

#### Scenario: Unregistered values (epoch2: TestReferenceKeysRefuseUnregisteredValues)
- **WHEN** a row names an event kind, alert kind, stage kind, failure class, CLI, effort, outcome code, result schema or routing key no reference row holds, or the task state `escalated`
- **THEN** the store refuses it

### Requirement: Forward migrations (INV-23)
Startup SHALL apply the build's pending migrations (`db/migrations/NNNN_<name>.sql`, forward only) in order, each in one transaction that stamps `user_version` with the applied prefix's fingerprint, after one restore-checked copy into `maintenance.backup_dir`; before any write it SHALL refuse a file without the epoch-2 mark (`application_id` "FARO"), naming the runbook, and one whose fingerprint is no prefix of the build's.

#### Scenario: Fresh and migrated (epoch2: TestFreshDatabaseIsEpochTwo, TestAdditiveMigrationRunsOnceAfterABackup, TestInterruptedMigrationLeavesThePreviousSchema)
- **WHEN** an empty file starts; a test-only migration is pending; the next start; a migration fails after its first statement; no backup directory is given
- **THEN** every migration and the mark, no copy; one copy of the old database, then the migration; nothing; the previous schema and fingerprint, and the next start resumes there; refused, untouched

#### Scenario: Refusals (epoch2: TestUnknownFingerprintIsRefusedUntouched, TestPreEpochDatabaseIsRefusedNamingTheRunbook)
- **WHEN** an applied migration was edited; a newer build migrated the file; an epoch-1, foreign or unstamped file opens
- **THEN** refused, the file and its sidecars byte-identical; the epoch refusal carries the runbook itself (stop, move the database and run roots aside, start)
- **AND** residual: a foreign file left mid-write (a hot journal or an uncheckpointed WAL) may be recovered by the check's read, now that no private copy is taken (single-user threat model)

#### Scenario: A rebuilt table (backlog: TestForwardMigrationKeepsEveryRow)
- **WHEN** a migration rebuilds a table other tables reference, on a connection that enforces foreign keys, as the backlog one does `tasks` over released data
- **THEN** it runs with them lifted, checks them before it commits and gives the connection back with them on; every row and released column is kept, no task is archived or labelled, and `tasks` takes `backlog` and refuses an unknown state

### Requirement: Reference data
Open vocabularies (event, alert and stage kinds, failure classes, CLIs, efforts, outcome codes, result schema ids with their routing keys) SHALL be reference rows, inserted and never updated or deleted, registered in the `config.applied` transaction, before any startup recovery, from the build, the configured accounts and the loaded declarations; a value new to the database SHALL record one `config.applied` listing it, and a known result schema id with other bytes SHALL refuse startup.

#### Scenario: Registration (epoch2: TestFirstStartRegistersTheVocabulary, TestOnlyANewValueRecordsAConfigApplied)
- **WHEN** a database starts for the first time; restarts unchanged; then a config names a new CLI, or the build knows a value the database lacks
- **THEN** each value is a row stamped with that `config.applied` and listed in it; nothing is written; one `config.applied` lists only the new value

#### Scenario: Pinned schema bytes (epoch2: TestResultSchemaWithOtherBytesRefusesStartup)
- **WHEN** a registered result schema id has other bytes than the build's
- **THEN** startup is refused naming the id, nothing written

#### Scenario: Registration before recovery (daemon: TestServeRegistersVocabularyBeforeRecovery)
- **WHEN** the build knows a failure class the database lacks and recovery, requeueing a `dispatched` command, needs it; a result schema id has other bytes; on brokers `none` and `hostres`
- **THEN** the class is registered first and the daemon serves; startup is refused with the command still `dispatched`

### Requirement: Strict config (FR-75)
Config with an unknown key, a type error, a duplicate identity, an invalid path, key or digest, or an effort the build does not know SHALL fail load and stop startup; a CLI is a key the Runner registry admits at startup; `broker` and `gates.allowed_actors` are required, an adapter's settings exactly when selected; after the startup checks and before any claim one `config.applied` SHALL record config, skills commit and declarations.

#### Scenario: Load (step5: TestTOMLConfig, TestConfigFailsClosed)
- **WHEN** each kind of bad config loads; a valid one starts twice unchanged
- **THEN** load fails naming the field; one `config.applied`, not repeated
- **AND** X-42 residual: `timeouts.git_s` is not range-checked, so a huge value wraps

#### Scenario: Unknown effort (step5: TestConfigRejectsAnUnknownEffortAtEverySite)
- **WHEN** any routing candidate names an effort the build does not know
- **THEN** load fails, before any admission could write it

#### Scenario: Open CLI (step5: TestConfigLoadLeavesTheCLIToTheRunnerRegistry; faro: TestServeAdmitsExactlyTheRegistrysRunners)
- **WHEN** every CLI of a valid config is renamed; an account names a CLI the registry has no runner for
- **THEN** load succeeds; startup refuses it

### Requirement: Startup integrity checks
Startup SHALL refuse, naming every conflict: another schema; a non-terminal task with an unconfigured repo or no `repos`; an active execute run that, unless waiting, has no account (a role is agent-skills', judged when work is taken and prepared); a waiting run pinned to a missing or disabled account; a corrupt backoff retry. A run past admission SHALL keep an account the configuration dropped.

#### Scenario: Integrity (step5: TestStartupReferencesInReadTx, TestStartupRetryPins)
- **WHEN** each conflict is present at startup
- **THEN** startup refuses before requeue or serving, naming all; delivery runs, unpinned retries and runs past admission on a dropped account are exempt from account rules

### Requirement: Internal inputs
`Submit` SHALL take `stage_run.started`, `stage_run.unit_quiesced`, `stage_run.ended` and `command.finished`, checking strings for UTF-8 before the first marshal (a bad result body ends the run `invalid_output`, other bad text is `schema_invalid`); an unknown input kind, or a report naming a failure class, result schema or routing key no reference row holds, SHALL append only `event.rejected`.

#### Scenario: R-6 unknown input (step6: TestUnknownInput, TestSubmitValidatesOriginalResultText)
- **WHEN** an unknown kind; invalid UTF-8 in a result; a maintenance success for another kind
- **THEN** one `event.rejected {rejected_kind, schema_invalid}`, no outbox row; `invalid_output`, the text never stored; refused

#### Scenario: Unregistered report values (step6: TestUnregisteredVocabularyIsRejectedAtSubmit)
- **WHEN** a run's end report names an unregistered failure class or routing key
- **THEN** one `event.rejected {stage_run.ended, schema_invalid}`; the run stays `running` and its command attempt open

### Requirement: Maintenance from the operator's timer (FR-82)
Backup, GC and the transcript kinds SHALL run only from `faro maintenance <kind>` on an operator's timer, waiting for its kind's one open command, exiting 1 on error; a backup SHALL pass a restore check (integrity, event count) and keep `backup_keep` copies; Faro SHALL queue no `run_maintenance`.

#### Scenario: Trigger (step4: TestNoMaintenanceWithoutAnOperator; step12: TestTriggerReusesTheOpenCommand)
- **WHEN** a kind is triggered while open, then after; by a read-only client; with a bad backup dir; any maintenance ends
- **THEN** the open one, then a new one; `forbidden`; exit 1, `unavailable`; no successor; health shows it
- **AND** residual: a trigger has no event

#### Scenario: Stale input staging (daemon: TestGCSweepsStagingDirsOlderThanTheSafetyWindow)
- **WHEN** GC runs with `<run_root>/inputs/.staging-*` directories, left by intakes that died before their removal, last changed 2 h, 25 h, 10 min and 50 min ago
- **THEN** those over an hour old are removed and the younger stay

### Requirement: A repo sizes its check in config
A `[[repos]]` row MAY set `check_cpu_tokens` and `check_mem_mib` within `config.v1`'s bounds; config SHALL refuse one above the `[capacity.check]` row, or one with no such row.

#### Scenario: Repo check size loads or refuses (step5: TestConfigRefusesRepoCheckSizeAboveCheckRowOrInvalid; daemon: TestReloadAppliesRepoCheckSizeAndRefusesAboveCeiling)
- **WHEN** repos set both, one, none or a value above the row; a SIGHUP changes, clears or over-raises it
- **THEN** the values or absence; a refusal naming the field; reloaded with no restart field, then a failed reload with the live config unchanged

### Requirement: Nodes in config
Config SHALL take `[[nodes]]` rows (`id`, `ssh` alias, `cpu_tokens`, `mem_mib`) and `limits.node_min_free_disk_mib`, bounds and default in `config.v1`, and refuse a duplicate id, the id `host`, an ssh alias breaking the key rule, and any node without a `[capacity.remote-check]` row; without nodes, checks run on the host alone. `check_executors` SHALL order the executors a check is tried on, naming `host` and every node exactly once; absent, it is the nodes in config order, then the host.

#### Scenario: Nodes load or refuse (step5: TestConfigLoadsNodesWithTheRemoteCheckRow, TestConfigRefusesUnusableNodes, TestConfigLoadsTheOrderAChecksExecutorsAreTriedIn)
- **WHEN** valid nodes load; none are configured; a row breaks one rule; an order lacks, repeats or invents an executor
- **THEN** the rows and the default minimum; no node row or `remote-check` row; a refusal naming the rule or the executor

### Requirement: Host facts in config, defaults in Faro
Config SHALL require only host facts: the state dir, the broker's endpoint and token, repos, agent skills, the work types dir, capacity, images, roles, accounts, clients and gate actors, with the optional git, harvest, owner, notify and dev settings. Every other field SHALL take the default `config.v1` documents, an omitted server path, sessions file or backup dir lying under `server.state_dir`; an explicit value SHALL win, and `config.applied` SHALL record it as loaded, zero included.

#### Scenario: Host facts only (deploy: TestMinimalConfigLoadsTheDocumentedDefaults, TestServeRunsOnAMinimalConfig)
- **WHEN** a config holding only host facts loads; it also sets a few tunables, one inside a table it otherwise omits; serve starts on it
- **THEN** it equals the former full rendering of the same host; each explicit value wins and its neighbours keep their defaults; lock, socket, database and run roots lie under `server.state_dir` and the CLI reaches the daemon there

#### Scenario: Explicit zero recorded (deploy: TestEveryValidConfigReadsBackAsRecorded, TestServeRecordsAnExplicitZero)
- **WHEN** a config that loads sets a defaulted key to zero, such as `retry.resume_attempts = 0`, and serve records it
- **THEN** its `config.applied`, decoded through `config.v1` and shown by `faro events`, holds 0, not the default

### Requirement: Config validation without a daemon
`faro config validate [path]` SHALL run, through serve's own code, every check `faro serve` makes before opening its database, and print `ok` with exit 0 or serve's own refusal on stderr with exit 1. It SHALL take no lock and write nothing, with no database, broker or network.

#### Scenario: Validate as serve would (deploy: TestValidateAcceptsAConfigServeWouldStart, TestValidateRefusesWhatServeRefuses)
- **WHEN** a config serve would start is validated while another process holds the lock; then malformed TOML, a mistyped or relative server path, a missing capacity row, an absent image, a live path that is no checkout and an `agent_skills.ref` the clone cannot resolve
- **THEN** `ok` and exit 0; each refusal exits 1 with serve's own message and an empty state dir, and serve then refuses logging that message

### Requirement: Dev container facts checked at load
A set `[dev] git_read_token_file` SHALL be an absolute clean path to a non-empty private regular file, its content never kept or shown; `git_read_url` plain `https://` with no user, query or fragment; a private prefix free of commas and whitespace; `private_env` and `caches` envs variable names, a row with `caches` keyed by one path component; `server.cache_root` absolute and clean. Anything else SHALL fail load naming the key and never echoing the URL.

#### Scenario: An unusable token file (deploy: TestValidateRefusesAnUnusableGitReadTokenFile)
- **WHEN** the configured token file is missing, a directory, readable by the group or empty
- **THEN** `config.Load` fails with `config.ErrGitReadTokenFile`; validate exits 1 naming `dev.git_read_token_file` with an empty state dir; serve refuses with that message; no message holds the file's content

#### Scenario: A private token file (deploy: TestValidateAcceptsAPrivateGitReadTokenFile, TestDevContainerFactsLoadAsWritten)
- **WHEN** a `0600` token file is configured alone; then with a path scope, two prefixes, the go row's `GOMODCACHE` cache in `gomod` and `GOPRIVATE`, a cache root and a cache bound
- **THEN** validate prints `ok`, the scope defaults to `https://github.com` with no prefix, and the loaded config never holds the token; every value reads back as written

#### Scenario: Malformed facts (deploy: TestValidateRefusesMalformedDevContainerFacts, TestAnImageRowWithoutACacheKeepsItsKey)
- **WHEN** the scope is `http://`, names a user or carries a password; a prefix holds a comma; a cache env starts with a digit; a private variable holds a dash; a row with `caches` is keyed `go/1.27`, `..` or `.`; the cache root or the token file is relative or unclean, the relative token file existing where faro runs
- **THEN** validate exits 1 naming the key; neither validate nor serve shows the password; a `go/1.27` row with no `caches` still loads

#### Scenario: Caches as written (deploy: TestImageCachesLoadAsWritten)
- **WHEN** the video row declares `UV_CACHE_DIR` in `uv` and `npm_config_cache` in `npm`
- **THEN** validate prints `ok` and both load in order; the go row, declaring none, has none

#### Scenario: Malformed caches (deploy: TestValidateRefusesAMalformedImageCache, TestValidateRefusesTheRetiredCacheEnv)
- **WHEN** an env is no name, given twice, a generic thread variable or the row's `private_env`, a `thread_env` name or a mount's `env`; a dir is given twice, nested, `..`, `.` or holds `:` or `,`; a row writes the retired `cache_env`, alone or beside `caches`
- **THEN** validate exits 1 naming the value with an empty state dir, and `cache_env` is never read as a cache: its refusal names `cache_env` and `caches`, and serve refuses with it

### Requirement: Stored history reads tolerate old documents
A document an earlier release stored (a declaration, task spec, start job) SHALL be read through `decode.DecodeHistory`, strict as the write paths but dropping members today's schema no longer declares. A list, queue or summary read SHALL project only a declaration's name, entry, stages and edges; one unreadable even so SHALL mark only its own tasks `pipeline_unavailable` and log once per sha256. Config load, intake and new commands SHALL stay strict.

#### Scenario: Old declarations (step12: TestReadsServeTasksPinnedToOldDeclarations, TestWritePathsStayStrictForOldDeclarations; engine: TestBrokerRunReadsAStartJobWithARemovedField)
- **WHEN** a task is pinned to a declaration stored without `intake`, with an intake lacking `repos`, with members since removed such as a stage's `network`, or before work-type v2; its run's stored start job carries a removed member
- **THEN** the task list, queue, screen and task show succeed with the whole pipeline and a null marker; the run's capacity state loads; the same bytes through the strict decoder are refused

#### Scenario: Broken history (step12: TestUnreadableDeclarationMarksOnlyItsOwnRow, TestUnreadableDeclarationIsLoggedOncePerSha)
- **WHEN** a stored declaration lacks a stage's `kind`, has an unknown stage kind or `stages` that is not a list; a stored start job lacks `paths`
- **THEN** the declaration's tasks read with `pipeline_unavailable` naming the member and an empty pipeline, in the list, the queue (which may leave a queued one out) and the task's own read, and the screen says `pipeline unavailable` with the reason in a title; every other task reads whole and one WARN names the sha256 however often it is read; the start job read fails naming the violation
- **AND** residual: a member one `anyOf` branch declares is kept even where another branch applies, so that document still fails

### Requirement: Config reload on SIGHUP
On SIGHUP `faro serve` SHALL apply only routing, `roles.rw_allowed`, the agent-skills ref, each repo's `check_cpu_tokens` and `check_mem_mib` and `workdir_roots` to later inputs, after serve's validation of them beside the running restart-only sections, recording one `config.applied`; an invalid result SHALL change nothing, and any other changed section SHALL stay as it was and be named.

#### Scenario: Reload (daemon: TestReloadAddsARoutableAccountWithoutDisturbingARunningRun, TestReloadRemovedAccountTakesNoNewWorkButKeepsItsRun)
- **WHEN** an account is added to the file and faro receives SIGHUP while a run holds the only account; then an account is removed that a run holds
- **THEN** the added account is listed and a waiting run is no longer held `account_busy`; the removed account takes no new work; each run keeps its account and state; the log names `config_reloaded` with the recorded sha256

#### Scenario: Rejected and restart-only (daemon: TestReloadRejectsAnInvalidFileWholeAndKeepsServing, TestReloadValidatesTheMergedConfigSoARestartOnlyEditCannotFailIt)
- **WHEN** a file with an unknown key or a retired `[roles.<id>]` bridge table is reloaded; then a file adds an account and changes images, notify, limits, timeouts, retry, gates, clients, the broker or the agent-skills path
- **THEN** `config_reload_failed` carries the error and nothing is recorded or applied; one `config_reload_needs_restart` names each other changed field, which no validation reads from the file; the account is applied and `config.applied` holds the running values
- **AND** a reload the work in flight cannot run under (a waiting run pinned to a removed account) is refused whole with the old configuration kept

#### Scenario: Reload outcome in health (daemon: TestHealthConfigNeedsRestartNamesTheFieldsAndAppliesTheRest, TestHealthConfigRejectedFileIsFailedAndKeepsTheLiveConfig)
- **WHEN** faro starts, then reloads a clean file, a file with restart-only edits, a file it rejects and a file it cannot read
- **THEN** the health `config.last_read` is started, reloaded, needs_restart with the sorted dotted fields, failed with the error and a null sha256 for the unreadable file; its sha256 is of the file's raw bytes and `live_sha256` is the `config_sha256` of the configuration in force

#### Scenario: Failure on a removed account (step12: TestRunOnARemovedAccountFailsWithoutStoppingTheDaemonOrARestart, TestRestartWhileARunHoldsARemovedAccountStarts)
- **WHEN** a run past admission holds an account a reload removed or disabled, then fails
- **THEN** a restart meanwhile starts with the run on its account; at its end a session loss retries unpinned and a transient or limit end with no other route opens the failure gate; scheduling and a restart go on

### Requirement: Client workdir roots in config
Each `workdir_roots` row SHALL name a configured client and a root that is an existing canonical directory (absolute, no symlink component) neither equal to, inside nor containing `server.state_dir`, the run, workspace, temp or cache roots or `transcripts_dir`, else load fails naming `workdir_roots`; a client with no row may name no workdir, and no row at all loads as none.

#### Scenario: Roots (step5: TestConfigWorkdirRootsAreAClientsExistingCanonicalDirs)
- **WHEN** a config holds a row for a configured client and an existing folder; then a row naming an unknown client, a relative, missing, symlinked or file root, the state dir, a folder inside the run root or one containing Faro's roots
- **THEN** the first loads; each of the others fails naming `workdir_roots`

### Requirement: The model catalog is a faro-owned file loaded with the config
`model_catalog_file` SHALL name a TOML file of `faro/model-catalog.v1`, every model with `family`, `label` and optional per-CLI `efforts`, read strictly at start, on every reload and by config validate: a bad row, or a routing candidate pinning an effort its `(cli, model)` does not accept or a model outside the families its CLI serves, refuses start and validate and keeps the old config and catalog on reload, naming it; none named is the empty catalog.

#### Scenario: Bad rows and reloads (daemon: TestServeRefusesABadCatalogRowNamingIt, TestReloadRefusesABadCatalogAndKeepsTheOldPrices)
- **WHEN** a row has a negative or float rate, an unknown model or a duplicate date; a fixed row is reloaded; no catalog is named
- **THEN** the refusals name the row; the old prices stay on a refused reload and health reports `failed`; the stored run re-prices exactly; every estimate is null with its model unresolved

#### Scenario: Effort support per (cli, model) (usage: TestCatalogRefusesInvalidEffortDeclarations, TestShippedCatalogDeclaresAgyEffortSupport; daemon: TestConfigValidateAndServeRefuseUnsupportedPinnedEffort, TestReloadRefusesUnsupportedPinnedEffortAndKeepsLiveConfig)
- **WHEN** a catalog declares invalid effort lists, the shipped catalog is read, or a config pins an unsupported effort for a `(cli, model)` at start, validate or reload
- **THEN** invalid declarations are refused naming the model, the shipped catalog gives `agy` an empty list on its Gemini models (the model id carries the effort) and names it on no other model, and configs pinning unsupported efforts are refused while `effort = "none"` is accepted

#### Scenario: Families a CLI serves (daemon: TestAgyCandidatesRequireACataloguedGeminiFamily, TestAgyCandidateWithoutACatalogCannotEstablishItsFamily, TestReloadRefusesNonGeminiAgyCandidateAndKeepsLiveConfig)
- **WHEN** an agy candidate names a Gemini id or alias, a Claude or GPT one, an alias that only looks like Gemini, an unknown model, or any model with no catalog named; a reload brings a Claude one
- **THEN** the Gemini ones validate; each other is refused naming its row, CLI, model, the model's family (or `not in the model catalog`) and the families served; the reload keeps the old config

#### Scenario: The loader and the shipped file (usage: TestLoadModelCatalogReadsTOMLStrictly, TestTheShippedCatalogLoadsAndPricesEveryShippedRoute)
- **WHEN** the file has a float rate, an unknown key, a missing member (a model's family or label), an impossible date, an alias another model owns or a source that is no https URL; `config/models.toml` is loaded
- **THEN** each refusal names its row or key; the shipped file loads and every model in it has a price in force from an https source with a note

### Requirement: The MCP registry is a faro-owned file loaded with the config
`mcp_registry_file` SHALL name a TOML file of `faro/mcp-registry.v1`, one row per MCP server with its url, credential kind and who may request it, read strictly at start, on every reload and by config validate: a bad row, or one that drops an entry an open task names, refuses start and keeps the old registry on reload, naming the entry; none named is the empty registry. An account's `mcp_home` SHALL be an owner-only directory, no link, not holding the faro user's home.

#### Scenario: Rows and kinds (mcp: TestTheRegistryHoldsAnEntryOfEachCredentialKind, TestABadRegistryRowIsRefusedByName, TestWhoMayRequestAnEntryIsItsData, TestEachCredentialSourceKeepsThePort)
- **WHEN** a row of each kind is loaded; a row has no requester, a wrong or needless url or secret file, or a repeated name
- **THEN** each source gives a session its url and at most one credential reference; the refusal names the row and no secret

#### Scenario: Start and reload (daemon: TestServeRefusesABadMCPRowOrHomeNamingIt, TestServeShowsSignInsAndFollowsRegistryReloads, TestARegistryKeepsTheEntriesOfOpenTasks)
- **WHEN** serve starts on a bad row or home; a reload adds an entry, holds a bad row or drops an open task's entry; that task ends
- **THEN** start and validate refuse by name; the added entry is served, the other reloads keep the old registry; the smaller registry then starts

#### Scenario: The loader and the shipped file (mcp: TestTheRegistryFileIsReadStrictly, TestTheShippedRegistryHoldsElevenLabsAndStudioMedia)
- **WHEN** the file has an unknown key, a missing member or an unknown kind; the file Faro ships is loaded
- **THEN** each is refused; the shipped file holds `elevenlabs` (`account_login`) and `studio-media` (`client`), both for `agent.run` alone

### Requirement: A route records the model requested
`stage_runs.requested_model` SHALL hold the canonical id a task asked its run's model to be, NULL for a run that routed without a request and for every run recorded before migration 0020.

#### Scenario: The stored route (modelrequest: TestARequestedModelRunsOnTheCandidateServingIt, TestATaskWithoutAModelRoutesAsBefore)
- **WHEN** a run is admitted on a requested model, and one on a task with none
- **THEN** the first stores the id beside the CLI's model name, and the second stores NULL
