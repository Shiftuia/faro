# Step 6 acceptance

| Case | Acceptance criterion |
|---|---|
| AC-1 | Startup resolves a queued execute role against its pinned declaration and honours the declaration's override flag. Reopening pinned Git instructions yields the original bytes even with a replacement ref. |
| AC-2 | Each scheduling decision samples its time, reads, and applies under its own SQLite writer reservation. Claim, admission, and the idle evaluation observe successive commits. An outbox failure rolls back its admission. |
| AC-3 | Restart requeues interrupted dispatches and preserves attempts. Dispatch claims pending work before IO. A late report is fenced (G-1f). A cancel between selection and claim suppresses start IO for a fresh or recovered start (G-2f). Cancelling a waiting delivery stops it immediately (R-2). |
| AC-4 | All four HTTP writes authenticate the configured bearer actor and share one durable actor/key namespace. Validate before lookup, replay original successes and mapped domain errors, and leave fresh intake failures unrecorded. Unknown internal input produces only a schema rejection (R-6). |
| AC-5 | One transaction probe exercises both commit orders for pinned and unpinned admissions, vault delivery, claim and admission under a slot cut, pause and intake replay, maintenance completion fencing, and switch replacement during expiry. Inspect committed rows, writer seqs and outbox effects. |
| AC-6 | The first scheduling pass resolves an overdue gate as system (R-8). With an elapsed retry behind an occupied account, the next deadline is the later gate. The running engine sleeps until that deadline and preserves the retry timestamp (R-10). |
| AC-7 | A task created over HTTP schedules from its pinned entry stage. A worker end report stores the result and usage, closes open run commands, and follows the declared edge or recorded cancel. Derived events and notifications share the input’s deterministic ID sequence. |
| AC-8 | A committed input wakes an idle engine at the same virtual instant. Cancel and actor/key races serialize in either order, and a failed cancel rolls back every write. |
| AC-9 | Each route requires its declared permission and compares all caller identity fields. Intake enforces declaration rules. A current command result affects its own command once, including failed scheduled maintenance. |

## Transaction and clock probes

`TestWriterTransactions` runs ten cases in both commit orders on a migrated, file-backed WAL database. Each pool owns a separate physical connection. In one order the competing write commits first. In the other, the production read/apply callback synchronously attempts the competing `BEGIN IMMEDIATE` with a zero busy timeout. If it acquires the reservation, the competitor commits while the proposal is outstanding and the test reports the exposed boundary. If it receives `SQLITE_BUSY`, the test completes the original turn, retries the competitor, and checks both committed outcomes. SQLite row-change and commit hooks also catch a writer that releases and reacquires its reservation before applying the proposal. The slot cut leaves capacity equal to current usage for the claim case and below usage for the admission case. The account and vault cases run the competing scheduler on the second pool.

The pause case uses authenticated HTTP requests, an accepted key, a fresh key, and a key owned by a switch event. At the SQLite authorizer, the peer attempts a reservation when the writer prepares a decision read. The probe therefore catches a snapshot read before the production callback or before the writer acquires its lock. The four matched HTTP replays also check the reservation when SQLite reads `events.idempotency_key`. The cancel and same-key cases submit competing HTTP writes through the peer pool and check the durable winner. The maintenance case advances the attempt using the store's bound requeue and claim operations. The expiry case compares the replaced switch's writer seq, the active row, and notification count.

`TestElapsedRetrySleepsUntilGate` runs the production wake loop inside Go's virtual clock. The independent reader checks the actual SQL deadline. The evaluation counter stays flat from 00:01 through one nanosecond before 00:30. At 00:30 the engine closes the gate while the original retry remains waiting.

`TestCommitWakesIdleRun` submits through HTTP while the engine sleeps with a future gate deadline. The task reaches admission with zero virtual time elapsed. `TestIntakeThroughRunEnd` follows a fresh research task through delivery, a decision gate, or a cancel racing with its worker result. A SQLite hook counts the transactions that write the result, invocations, derived events and commands. The gate case uses the stored input ID and timestamp to check the cursor through the notification ID. A separate HTTP cancel test aborts the stop-command insert, checks the prior state from the peer, and retries the same key.

## Step 6d regressions

| Finding | Acceptance check |
|---|---|
| 1 | Authenticated intake commits immediately before the scheduler's first reservation or between two decisions. The claim, task projection, and stage run use the later clock. A due gate also wakes `Run` while an HTTP intake holds the writer reservation. After the intake commits, `Run` closes the gate and admits the task. |
| 2 | A successful GC report for a dispatched backup command returns an error with no durable writes. The genuine backup report completes the same attempt and schedules the next backup. |
| 3 | A superseded GC success remains in the audit log with its derived rejection. `LastMaintenance` reports the previous successful GC when present and advances only when the current attempt succeeds. |
| 4 | An invalid UTF-8 byte in the document or a typed string slice reaches `Submit` directly. The run ends as `invalid_output`, keeps its usage, and opens a failure gate. Valid Unicode Markdown, including a literal U+FFFD, is preserved. |
| 6 | The clock changes at SQLite's `BEGIN` after dispatch selection. Rollback leaves the command pending without IO. A successful claim records the later clock in `dispatched_at`. |

