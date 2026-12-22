# lease-reconciliation

## Purpose
How the hostres adapter keeps each run's lease in step with hostres: sessions, submit intents, the watcher, events, resets.

## Requirements

### Requirement: Pinned contract
The adapter SHALL speak the hostres contract of the version `go.mod` requires, as a `work` client of tenant `faro`, with statuses, versions, exit codes and limits from the module's exports; another contract major SHALL turn health red and send nothing, and the broker's mode SHALL come only from its config.

#### Scenario: Pin and compatibility (step1: TestVendoredEqualsPinnedModule, TestHostresFixturesStrictAgainstThePin)
- **WHEN** vendored copy, module and fixtures are compared; health reports another content major
- **THEN** they agree byte for byte; no session opens and no lease is read or submitted

### Requirement: Reference and status mapping
`broker_ref` SHALL be `{request_id, session_id, request, lease_id, seq, slice, view}`, the stored request replayed unchanged; a request SHALL take `cpu_tokens` (0 stays 0) and `mem_mib` from the start job's capacity, class `work`, GPU `none`; only the adapter SHALL map `queued` → `waiting`, `granted` → `held`, draining or terminal → `lost` with its reason (`client_release` → `ended(released)`).

#### Scenario: Reference fields (core/task: TestBrokerReferenceComparesEveryField; step7: TestWatcherKeepsTerminalAccountingInAdapterReference)
- **WHEN** a lease is followed to its end
- **THEN** every field and the terminal accounting stay in the opaque reference

#### Scenario: Declared capacity (step7: TestDeclaredCapacityReachesTheHostresRequest)
- **WHEN** config gives the `agent` capacity row 2 tokens and 6144 MiB and a research task's execute run is requested
- **THEN** its start job and its lease request carry exactly those numbers

### Requirement: Sessions file and keeper
The sessions file (`{current, retiring[], history_gen}`, `0600`, temp + rename + fsync) SHALL keep the session, heartbeated every third of the granted TTL and resumed with the stored pair; an ended session SHALL retire until no submit or reference needs it, and a corrupt file SHALL fail closed.

#### Scenario: Sessions (step7: TestSessionsResumeAndRetire, TestTransientHeartbeat)
- **WHEN** Faro restarts within the TTL; a heartbeat fails transiently; a session ends with unresolved intents; the file is corrupt
- **THEN** the pair resumes; the same credentials retry; it retires until they resolve; startup fails

### Requirement: Submit-intent reconciliation (FR-108)
The adapter SHALL commit its submit intent in `broker_ref` before the first submit and reconcile with capped backoff and no bound: replay in the current session, look up by request with the old secret once it ended, resubmit only after a confirmed `404 unknown_lease`, keeping what reaches a reservation until settled.

#### Scenario: G-1h and G-1i lost replies (step7: TestIntentCommitPrecedesSubmit, TestUnboundedSubmitReplay)
- **WHEN** a submit reply is lost while Faro stays up; a lost reply meets an ended session across a restart; the lookup says never received
- **THEN** the replayed answer spawns, else `starting` with `broker_unavailable` and an alert; the stop's `started` + `ended(failed: capacity_lost)` + attempt 2, never a replay under new credentials; the intent moves and submits once

### Requirement: Outages and refusals
A transport error, timeout, `5xx` or undecodable error SHALL keep the state and raise `broker_unreachable` after `alert_after_s`; a definitive `4xx` SHALL keep the intent and raise `broker_contract`; a refused submit SHALL be `ErrRefused`, a refused lookup `ErrUnavailable`, and a tombstone SHALL count only with its listed status.

#### Scenario: Refusals (step7: TestSubmitOutcomes; adapters/hostres: TestSubmitTombstoneRequiresDecodedStatus410)
- **WHEN** each outcome class answers a submit, lookup or release
- **THEN** the mapped effect; malformed or mismatched bodies settle nothing and are retried
- **AND** X-29 residual: a refused same-session replay ends `spawn_error` though a first send may stay charged until the session ends

### Requirement: Grant handoff
`lease.json` SHALL be created when a kept view names a lease it does not, and replaced only inside `ConfirmCapacity` from a grant this process read in the current history and session; a start ending on a lost lease SHALL accept an absent file.

