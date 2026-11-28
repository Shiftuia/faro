# Step 4 acceptance · queue and operations

| Case | Acceptance criterion |
|---|---|
| AC-1 · FR-22, FR-26, FR-27 | Claims and waiting agent runs compete by effective priority then writer enqueue seq. Aging stops at p2. Replaying an unchanged snapshot with shuffled map insertion order gives byte-identical decisions and waits. |
| AC-2 · FR-23, FR-25, FR-34 | A full account or held vault repo lease blocks its own waiter. Committing a holder changes both the next decision and the live waits. A pinned retry retains its route. |
| AC-3 · FR-23, H-3 | Accept lower slot overrides, including zero. Claims and waiting execute stages resume only below the limit. Deliver can proceed during drain-down. |
| AC-4 · FR-3, FR-76, D-114 | A fresh opt-in submission sees the current pause. A matched replay retains its admission. An intervening pause also changes the next claim and its read-side wait. |
| AC-5 · X-16, D-123 | Missing pinned accounts fail closed. For a disabled pin the brief requires an internal `account_disabled` wait and no fallback. |
| AC-6 · R-8, R-10 | At the deadline a failure gate defaults to cancel. An elapsed retry behind a busy account yields no decision until other work is due. Its later admission carries the original backoff and contention. |
| AC-7 · H-6, D-118 | Successful and failed scheduled GC and backup each emit one successor anchored at completion. An operator or pre-migration completion cannot advance scheduled cadence. |
| AC-8 · H-4, D-107 | Switch reasons and alert subjects accept ordinary Unicode and reject NUL and forbidden controls before changing state. |
| AC-9 · R-11, V-7 | An intervening operator replacement fences the old expiry by set seq. Only the due expiry of the active row resets pause and produces an expiry notification. |

D-113 interleavings use explicit writer order. Scheduling and intake consume the snapshot for the current decision. The tests inject a committed change between evaluations. R-8 and R-11 additionally feed the actual stale proposal to the aggregate that owns the target. Step 6 owns verification of SQLite transaction isolation and request-key lookup.

**Question for the implementer.** The brief explicitly requests `account_disabled`. ADR-0006 §1.1 and FR-26 require startup to refuse that configuration. AC-5 exercises the directly supplied invalid snapshot at the core boundary only. Keep D-123's startup refusal and the existing wire vocabulary. If the brief is corrected to require an evaluator error for disabled pins too, revise AC-5 in a separate acceptance run.

## Result against HEAD 7ff3068

After `go clean -testcache`, `make check` stops in `go vet ./...` on the missing `core/ops` import. The package also requires `core/queue` and `notify`. All 15 tests below are blocked at package setup. A compile-only check against temporary declarations matching the stub discovers all 15.

| Area | Tests |
|---|---|
| Ordering and replay | `TestFR22PriorityFIFOAndAging`, `TestFR22QueuedClaimOrder`, `TestFR27DeterministicReplay` |
| Admission and waits | `TestFR34PinnedAccountConcurrency`, `TestFR26UnpinnedAccountLimit`, `TestFR25RepoLease`, `TestX16DisabledAndMissingRetryPin` |
| Slots and intake | `TestFR23AgentSlotsDrainDown`, `TestFR23RandomSlotSequences`, `TestFR76PauseBetweenReadAndIntake` |
| Deadlines and stale proposals | `TestR8FailureGateTimeout`, `TestR10ElapsedRetryAndNextDeadline`, `TestR11StaleSwitchExpiry` |
| Operations | `TestH6ScheduledMaintenanceCadence`, `TestD107OpsText` |

## Public API stub

Use the module prefix `github.com/Shiftuia/faro/` for these packages. The declarations show the fields used by the suite. Existing `core/task` types carry event envelopes, typed payloads, commands and the shared ID source.

### core/ops

```go
type Switch struct {
    Set contract.EventPayloadSwitchSet
    SetSeq contract.Seq
    CreatedAt contract.Timestamp
    SupersededAt *contract.Timestamp
}
type State struct {
    Switches []Switch
    Alerts map[contract.UUID]contract.EventPayloadAlertRaised
    Maintenance map[contract.UUID]contract.CommandPayloadRunMaintenance // open outbox rows by command ID
}
type Output struct {
    State State
    Derived []task.Derived
    Commands []task.Command
}
func Apply(s State, in task.Input, cfg contract.Config, ids task.IDSource) (Output, error)
```

### core/queue

```go
type Task struct {
    ID contract.UUID
    EnqueueSeq contract.Seq
    EnqueuedAt contract.Timestamp
    PriorityClass contract.PriorityClass
    WorkType, Stage, Role contract.Key
    Tier contract.Tier
}
type Run struct {
    Task Task
    Kind contract.StageKind
    State contract.ActiveStageRunState
    Attempt int
    CreatedSeq contract.Seq
    CreatedAt contract.Timestamp
    Route *contract.Route
    RetryAfter *contract.Timestamp
    RepoID contract.Key // requested or held repo lease, empty for execute
}
type GateDeadline struct {
    Gate contract.GateRecord
    OpenedSeq contract.Seq
}
type Snapshot struct {
    Now contract.Timestamp
    Config contract.Config
    Queued []Task
    Runs map[contract.UUID]Run // active stage runs keyed by run ID
    Switches []ops.Switch
    OpenGates []GateDeadline
}
type Decision = task.Input
type WaitMap map[contract.UUID][]contract.Wait
func Evaluate(s Snapshot) (*Decision, WaitMap, error)
func CheckIntake(s Snapshot, spec contract.TaskSpec, matchedReplay bool) contract.ErrorCode
```

A nil decision means the scheduler has reached a fixed point for this snapshot. Task waits are keyed by task ID and run waits by stage-run ID. The writer stamps the selected input with a fresh event ID and seq, and supplies the new switch row ID for an expiry. CheckIntake returns the empty code when the pause policy permits the request. Its replay argument means an earlier intake matched both key and submission hash.

### notify

```go
func For(in task.Input, derived []task.Derived, cfg contract.Config, ids task.IDSource) []task.Command
```

R-11 passes the actual ops result and the same ID source to the expiry notification builder.
