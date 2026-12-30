# Daemon wiring

Run `CGO_ENABLED=0 go test -count=1 -v ./acceptance/daemon` on Linux or macOS.
The suite builds and runs the real `faro` command in disposable directories.
Git is the only executable on the daemon fixture’s PATH.

| Criterion | Test | Evidence | Basis |
|---|---|---|---|
| AC-1 | TestServeExclusiveLock | A competing serve fails promptly at the configured lock, even with a semantically invalid config. Files, lock, socket and the first server survive. | NFR-9, INV-9, Startup |
| AC-2 | TestServeRejectsInvalidConfiguration | An unknown TOML key, a retired `[roles.<id>]` bridge table (named with `role.yaml`), and an invalid declaration fail with a typed diagnostic before DB or socket changes. | INV-3, FR-11, FR-19, FR-75 |
| AC-3 | TestServeAppliesConfiguration | The first available read follows a durable `config.applied` with the validated config, configured role commit, and the matching pinned declaration row. | FR-12, FR-19, FR-70, work types ownership row |
| AC-4 | TestServeChecksStoreBeforeRequeue | A fingerprint mismatch or a task referencing a removed repo refuses startup before requeue or socket replacement. | INV-23, Startup |
| AC-5 | TestServeRequeuesBeforeListening | Startup changes dispatched to pending with attempts intact before the first read. If the recovery update fails, the stale socket is untouched. | INV-17, Startup |
| AC-6 | TestServeUnixSocket | The configured socket serves the same UID without a bearer, is `0600`, replaces a stale socket, and preserves a live socket or regular file. | FR-2, FR-74, API auth and server paths |
| AC-7 | `cmd/faro` TestUnixSocketRefusesAForeignPeer | An injected different UID cannot read or submit over the real socket, even with a valid bearer and a forged peer header. | FR-2, API auth and OpenAPI peer scheme |
| AC-8 | TestServeTCPBearer, TestServeUnixOnlyInstances | Configured TCP checks bearer tokens and permissions for reads and writes, works with the read CLI, and closes on shutdown. Two Unix-only instances coexist. | FR-74, FR-75, API auth and config listener |
| AC-9 | TestServeCLIRoundTrip | Unix CLI create, list, show, queue, events, insights and health reach the daemon. An unknown run yields a typed error. Invalid and offline creates fail. | FR-1, FR-2, FR-74, FR-76, FR-80, API reads |
| Notifications | TestServeSendsChatAlertOnce, TestServeDeliversNotificationAcrossKill, TestServeReportsFailingNotifications | A seeded `no_runnable_account` alert reaches the local chat webhook once; a daemon killed after the claim or during the send leaves it to the next one (one extra post when killed mid-send); failing sends show in health and raise `notification_failed`, and the webhook address appears nowhere. | FR-68, FR-80, INV-16 |
| AC-10 | TestServeSIGTERMAndRestart | SIGTERM exits cleanly, the old listener closes, and a second real process serves the same data directory and socket. | NFR-9, FR-74, Startup and this step’s SIGTERM requirement |
| GC walk | TestGCRemovesReadOnlyTreesWithoutFollowingLinks, TestGCContinuesPastAFailedRemoval, TestOlderGCResultStaysReadable | `0555` trees go, no link is followed or its target changed; one unremovable workspace stops nothing, its parent keeps its mode, the CLI exits 1 `unavailable` and the failed command's result counts what went and `removals_failed`; the daemon log names the path. A gc result stored without `removals_failed` still reads. | Retention and GC, NFR-23 |
| GC failures | TestGCCountsEachRawLogItCannotRemove | Each raw stderr in a read-only run dir counts as one failed removal and is named in the log, the dir keeps its mode, other runs' stderr and every expired dir go. | Retention and GC |
| GC from records | TestGCRemovesOnlyTheLogsOfRecordedInvocations, TestGCRemovesThroughSymlinkedRoots, TestGCLeavesAPathOutsideItsRoot | Only the raw stderr of recorded invocations goes: their stdout (a transcript, task 60599: `transcripts_test.go`, see `acceptance/transcripts`), an owner's `inv-01.stdout` and an unrecorded invocation's logs stay, a log already gone is no failure. Roots configured as links are resolved at load: an expired run recorded under their targets loses its logs and dirs, GC finishes ok and the links stay. A recorded workspace that leaves its root through `..` stays whole and counts neither removed nor failed. | Retention and GC, Faro-owned roots |
| GC of run and delivery dirs (task 1562) | TestGCTrimsExpiredRunDirs, TestGCTrimsARunDirOnlyPastItsOwnRetention, TestGCKeepsTheRunDirOfAnUnstoredTranscript, TestMigratedTranscriptReleasesItsRunDir, TestGCTrimFollowsNoLink, TestGCTrimsOnlyADirUnderTheRunDirs, TestGCCountsEachDirItCannotTrim, TestGCRemovesAClosedTasksDeliveryDir | Past `run_dir_retention_days` a run dir loses its directories and keeps its files; an agent run whose transcript is not in the store keeps all until migrated; links and damaged records reach nothing else; each directory left is one failed removal. A closed task's delivery dir goes at the next GC. | GC trims run dirs and delivery dirs |
| GC of out refs (E4) | TestGCDeletesExpiredOutRefsAndPrunesClones, TestGCCountsAClonesItCannotRead | A configured clone loses the out ref of a task closed past retention, keeps a live task's, and is pruned of an unreachable blob from 1971 but keeps one written now; a clone whose directory is mode `000` counts a failed removal and GC fails. `TestServeStartsAnActiveRwMainType` configures `[harvest]` and `[git] author`. | Out refs go with their run |
| Task ends (task-end-notifications) | TestServeSendsATaskEndToBothSinks, TestServeRefusesAnUnsafeWebhookSecret | A task of a type with `notify_on_end` cancelled over the socket reaches the chat once and `[notify.agent]`'s webhook once, signed, its `X-Request-ID` the queued notification id; a group-readable secret file stops serve and `config validate` naming `notify.agent.secret_file`. | Notifications |
| Checks before registration | TestRefusedNotifierRegistersNothing | On brokers `none` and `hostres`, a missing or malformed webhook file refuses startup naming `webhook_url_file` with no new event, no `config.applied`, the build's new failure class unregistered and the interrupted command still `dispatched`. | Reference data, Strict config |
| Registration first | TestServeRegistersVocabularyBeforeRecovery | On brokers `none` and `hostres`, a failure class the database lacks is registered before the requeue (a trigger stands for recovery needing it); a schema conflict refuses with the command still `dispatched`. | Reference data |
| Ended runs at startup (task 119007) | TestServeLeavesEndedRunsAlone | On broker `hostres`, over ended runs whose start jobs or pinned declaration no longer read, each of two boots answers `/v1/health` 200, logs nothing about a manifest or those runs, and leaves every `manifest.json` as it was. | Run files written atomically |
| Model catalog (task 71060) | TestServeRefusesABadCatalogRowNamingIt, TestReloadRefusesABadCatalogAndKeepsTheOldPrices, TestReloadWithAFixedPriceRepricesAnOldInvocation, TestServeWithoutACatalogLeavesEveryModelUnresolved | A bad `model_catalog_file` row (negative or float rate, unknown model, duplicate date) stops serve and `config validate` naming its model and date, no socket; on SIGHUP it is `config_reload_failed` naming the row, health `failed`, the old prices kept. A corrected row reloaded re-prices a stored invocation exactly (a later row not applied), `usage.cost_usd` unchanged. No key: `usd` null, the route alias `unresolved`. | Strict config, Reload |
| GC of toolchain caches | TestGCEmptiesAToolchainCacheOverItsBound, TestGCLeavesCachesWhileARunIsLive, TestGCCountsOnlyWhatItRemoved, TestMaintenanceChangesNoModeByPath | Each `[images.<key>]` row with `caches` owns `<cache_root>/<key>`, all its caches' directories counted together (go's two, each under the bound, are together over it); one over `maintenance.toolchain_cache_max_mib` is emptied (read-only, no link followed, a linked read-only directory keeping its mode) and counted in `caches_trimmed` and `bytes_freed`, an under-bound or undeclared one stays; with a run `running` nothing is trimmed. Under an unwritable cache dir GC fails, trims nothing, keeps the dir's mode and frees only the bytes gone. A source scan finds no path-based mode or owner change (`os.Chmod`, `unix.Fchmodat`, ...) in `maintenance`. The second test runs `maintenance.New(db, cfg, time.Now, nil).Run` over the seeded database. | GC bounds the module caches |

