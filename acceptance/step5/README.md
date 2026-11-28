# Step 5 acceptance · store, config and roles

The suite uses file-backed SQLite in WAL mode with foreign keys enabled. Each database has a single-connection reader pool and an independent writer pool. The writer commits synchronously between reads, so transaction ordering is deterministic. The role tests use a local Git repository with isolated Git configuration and disabled hooks.

| Case | Tests | Acceptance criterion |
|---|---|---|
| AC-1 · NFR-3 | `TestGooseRoundTrip` | Goose records version 1 and creates all ten STRICT tables. Repeating Up preserves an existing event. Down returns to version 0 and removes the tables. A subsequent Up starts empty. |
| AC-2 · sqlc | `TestSQLCBindings`, `TestGateDeadlineSQLProjection`, `TestOpenGateDeadlines` | Both SQL files have generated bindings for every named query (38 at the step-5 baseline). The checked-in deadline query exposes `kind` and `opened_seq`. Its bound rows carry the opening event's actual seq, gate and task IDs, kind, default and deadline. Only dated open gates appear, in opening-event order. |
| AC-3 · FR-26, D-113, D-114 | `TestReadTxSnapshot` | A writer commits after the first bound read. The second read in the same deferred transaction sees the original rows. The callback error propagates and a fresh read sees the commit. |
| AC-4 · D-116, NFR-12 | `TestCanonicalTS`, `TestBoundQueueTimestamps`, `TestBoundHealthAndMaintenanceTimestamps`, `TestBoundInsightTimestamps`, `TestTimestampQueriesRejectInvalidParameters`, `TestSoleTimestampCodec` | Wire UTC accepts zero through nine fractional digits and stores exactly nine. Each timestamp parameter goes through the production codec, including both bounds of each insight and both health thresholds. Real rows distinguish equality and a one-nanosecond difference. Invalid dates fail on empty tables too. `LastMaintenance` has no time parameter and returns the maximum stored time of a successful maintenance run. |
| AC-5 · R-10, FR-105 | `TestNextDeadlineAfterElapsedRetry` | A busy account holds up a waiting retry due at 00:01. The next deadline at and after 00:01 is the 00:30 gate. At 00:30 no future deadline remains. The stored retry time survives. |
| AC-6 · V-10, D-113 | `TestStaleDispatchSelection` | A committed stop between selection and claim fences the old start. The bound claim affects zero rows. The stop claim succeeds and persists attempt 1 with a canonical dispatch timestamp. |
| AC-7 · FR-75, NFR-4 | `TestTOMLConfig`, `TestConfigFailsClosed` | Load valid TOML, its role bridge and session TTL default. Omitted nullable settings represent null. Unknown keys at the root, nested tables, array elements and inline candidates fail. So do type, schema, required-field and duplicate-key errors. |
| AC-8 · FR-31, D-123 | `TestRoutingAtLoad` | Require a fallback and an enabled account for each candidate CLI. Reject unknown selectors, duplicate triples and distinct overlapping rows tied for most specific, in either order. Accept fallback plus a stronger row and disjoint equally specific rows. |
| AC-9 · FR-26, D-113, D-123 | `TestStartupReferencesInReadTx`, `TestStartupRetryPins` | Before scheduling or serving, check active task roles, every repo in the stored spec (including extras) and active direct or inherited account pins. Report all conflicting task IDs and the affected active run IDs. A spare enabled Claude account cannot replace a missing or disabled pin. Terminal history on its own is harmless. A writer introduces conflicts in one commit between two checks in the original snapshot. Only the fresh check refuses startup. |
| AC-10 · FR-19, D-023 | `TestRolesAtAppliedCommit`, `TestRoleManifestValidationAtLoad` | Resolve the configured ref to a commit and load manifests and ordered instruction bytes from that commit. The config bridge supplies permissions, default model and compatible work types. Moving the ref and editing the checkout preserve the pinned result. Reject unknown or incompatible roles, absent bridges, missing commits, and invalid or missing configured manifests, even before the role is requested. |