## Test list and verification on 4d9f9b9

After `go clean -testcache`, `make check` reaches `go vet ./...` and stops at the missing `github.com/Shiftuia/faro/api` import. The engine entry points and dispatch package below also belong to step 6.

| Tests | Result on HEAD |
|---|---|
| `TestQueuedPinnedExecuteRole` | Fails for the missing default and the override-disabled declaration. Both return a nil startup error. The permitted override passes. |
| `TestGitReplacementCannotChangePinnedInstructions` | Fails. Loading the original SHA returns the replacement commit's instructions. |
| `TestOneTransactionPerDecision`, `TestOutboxFailureRollsBackAdmission`, `TestWriterTransactions` | Await the engine and write API. |
| `TestStartupRequeueAndPendingDispatch`, `TestCancelAfterDispatchSelection`, `TestSupersededStartReport` | Await the engine and dispatcher. |
| `TestWaitingDeliveryCancel`, `TestUnknownInput`, `TestOverdueGateOnRestart`, `TestElapsedRetrySleepsUntilGate` | Await the engine and write API. |
| `TestIntakeThroughRunEnd`, `TestCommitWakesIdleRun`, `TestHTTPCancelRollsBack`, `TestStartupRejectsDisabledPinnedAccount` | Await the engine and write API. |
| `TestFailedMaintenanceAndDuplicateReport`, `TestMismatchedCommandReport` | Await the command-result writer. |
| `TestEndpointPermissionMatrix`, `TestGateAndSwitchReplayIdentity`, `TestDeclarationIntakeRules`, `TestWebAliasHashesCallerRequest` | Await the HTTP handler and writer. |
| `TestBearerWritePermissions`, `TestUnifiedWriteReplay`, `TestRejectedWriteReplay`, `TestGateDomainErrorsKeepTheirKeys`, `TestFreshIntakeValidation` | Await the HTTP handler and writer. |

Run the two existing-package regressions independently from this directory with `go test -count=1 -v fixtures_test.go leftovers_test.go`. All 27 test functions compile against the public signatures below in a disposable module copy. The SQLite probe accepted a reserved read and rejected both deliberate faults in that copy, a read before reservation and a release before application.

## Public stub API

These are the production entry points used by the tests. The module prefix is `github.com/Shiftuia/faro/`. They can delegate to the existing store queries, aggregates and notification builder.

### engine

```go
func New(db *sql.DB, cfg contract.Config, agentSkillsCommit contract.GitSHA,
    now func() time.Time, afterRead func()) *Engine

func (*Engine) Startup(ctx context.Context) error
func (*Engine) Schedule(ctx context.Context) error
func (*Engine) Run(ctx context.Context) error
func (*Engine) Submit(ctx context.Context, input contract.EventRecord) error
func (*Engine) ClaimCommandAttempt(ctx context.Context, id string, seen int64, now string) (int64, error)
```

The fixture supplies a migrated database, the applied configuration, its agent-skills commit and a pinned declaration. `Startup` runs recovery after the process acquires its lock. `Schedule` drains to a fixed point with a fresh time sample per reserved transaction. `Run` drives the scheduling and deadline wait loop until cancellation. `Submit` accepts an internal input, assigns writer identity and seq, and returns once its outcome commits. A persisted domain rejection completes the submission. `ClaimCommandAttempt` samples the clock inside its transaction and returns the affected row count after commit.

The optional synchronous `afterRead` observer runs at the production read/apply boundary. For scheduling it runs after each evaluation, including the idle evaluation. For intake and command results it runs after reading the facts that determine the outcome and before applying it. A nil observer is the ordinary production path.

### api

```go
func NewWriteHandler(e *engine.Engine, cfg contract.Config) http.Handler
```

The handler uses `submit` for task creation, `answer_gates` for gate answers and `control` for cancellation and switch changes. The intake hash covers the canonical caller request before alias expansion or defaults. The tests send bearer-authenticated requests through `ServeHTTP` and read the committed database through the other pool.

### dispatch

```go
func Once(ctx context.Context, db *sql.DB, now string, limit int64,
    claim func(context.Context, string, int64, string) (int64, error),
    send func(contract.CommandRecord, int64) error) error
```

One dispatch pass selects due pending rows and calls the writer's claim operation with the seen attempt. A successful claim hands the command and its incremented attempt to the side-effect adapter. The G-2f test commits a real HTTP cancel at this callback before forwarding the stale claim.
