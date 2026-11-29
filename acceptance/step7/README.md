# Step 7 acceptance

| Case | Acceptance criterion |
|---|---|
| AC-1 | A typed worker result containing invalid UTF-8 ends its own run as `failed/invalid_output`, preserves independent invocation usage, and leaves the caller's result intact. |
| AC-2 | Open and resume the Faro session, heartbeat at the returned TTL/3, retry a transient heartbeat failure with the same credentials, and rotate the private file on session end. Active submissions, persisted intents, draining leases and unfinished resets retain their session secrets. A corrupt file fails closed. |
| AC-3 | Persist the whole-need request identity before the first submit. Replay in the current session, including after restart. After rotation or a submit tombstone, look up the same key under the ended session. Only confirmed absence in the current history permits rebinding a live start. A definitive 4xx returns a rejection. An ambiguous release keeps the stop pending. |
| AC-4 | Watch newly granted and already-open leases through termination. Order fetched projections by generation and revision and apply lease-loss effects once. An SSE transition triggers a GET even with a long poll outstanding (L-8). |
| AC-5 | A rolled-back revision, a confirmed missing recorded lease, or a lost event cursor resets history once. Finish the durable rescan of open leases, unresolved intents and broker status before resuming streams. Retry failed baseline reads and abandoned releases. Preserve the terminal view when releasing a restored holding (R-9). |
| AC-6 | Resume SSE from the committed event's `(instance_id, seq)`. Import warning and alert identities once with their notification. Advance info events and fence stale subscribers. Process complete frames on an open connection. |

## Fixture and read/apply boundaries

The tests migrate a temporary SQLite database in WAL mode, admit research tasks through the engine, claim outbox commands, and observe durable effects through a second connection. Go's virtual clock drives retries and heartbeats. A fake HTTP transport holds individual requests open and uses the pinned hostres schemas, with one deliberate later-minor enum extension.

| Boundary | Interleaving and observable result |
|---|---|
| Session rotation | Hold an old file descriptor and an outstanding submit across replacement. Check the old bytes, the new file's mode (0600) and the retained secret. Lose the submit reply and require FR-27 lookup under the old secret before restart. Check retirement after the final reference clears. Power-loss fsync durability is outside this process-level test. |
| First submit and command recovery | Abort the SQLite intent update. At the transport boundary, read the committed session/key and the saved secret. Lose a reply, requeue with engine startup, claim again, and recover the same key. After a long outage, check the alert threshold, queued wait, grant handoff and alert clearance. |
| Cancellation | Commit cancel before a claimed start enters its handler, during a POST before the grant, or during an ended-session lookup before its 404. Delay the stop handler to expose any start that depends on an in-memory stop signal. The stop recovers the original request and releases a current-session holding as abandoned. |
| Lease observation | Commit a newer revision, history, or replacement lease ID during a poll. In fresh fixtures, inject a competing reset before each successive SQLite BEGIN while the old projection is still stored. Check the projection and stop commands after each interleaving. |
| SSE transition | Require the transition-triggered GET before advancing the clock. Return a contradictory fetched view or a failed GET followed by a successful live poll. Check the stored view, observation key and single stop command. |
| Reset and rescan | Advance history while a poll, subscription or status request is outstanding. Restart with a durable reset, inject 503 on status and release, and inspect the rescan bit when streams or long polls start. |
| Cursor and import | Change the generation, instance, sequence or rescan bit after subscribing. Repeat the writer-reservation probe during warning import and check for stray events and notifications. Hold baseline status open during the rescan fence test. Abort a notification insert or cursor update and replay. Across a normal broker restart, consume an event written by the new instance before EOF and reconnect with its committed cursor pair. |

## Public stub API

The `leases` package consumes a state interface satisfied by the engine. Its methods cover the durable reads and fenced writes the implementation needs. The engine owns the SQLite transactions. The fixture passes the engine through this interface and supplies the broker transport.

```go
type Outcome string

func New(state State, cfg contract.Config, transport http.RoundTripper) *Manager
func (*Manager) Run(ctx context.Context) error
func (*Manager) Handle(ctx context.Context, command contract.CommandRecord, attempt int64) (Outcome, error)
func (*Manager) WaitKind(run contract.UUID) contract.WaitKind
```

