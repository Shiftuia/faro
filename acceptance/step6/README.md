# Step 6 acceptance

| Case | Acceptance criterion |
|---|---|
| AC-1 | Startup resolves a queued execute role against its pinned declaration and honours the declaration's override flag. Reopening pinned Git instructions yields the original bytes even with a replacement ref. |
| AC-2 | Each scheduling decision reads and applies under a SQLite writer reservation. Claim, admission, and the idle evaluation observe successive commits at the same scheduling time. An outbox failure rolls back its admission. |
| AC-3 | Restart requeues interrupted dispatches and preserves attempts. Dispatch claims pending work before IO. A late report is fenced (G-1f). A cancel between selection and claim suppresses start IO for a fresh or recovered start (G-2f). Cancelling a waiting delivery stops it immediately (R-2). |
| AC-4 | All four HTTP writes authenticate the configured bearer actor and share one durable actor/key namespace. Validate before lookup, replay original successes and mapped domain errors, and leave fresh intake failures unrecorded. Unknown internal input produces only a schema rejection (R-6). |
| AC-5 | One transaction probe exercises both commit orders for pinned and unpinned admissions, vault delivery, claim and admission under a slot cut, pause and intake replay, maintenance completion fencing, and switch replacement during expiry. Inspect committed rows, writer seqs and outbox effects. |
| AC-6 | The first scheduling pass resolves an overdue gate as system (R-8). With an elapsed retry behind an occupied account, the next deadline is the later gate. The running engine sleeps until that deadline and preserves the retry timestamp (R-10). |

## Transaction and clock probes

`TestWriterTransactions` runs eight rows in both commit orders on a migrated, file-backed WAL database. Each pool owns a separate physical connection. In one order the competing write commits first. In the other, the production read/apply callback synchronously attempts the competing `BEGIN IMMEDIATE` with a zero busy timeout. If it acquires the reservation, the competitor commits while the proposal is outstanding and the test reports the exposed boundary. If it receives `SQLITE_BUSY`, the test completes the original turn, retries the competitor, and checks both committed outcomes. SQLite row-change and commit hooks also catch a writer that releases and reacquires its reservation before applying the proposal. The slot cut leaves capacity equal to current usage for the claim case and below usage for the admission case. The account and vault cases run the competing scheduler on the second pool.

The pause case uses authenticated HTTP requests, an accepted key, a fresh key, and a key owned by a switch event. A SQLite authorizer on the writer connection observes the read of `events.idempotency_key` during the matched replay. The maintenance case advances the attempt using the store's bound requeue and claim operations. The expiry case compares the replaced switch's writer seq, the active row, and notification count.

`TestElapsedRetrySleepsUntilGate` runs the production wake loop inside Go's virtual clock. The independent reader checks the actual SQL deadline. The evaluation counter stays flat from 00:01 through one nanosecond before 00:30. At 00:30 the engine closes the gate while the original retry remains waiting.

## Test list and verification on c8531b8

After `go clean -testcache`, `make check` reaches `go vet ./...` and stops at the missing `github.com/Shiftuia/faro/api` import. The engine entry points and dispatch package below also belong to step 6.

| Tests | Result on HEAD |
|---|---|
| `TestQueuedPinnedExecuteRole` | Fails for the missing default and the override-disabled declaration. Both return a nil startup error. The permitted override passes. |
| `TestGitReplacementCannotChangePinnedInstructions` | Fails. Loading the original SHA returns the replacement commit's instructions. |
| `TestOneTransactionPerDecision`, `TestOutboxFailureRollsBackAdmission`, `TestWriterTransactions` | Await the engine and write API. |
| `TestStartupRequeueAndPendingDispatch`, `TestCancelAfterDispatchSelection`, `TestSupersededStartReport` | Await the engine and dispatcher. |
| `TestWaitingDeliveryCancel`, `TestUnknownInput`, `TestOverdueGateOnRestart`, `TestElapsedRetrySleepsUntilGate` | Await the engine and write API. |
| `TestBearerWritePermissions`, `TestUnifiedWriteReplay`, `TestRejectedWriteReplay`, `TestGateDomainErrorsKeepTheirKeys`, `TestFreshIntakeValidation` | Await the HTTP handler and writer. |

Run the two existing-package regressions independently from this directory with `go test -count=1 -v fixtures_test.go leftovers_test.go`. All 17 test functions compile against declaration-only stubs in a disposable module copy.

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

The fixture supplies a migrated database, the applied configuration, its agent-skills commit and a pinned declaration. `Startup` runs recovery after the process acquires its lock. `Schedule` drains one fixed point with the same sampled time. `Run` drives the scheduling and deadline wait loop until cancellation. `Submit` accepts an internal input, assigns writer identity and seq, and returns once its outcome commits. A persisted domain rejection completes the submission. `ClaimCommandAttempt` returns the affected row count after commit.

The optional synchronous `afterRead` observer runs at the production read/apply boundary. For scheduling it runs after each evaluation, including the idle evaluation. For intake and command results it runs after reading the facts that determine the outcome and before applying it. A nil observer is the ordinary production path.

### api

```go
func NewWriteHandler(e *engine.Engine, cfg contract.Config) http.Handler
```

The handler serves the four contracted POST routes. The tests send bearer-authenticated requests through `ServeHTTP` and read the committed database through the other pool.

### dispatch

```go
func Once(ctx context.Context, db *sql.DB, now string, limit int64,
    claim func(context.Context, string, int64, string) (int64, error),
    send func(contract.CommandRecord, int64) error) error
```

One dispatch pass selects due pending rows and calls the writer's claim operation with the seen attempt. A successful claim hands the command and its incremented attempt to the side-effect adapter. The G-2f test commits a real HTTP cancel at this callback before forwarding the stale claim.
