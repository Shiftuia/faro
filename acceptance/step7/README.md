# Step 7 acceptance

| Case | Acceptance criterion |
|---|---|
| AC-1 | A typed worker result containing invalid UTF-8 ends its own run as failed/invalid_output and preserves independent invocation usage. |
| AC-2 | Open and resume a Faro session, heartbeat at the returned TTL/3, atomically rotate its private file, and keep each retiring secret through active submissions, persisted intents, draining leases, and unfinished resets. |
| AC-3 | Persist the start command's whole-need request identity before sending. Reconcile ambiguous replies across retries, cancel, restart and rescan. Only a current-generation confirmed absence allows rebinding an intent. |
| AC-4 | Watch open leases through termination. Store the fetched projection, ordered by generation and revision, and produce the run's lease-loss effects. An SSE transition triggers a GET even when a long poll is already outstanding (L-8). |
| AC-5 | A rolled-back revision, a confirmed missing recorded lease, or a lost event cursor resets history once. Finish the durable rescan of open leases, unresolved intents and broker status before resuming streams. Preserve a terminal view when releasing a restored holding (R-9). |
| AC-6 | Resume SSE from its committed cursor. Import warning and alert identities once with their notification. Advance info events and fence stale subscribers. |

## Fixtures and concurrent writes

The fixture migrates a temporary SQLite database in WAL mode. It creates and admits research tasks through the engine, claims real outbox commands, and observes committed effects through a second connection. Each lease scenario runs in a Go virtual clock. The injected HTTP transport uses channels to hold individual broker requests open. Requests and replies use the pinned hostres schemas, with one deliberate later-minor enum extension.

| Read awaiting application | Concurrent change and observable result |
|---|---|
| Current session and its references | Hold the old file descriptor and a submitted request across rotation. The descriptor still reads the complete previous file. The replacement has mode 0600. An outstanding submit, unresolved intent, ended run with a draining lease, or stale terminal row during rescan keeps its secret. Restart repeats the durable checks. |
| Prepared intent and its submit reply | Abort the SQLite intent update and check broker traffic and the run directory. On retry, the peer reads the committed session and command key at the first POST. Lose its reply, inject timeouts and 503s, then return a queued view followed by a grant. Inspect lease.json inside the worker callback. |
| Outstanding start, stop and FR-27 lookup | Commit cancellation while the first POST is outstanding. The stop recovers the original request, records the lease and releases it abandoned. Deliver the original grant after cancellation. Advance history during an ended-session lookup before answering 404 and require a new lookup. |
| Open-lease row and returned GET | Commit a newer revision, a new generation, or a replacement lease ID during the poll. A separate SQLite authorizer commits a reset immediately before the observation writer reserves its transaction. Inspect the stored view and stop commands. |
| SSE transition and its fetched view | Return a grant event and a contradictory fetched draining view. Repeat with a failed GET and successful long poll. Inspect the projection, observation key and single stop command. |
| Reset signal and baseline completion | Commit a new history while an old poll, subscription or status request is outstanding. Check the cursor, projection and release traffic. Restart with the rescan bit set and inspect it from a separate connection when the subscriber or long poll starts. |
| SSE cursor and import | Change the generation, instance, sequence or rescan bit after subscription. Abort the notification insert or cursor update, restart, and replay. Verify the import, notification and cursor together. |

The session-file check observes replacement through an open descriptor. Power-loss durability of fsync is outside what this process-level test can establish. The worker callback represents a prepared run with an inactive unit. The tests exercise only the lease side of that handoff.

## Verification on e19f7b3

After `go clean -testcache`, `make check` stops at `go vet ./...` because HEAD has no `github.com/Shiftuia/faro/leases` package. The 18 tests compile against the signatures below in a disposable module copy. The following results distinguish the executed engine regression from tests awaiting the lease implementation.

| Tests | Result on HEAD |
|---|---|
| `TestTypedResultInvalidUTF8KeepsUsage` | Fails independently. The stage run remains `running` with a NULL failure class. Expected `failed/invalid_output`, with invocation usage linked to its end event. |
| `TestSessionsResumeAndRetire`, `TestRotationDuringOutstandingSubmit`, `TestRetiringSecretDuringUnfinishedRescan` | Missing lease package. |
| `TestIntentCommitPrecedesSubmit`, `TestUnboundedSubmitReplay`, `TestEndedSessionLookup`, `TestCancelDuringSubmit` | Missing lease package. |
| `TestSSEFetchesLeaseView`, `TestWatcherFencesInFlightView`, `TestWatcherProjectsFutureEnum`, `TestGenerationChangesAtWriterReservation` | Missing lease package. |
| `TestHistoryResetTriggers`, `TestStaleResetSignal`, `TestRestartFinishesRescan`, `TestStaleRescanCompletion` | Missing lease package. |
| `TestSubscriberCursorAndImport`, `TestSubscriberFencesAndRollback` | Missing lease package. |

Run the engine regression from this directory with `go test -count=1 -v fixture_test.go typed_result_test.go`.

## Public stub API

The new package is `github.com/Shiftuia/faro/leases`. The constructor accepts the existing engine as its writer. It may take a consumer-defined interface satisfied by that engine.

```go
func New(db *sql.DB, writer *engine.Engine, cfg contract.Config,
    transport http.RoundTripper, onGrant func(contract.CommandRecord) error) *Manager

func (*Manager) Run(ctx context.Context) error
func (*Manager) Handle(ctx context.Context, command contract.CommandRecord, attempt int64) error
func (*Manager) WaitKind(run contract.UUID) contract.WaitKind
```

`Run` opens or resumes the session and drives recovery, heartbeats, the watcher and SSE until cancellation. A new manager receives the same database and files on restart. `Handle` is the lease side of a claimed start or stop attempt. It returns when the command's lease outcome is resolved or interrupted. Both paths use the supplied broker transport. The grant callback receives the original start command after its lease reference is readable from the prepared run directory. `WaitKind` exposes the current broker wait for a run, with an empty value when the wait clears. Tests use ordinary Go timers with `testing/synctest`.