`Run` manages the session, heartbeat, durable rescan, watcher and SSE subscriber. On an ordinary command restart, `engine.Startup` requeues the interrupted attempt and dispatch claims it again before calling `Handle`. During a committed history reset, the rescan reconciles persisted intents as part of the baseline.

`Handle` returns the lease outcome for a claimed attempt. A start returns `granted`, `terminal` (including draining), or `rejected`. A stop can return `released` after an acknowledged abandoned release or `absent` after confirmed absence. An interrupted start must yield control without a grant. The fixture reads `lease.json` at the worker handoff. The worker owns `stage_run.started` and `stage_run.ended` and confirms unit inactivity and settlement before ending a run. `WaitKind` exposes the current broker wait, with an empty value once it clears.

The cursor advance must fence on the previously observed instance and sequence and store the incoming pair together. The normal-restart test exercises a valid instance change without a 410 or history reset.

## Review 0030 regressions

| Finding | Interleaving and expected result |
|---|---|
| 1 | A queued start receives a cgroup grant from its watcher. Read the exact slice from `lease.json` at handoff. Hold a submit reply while a rescan accepts a grant or a heartbeat rotates the session. Deliver the late grant and check that it cannot replace the accepted reference. Hold the lookup of an ended run after the status response, change either half of the stored session and lease pair, and check that neither release is sent. |
| 2 | Restart with a recorded grant after the session TTL, during a pending rescan, or with a grant from an older history. Hold the first heartbeat or the read of the lease and verify that recovery uses only a grant from the current session and history. Hold alert clearance and commit cancellation before it returns. The start must yield without a grant. |
| 3 | Hold a release response across a committed reset and a completed baseline that sees the lease still granted. The late `404` must leave the stop pending until the restored holding is settled. |
| 4 | Fail the baseline GET with `401`, refuse release of an ended run's restored holding, or remove the owner's secret. Verify that the contract alert is raised and the durable rescan remains pending until a confirmed disposition. Restore the missing secret on restart. |
| 5 | Hold contract-alert recording after a valid `422 lease_rejected` and restart across session rotation. Require the original intent or a stored rejected view and forbid replay in the new session without old-session proof. Malformed 4xx bodies and decoded errors with mismatched HTTP statuses must leave absence and tombstones unconfirmed. |
| 6 | Fail watcher GETs past the alert threshold while a start stays queued. The per-run wait becomes `hostres_unavailable` and the outage alert opens. A successful read of the same queued revision clears the alert and restores the queued wait before handoff. |
| 7 | Hold an SSE reply opened from A/2 while a competing writer advances to A/3. Deliver B/4 and verify that neither cursor field changes and no warning import or notification is committed. |

## Verification on 544fa09

After `go clean -testcache`, `make check` reaches `go vet ./...` and stops on the missing `github.com/Shiftuia/faro/leases` package. All 24 tests compile against a signature-only stub in a disposable module copy.

| Tests | Result on HEAD |
|---|---|
| `TestTypedResultInvalidUTF8KeepsUsage` | Running `go test -count=1 -v fixture_test.go typed_result_test.go` in this directory reaches the assertion and reports `got running/-, want failed/invalid_output`. |
| `TestSessionsResumeAndRetire`, `TestRotationDuringOutstandingSubmit`, `TestRetiringSecretDuringUnfinishedRescan`, `TestTransientHeartbeat`, `TestCorruptSessionsFile` | Await the lease package. |
| `TestIntentCommitPrecedesSubmit`, `TestUnboundedSubmitReplay`, `TestEndedSessionLookup`, `TestSubmitOutcomes`, `TestCancelDuringSubmit`, `TestCancelWithoutStopHandler` | Await the lease package. |
| `TestSSEFetchesLeaseView`, `TestWatcherFollowsNewGrant`, `TestWatcherFencesInFlightView`, `TestWatcherProjectsFutureEnum`, `TestGenerationChangesAtWriterReservation` | Await the lease package. |
| `TestHistoryResetTriggers`, `TestStaleResetSignal`, `TestRestartFinishesRescan`, `TestStaleRescanCompletion` | Await the lease package. |
| `TestSubscriberCursorAndImport`, `TestSubscriberFencesAndRollback`, `TestOpenStreamAcrossBrokerRestart` | Await the lease package. |