The Basis column cites the specification's ids, the configured [server paths](../../contracts/config.v1.json) and the [API contract](../../contracts/api.v1.yaml).
Each Go test comment names its matching criterion.

## Defaults for underspecified interfaces

- `FARO_CONFIG` points to the TOML file for both serve and local CLI commands.
  Read enough TOML to find the configured lock before semantic validation.
  The SQLite file is `server.data_dir/faro.db`.
- A config, role or declaration validation error reports stable code
  `schema_invalid` on stderr, in a structured `code` field or a code prefix.
  The lock diagnostic identifies contention. Exact wording is flexible.
- The socket is HTTP over Unix and authenticates the owner by effective UID.
  Same-UID CLI calls can read, submit and pause without a bearer. The foreign UID
  can be refused at the connection boundary or with typed HTTP 401/403.
- Provide an assignable package-main seam `unixPeerUID func(*net.UnixConn) (uint32, error)`
  called by the actual Unix listener. The production implementation reads
  SO_PEERCRED on Linux and LOCAL_PEERCRED or getpeereid on macOS.
  Only the foreign-peer build overlays a test file setting this seam.
- The Unix socket is the local CLI default. Explicit `FARO_URL` and `FARO_TOKEN`
  still select remote bearer reads. TCP is opt-in through `server.http_listen`.
  `faro task create` reads the JSON on stdin, posts on the Unix socket, and
  prints the intake response JSON. API and transport failures exit 1.
- Broker `none` serves the local API without production host ports. The CLI
  test pauses before accepting work. Health is checked against its schema.
  Worker execution, production port opening, systemd and real resource brokers
  are outside this suite.
- A GC that fails a removal finishes `ok: false`, `unavailable`, and still carries
  its `maintenance_result`; `gc.removals_failed` counts the paths it could not
  remove (optional in the schema, so older results stay valid).