The sole-codec test runs one child `go test` using a temporary Go build overlay. The overlay makes one valid time fail inside `store.CanonicalTS` and the child passes that time independently in every timestamp parameter position. This distinguishes a shared codec from a duplicate formatter that happens to return identical strings. The worktree stays untouched.

The step-6 engine owns the write loop, scheduling races, intake replay, switch expiry application and completion attempt fencing. The startup guard and the stale dispatch claim above exercise the store operations that step 6 will call.

## Verification against 126d0d4

After `go clean -testcache`, `make check` stops at `go vet ./...` with `no required module provides package github.com/Shiftuia/faro/config`. The step-5 package cannot start its tests on this revision. Store, config and roles are the missing production APIs, and goose is also absent from the module requirements.

Running `go test acceptance/step5/bindings_test.go` separately executes two tests on HEAD. `TestSQLCBindings` reports all 38 methods missing. `TestGateDeadlineSQLProjection` reports that the actual columns are `[id task_id default_option deadline]`, missing both `kind` and `opened_seq`. The other 18 tests in the table are blocked at package setup. All 20 compile and list in a disposable copy with the public stubs.

## Public stub API

Package paths below use the module prefix `github.com/Shiftuia/faro/`. The tests call the public entry points below. Generated row names, sqlc's package path, and private loader and transaction helpers are implementation choices.

### store

```go
func MigrateUp(ctx context.Context, db *sql.DB) error
func MigrateDown(ctx context.Context, db *sql.DB) error
func ReadTx(ctx context.Context, db *sql.DB, read func(*sql.Tx) error) error
func CanonicalTS(wire string) (string, error)
func CheckStartup(ctx context.Context, tx *sql.Tx, cfg contract.Config) error
func New(tx *sql.Tx) *Queries
```

`New` may accept sqlc's wider database interface. It binds reads and writes to the supplied transaction. The store accepts wire timestamps at its public boundary and calls sqlc with canonical values. Row type names in these signatures stand for the corresponding generated results.

```go
func (*Queries) QueuedTasks(ctx context.Context) ([]QueuedTasksRow, error)
func (*Queries) OpenGateDeadlines(ctx context.Context) ([]OpenGateDeadlinesRow, error)
func (*Queries) SwitchRows(ctx context.Context, since string) ([]SwitchRowsRow, error)
func (*Queries) NextDeadline(ctx context.Context, now string) (sql.NullString, error)
func (*Queries) DispatchableCommands(ctx context.Context, now string, maxRows int64) ([]DispatchableCommandsRow, error)
func (*Queries) ClaimCommandAttempt(ctx context.Context, id string, seenAttempts int64, now string) (int64, error)
func (*Queries) HealthCounts(ctx context.Context, now, dayAgo string) (HealthCountsRow, error)
func (*Queries) LastMaintenance(ctx context.Context) ([]LastMaintenanceRow, error)
func (*Queries) InsightCost(ctx context.Context, from, to string) ([]InsightCostRow, error)
func (*Queries) InsightRunTimes(ctx context.Context, from, to string) ([]InsightRunTimesRow, error)
func (*Queries) InsightWaits(ctx context.Context, from, to string) ([]InsightWaitsRow, error)
func (*Queries) InsightFailureRate(ctx context.Context, from, to string) ([]InsightFailureRateRow, error)
```

The gate row exposes `ID`, `TaskID`, `Kind`, `OpenedSeq`, `DefaultOption` and `Deadline` (nullable text). An absent future deadline is SQL NULL. The other assertions use the corresponding named SQL projections, including command `Attempts` and health `HostresWarnings24h`.

### config and roles

```go
// config
func Load(path string) (contract.Config, error)

// roles
type Set struct {
    Commit string
    // Holds validated roles at Commit.
}
type Role struct {
    Instructions []byte
    Bridge       contract.RoleBridge
}
func Load(ctx context.Context, cfg contract.Config, ref string) (Set, error)
func (s Set) For(id, workType string) (Role, error)
```

Startup can load the TOML, resolve the agent-skills ref and validate its configured manifests, then run `CheckStartup` inside `ReadTx`. Supplying the commit recorded by `config.applied` to `roles.Load` reopens the same instruction bytes. The role tests assert instruction order and content while leaving separator and heading formatting to the loader.
