# Step 4 acceptance · queue and operations

| Case | Acceptance criterion |
|---|---|
| AC-1 · FR-22, FR-26, FR-27 | Claims and waiting agent runs compete by effective priority then writer enqueue seq. Aging stops at p2. Replaying an unchanged snapshot with shuffled map insertion order gives byte-identical decisions and waits. |
| AC-2 · FR-23, FR-25, FR-26, FR-31, FR-34 | A full account or held vault repo lease blocks its own waiter. Committing a holder changes both the next decision and the live waits. An unpinned execute run uses its role default when configured, otherwise the first eligible candidate in the most specific matching routing row. The chosen route reaches the task aggregate. A pinned retry retains its route identity. Every reported wait satisfies the read API schema. |
| AC-3 · FR-23, H-3 | Accept slot overrides from zero through 64. Reject values outside that range and pause values other than 0 and 1. Claims and waiting execute stages resume only below the limit. Deliver can proceed during drain-down and consumes no agent slot. |
| AC-4 · FR-76, D-114 | A committed pause blocks a queued claim and exposes its pause wait. A waiting execute run can still be admitted. |
| AC-5 · X-16, D-123 | The evaluator refuses a missing or disabled retry pin even with an enabled spare for the same CLI. Step 5 refuses this configuration before scheduling and names the conflicting tasks and runs. |
| AC-6 · R-8, R-10 | At the deadline a failure gate defaults to cancel. An elapsed retry behind a busy account yields no decision until other work is due. A free account admits a retry only at or after its deadline. Its later admission carries the original backoff and contention. |
| AC-7 · H-6, D-118 | Successful and failed scheduled GC and backup each emit one successor anchored at completion. Only the matched scheduled completion advances cadence. A notification completion creates no successor. |
| AC-8 · H-4, D-107 | Switch reasons and alert subjects accept ordinary Unicode and reject NUL and forbidden controls before changing state. |
| AC-9 · R-11, V-7 | Expiry requires both the active set seq and a due timestamp. A due expiry restores the switch default and emits one notification. |
| AC-10 · FR-91 | A claim counts the overlap of its wait with historical pause rows. Stage admission attributes zero seconds to global pause. |
| AC-11 · FR-66, R-8 | A gate without an applicable stopping deadline stays open. |
| AC-12 · FR-27, FR-68 | Open alerts are unique by (kind, subject). Clearing requires an open alert ID. Gate openings, accepted alert changes, imported hostres events and switch expiry notify the configured target. Operator switch writes, rejected inputs and an empty target emit no notification. Commands reference the causing input and identify the event to render. Replay shares one ID cursor with the aggregate. |

## Step 4e regressions

| Finding | Acceptance criterion |
|---|---|
| 1 · AC-5 | A waiting execute retry with a backoff deadline requires the predecessor route in the queue snapshot. A nil route yields an evaluation error before and at the deadline even when the role default or routing table can supply an ordinary route. |
| 2 · AC-2, FR-31 | Equally specific strongest matches yield an evaluation error in either row order. When a stronger row matches, the evaluator uses its route. |
| 3 · FR-27 | A fresh production ID source yields the same UUIDv7 sequence for the same input. The time field encodes the input timestamp in Unix milliseconds. The first 74 bits of SHA-256 fill the UUIDv7 random fields in order. The vectors encode the hash input as the 16 UUID bytes followed by the one-based cursor as a big-endian uint64. |
| 4 · AC-9 | An operator replacement earlier than the active switch's creation emits `event.rejected(invalid_transition)` and preserves the switch state. A replacement at the same timestamp succeeds. |

## Boundaries and later obligations

- Step 4 exercises R-8 and R-11 by feeding a real stale proposal to the owning aggregate. Capacity and pause tests compare fresh snapshots. FR-25 applies the first vault admission through `task.Apply` and evaluates again with its held lease.
- Step 5 checks startup/config load for both missing and disabled pins on non-terminal runs, with a spare enabled account for the same CLI. Refuse startup before serving or scheduling and identify every conflicting task/run. Preserve the loader check for a candidate CLI with no enabled account. Step 5 also checks R-10's SQL `NextDeadline(00:01) = 00:30`.
- Step 6 owns **one parameterized writer transaction probe**. Use independent connections and a barrier at the real read/apply boundary. Complete both writes and inspect committed state and outbox rows. Each scheduling iteration uses one `BEGIN IMMEDIATE`.
  - FR-34 and FR-26 race a holder against pinned and unpinned admissions respectively. Respect account capacity and the pinned route.
  - FR-25 contends two vault deliveries. Only one holds the lease and its job carries the admitting writer seq.
  - FR-23 contends a lower slot override with claim/admit. Respect commit order, let holders drain, and admit no new agent work at or above the effective limit.
  - FR-76 commits pause before fresh opt-in intake. The rejection leaves its key unused. Replay a previously accepted key and matching hash through the real lookup under pause and recover the original task.
  - H-6 submits a completion from a superseded dispatch attempt after a newer attempt is claimed. The writer rejects it at the attempt fence. Only the matched, current scheduled completion closes the command and creates one successor.
- Step 6 also verifies R-11 transaction isolation between selecting and applying an expiry. For R-10, drive the engine wake loop with a fake clock and assert no spin between the elapsed retry and the next deadline.
- Step 12 checks persisted wait projections and the matched live hostres sample. Step 13 checks health-driven alert clearing, Discord delivery, retries and rate limits, and the R-4/R-5 import path. Step 4 covers the pure alert transitions and notification commands for alerts, opened gates, hostres imports and switch expiry.

## Verification on f64c505 with the Part 1 changes

`make check` reaches `go vet ./...` and stops on the missing `core/ops` package. Step 4 also requires `core/queue` and `notify`. In a temporary module with the declarations below, `go test -list Test ./acceptance/step4` compiled and listed all 24 tests. The existing packages passed separately with `CGO_ENABLED=0` and `-count=1`.

## Public API stub

Use the module prefix `github.com/Shiftuia/faro/` for these packages. The declarations show the fields used by the suite. Existing `core/task` types carry event envelopes, typed payloads, commands and the shared ID source.

### core/ops

```go
type Switch struct {
    ID contract.UUID
    Kind contract.SwitchKind
    Value *int
    SetSeq contract.Seq
    CreatedAt contract.Timestamp
    ExpiresAt, SupersededAt *contract.Timestamp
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
    ID, TaskID contract.UUID
    Kind contract.GateKind
    DefaultOption contract.Key
    Deadline *contract.Timestamp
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
```

A nil decision with no error means the scheduler has reached a fixed point for this snapshot. Task waits are keyed by task ID and run waits by stage-run ID. The writer stamps the selected input with a fresh event ID and seq, and supplies the new switch row ID for an expiry. The snapshot builder supplies the predecessor route for waiting backoffs and resumed runs.

### notify

```go
func For(in contract.EventRecord, derived []contract.EventRecord, target string, nextID func() contract.UUID) []contract.CommandRecord
```

Event and command records carry their wire payloads. The caller supplies the configured target (empty when Discord is disabled) and the same cursor used by Apply. Each notification command uses the input timestamp and ID for creation and causation, including when its payload refers to a derived gate opening.

### engine

```go
func NewDerivedIDs(inputID contract.UUID, inputTS contract.Timestamp) (*DerivedIDs, error)
func (d *DerivedIDs) Next() contract.UUID
```

The constructor creates one cursor for the input. Step 6 wires that cursor into Apply and `notify.For`.