#### Scenario: Handoff (step7: TestRecoveryFencesStoredGrant, TestCancelAfterHandoffReadsEligibility)
- **WHEN** Faro recovers with a stored grant; a cancel follows a handoff
- **THEN** nothing is handed off until read anew; the cancel reads current eligibility
- **AND** X-22: a crash between committing a terminal view and creating the file leaves none, and no unit starts

### Requirement: Watcher and events
Only the watcher SHALL long-poll a recorded lease, and an event SHALL only trigger a lease read; the cursor `(instance_id, seq)` SHALL start at the broker's head and commit with each frame, and only warnings and alerts about Faro's own leases or admission-relevant host conditions SHALL import, once by `(host_id, event_id)`, the native kind kept in `broker_ref`.

#### Scenario: L-8 and R-5 (step7: TestSSEFetchesLeaseView, TestSubscriberCursorAndImport)
- **WHEN** an event about a run races a long poll; an older poll's duplicate reply arrives; a relevant one-shot warning arrives
- **THEN** the read view is stored, a lost one stopping a `starting` run once; no second stop; one import and notification, `broker_warnings_24h` up

### Requirement: Launcher command
`Launch` SHALL read the lease anew, hand the grant off and return `<hostres> exec -- <payload>` with the grant's slice, memory maximum and environment through the executable resolved at startup; no grant SHALL be `ErrUnavailable`.

#### Scenario: Unix broker composition (daemon: TestServeHostresOverUnix)
- **WHEN** `faro serve` runs against a private slots broker
- **THEN** a task's unit starts through the launcher inside its lease

### Requirement: Broker acceptance before host runs
Host runs against a broker SHALL start only after it passes its acceptance gates at the pinned version; Faro relies on hostres FR-6, hostres FR-10, hostres FR-15 to hostres FR-27, hostres FR-35, hostres FR-36, hostres FR-39, hostres FR-60 to hostres FR-67, hostres FR-76 and hostres FR-85 to hostres FR-91.

#### Scenario: P-1 prerequisite (step1: TestHostresCheckoutDrift, TestCheckScriptPrintsHostresDrift)
- **WHEN** a local hostres checkout differs from the pin
- **THEN** `make check` prints the drift line, neither failing nor skipping silently

### Requirement: History-regression triggers
The adapter SHALL take as a history regression `410 cursor_unknown`, a lower `rev` then a health instance unlike the view's label, `404 unknown_lease` for a recorded lease, a lease answered under another session or request, or `404 unknown_session` on heartbeat, and fail closed (INV-21); a broker restart keeping its history SHALL only rebind the cursor.

#### Scenario: R-4 broker restore (step7: TestHistoryRegressionFailsClosed, TestRestoredBrokerAfterCursorRebindAndFaroRestart, TestSubscriberFencesAndRollback)
- **WHEN** each trigger answers; the broker restarts with an open stream; after a Faro restart a restored broker answers a lower `rev`
- **THEN** one `broker_contract` alert, nothing settled; the cursor rebinds with no alert; one alert, the run still holds its lease
- **AND** X-25 residual: a restore keeping the cursor but not Faro's session answers 401, no trigger, so runs stall loudly

### Requirement: Startup releases the leases no live run owns
Once per Run, beside the keeper and never delaying a heartbeat, the adapter SHALL release each queued or granted lease the resuming heartbeat lists that no live run owns; a run owns the lease it recorded and the one its submit intent may have obtained, an ended run owns none, and a failed pass SHALL retry on the next heartbeat.

#### Scenario: Orphans and ended runs (step8: TestStartupReleasesALeaseNoLiveRunOwns; hostres: TestStartupReleasesTheGrantOfAnEndedRunAndKeepsALiveRunsIntent)
- **WHEN** Faro restarts while hostres holds a granted lease no run recorded, the grant of a failed run's request, and a live run's lease, running or its request unanswered
- **THEN** the first two are released once each and the live run's stays granted

#### Scenario: Slow lookups (hostres: TestHeartbeatsContinueWhileReclaimWaitsOnHostres)
- **WHEN** a lease read during that pass takes longer than the session's TTL
- **THEN** the session keeps its heartbeats every third of the TTL and the pass completes afterwards
- **AND** residual: the grants of a run that ended recorded as held are released by this pass and again by its capacity pass, whose second release is refused as ended and counts as done
