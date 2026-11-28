# Step 4 acceptance · queue and operations

| Case | Acceptance criterion |
|---|---|
| AC-1 · FR-22, FR-26, FR-27 | Claims and waiting agent runs compete by effective priority then writer enqueue seq. Aging stops at p2. Replaying an unchanged snapshot with shuffled map insertion order gives byte-identical decisions and waits. |
| AC-2 · FR-23, FR-25, FR-34 | A full account or held vault repo lease blocks its own waiter. Committing a holder changes both the next decision and the live waits. A pinned retry retains its route. |
| AC-3 · FR-23, H-3 | Accept slot overrides from zero through 64. Reject 65. Claims and waiting execute stages resume only below the limit. Deliver can proceed during drain-down. |
| AC-4 · FR-3, FR-76, D-114 | A fresh opt-in submission sees the current pause. A matched replay retains its admission. An intervening pause also changes the next claim and its read-side wait. |
| AC-5 · X-16, D-123 | The evaluator refuses a missing or disabled retry pin even with an enabled spare for the same CLI. Step 5 refuses this configuration before scheduling and names the conflicting tasks and runs. |
| AC-6 · R-8, R-10 | At the deadline a failure gate defaults to cancel. An elapsed retry behind a busy account yields no decision until other work is due. A free account admits a retry only at or after its deadline. Its later admission carries the original backoff and contention. |
| AC-7 · H-6, D-118 | Successful and failed scheduled GC and backup each emit one successor anchored at completion. Only the matched scheduled completion advances cadence. |
| AC-8 · H-4, D-107 | Switch reasons and alert subjects accept ordinary Unicode and reject NUL and forbidden controls before changing state. |
| AC-9 · R-11, V-7 | Expiry requires both the active set seq and a due timestamp. A due expiry restores the switch default and emits one notification. |
| AC-10 · FR-91 | Claims and admissions attribute the portion of their own wait spent under historical pause rows. |
| AC-11 · FR-66, R-8 | A gate without an applicable stopping deadline stays open. |
| AC-12 · FR-27, FR-68 | Clearing an alert removes it from the open set. Notification commands identify the triggering event. Replay shares one ID cursor with the aggregate. |

## Boundaries and later obligations

- Step 4 exercises R-8 and R-11 by feeding a real stale proposal to the owning aggregate. Capacity and intake tests compare fresh snapshots. FR-25 applies the first vault admission through `task.Apply` and evaluates again with its held lease.
- Step 5 checks startup/config load for both missing and disabled pins on non-terminal runs, with a spare enabled account for the same CLI. Refuse startup before serving or scheduling and identify every conflicting task/run. Preserve the loader check for a candidate CLI with no enabled account. Step 5 also checks R-10's SQL `NextDeadline(00:01) = 00:30`.
- Step 6 owns **one parameterized writer transaction probe**. Use independent connections and a barrier at the real read/apply boundary. Complete both writes and inspect committed state and outbox rows. Each scheduling iteration uses one `BEGIN IMMEDIATE`.
  - FR-34 and FR-26 race a holder against pinned and unpinned admissions respectively. Respect account capacity and the pinned route.
  - FR-25 contends two vault deliveries. Only one holds the lease and its job carries the admitting writer seq.
  - FR-23 contends a lower slot override with claim/admit. Respect commit order, let holders drain, and admit no new agent work at or above the effective limit.
  - FR-76 commits pause before fresh opt-in intake. The rejection leaves its key unused. Replay a previously accepted key and matching hash through the real lookup under pause and recover the original task.
  - H-6 submits a completion from a superseded dispatch attempt after a newer attempt is claimed. The writer rejects it at the attempt fence. Only the matched, current scheduled completion closes the command and creates one successor.
- Step 6 also verifies R-11 transaction isolation between selecting and applying an expiry. For R-10, drive the engine wake loop with a fake clock and assert no spin between the elapsed retry and the next deadline.
- Step 12 checks persisted wait projections and the matched live hostres sample. Step 13 checks health-driven alert clearing, Discord delivery, retries and rate limits, and the R-4/R-5 import path. Step 4 covers the pure alert transitions and notification commands for alerts, opened gates and switch expiry.

## Result against b5b61b6

After `go clean -testcache`, `make check` stops in `go vet ./...` on the missing `core/ops` import. The package also requires `core/queue` and `notify`. All 22 tests below are blocked at package setup. In a temporary copy, `go test -list Test ./acceptance/step4` compiled the tests against the documented declarations and listed all 22. The existing test packages passed separately.

| Area | Tests |
|---|---|
| Ordering and replay | `TestFR22PriorityFIFOAndAging`, `TestFR22QueuedClaimOrder`, `TestFR27DeterministicReplay`, `TestFR27GateNotificationReplay` |
| Admission and waits | `TestFR34PinnedAccountConcurrency`, `TestFR26UnpinnedAccountLimit`, `TestFR25RepoLease`, `TestX16DisabledAndMissingRetryPin`, `TestFR91DurablePauseAttribution` |
| Slots and intake | `TestFR23AgentSlotsDrainDown`, `TestFR23RandomSlotSequences`, `TestFR76PauseBetweenReadAndIntake`, `TestFR23SlotExpiryRestoresConfig`, `TestFR23SlotOverrideUpperBound` |
| Deadlines and stale proposals | `TestR8FailureGateTimeout`, `TestR10ElapsedRetryBehindBusyAccount`, `TestR10RetryDeadlineWithFreeAccount`, `TestFR66GateWithoutStoppingDeadline`, `TestR11StaleSwitchExpiry` |
| Operations | `TestH6ScheduledMaintenanceCadence`, `TestD107OpsText`, `TestFR68AlertLifecycle` |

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
}
type Output struct {
    State State
    Derived []task.Derived
    Commands []task.Command
}
func Apply(s State, in task.Input, matched *contract.CommandPayloadRunMaintenance, cfg contract.Config, ids task.IDSource) (Output, error)
```

The writer supplies the matched outbox row’s maintenance payload on completion and nil for unrelated inputs.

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
func For(in contract.EventRecord, derived []contract.EventRecord, target string, nextID func() contract.UUID) []contract.CommandRecord
```

Event and command records carry their wire payloads. The caller supplies the configured target and the same cursor used by Apply.
