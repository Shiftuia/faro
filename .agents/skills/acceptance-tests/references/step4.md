# Step 4: queue evaluator, ops aggregate and notifications

Pure packages: `core/ops.Apply(state, input, matched *CommandPayloadRunMaintenance, cfg, ids)` (the writer passes the matched outbox row's maintenance payload on completion, nil otherwise), `core/queue.Evaluate(snapshot) (*Decision, WaitMap, error)` (nil decision and nil error = fixed point; task waits keyed by task id, run waits by run id; the snapshot builder supplies the predecessor route of waiting backoffs and resumed runs), `notify.For(in, derived, target, nextID)`, and `engine.NewDerivedIDs(inputID, inputTS)`.

| Case | Acceptance criterion |
|---|---|
| AC-1 | Claims and waiting agent runs compete by effective priority, then writer enqueue seq; aging stops at `p2`; an unchanged snapshot with shuffled map insertion order gives byte-identical decisions and waits. |
| AC-2 | A full account or a held vault repo lease blocks its own waiter; committing a holder changes the next decision and the live waits. An unpinned execute run uses its role default when configured, else the first eligible candidate of the most specific matching routing row; the chosen route reaches the aggregate; a pinned retry keeps its route; every wait satisfies the read API schema. |
| AC-3 | Slot overrides 0..64 are accepted, others refused, and pause values other than 0 and 1 refused; claims and waiting execute runs resume only below the limit; deliver proceeds during drain-down and consumes no slot. |
| AC-4 | A committed pause blocks a queued claim and shows a `paused` wait; a waiting execute run can still be admitted. |
| AC-5 | The evaluator refuses a missing or disabled retry pin even with an enabled spare for the same CLI. |
| AC-6 | At the deadline a failure gate defaults to `cancel` (R-8). An elapsed retry behind a busy account yields no decision until other work is due; a free account admits a retry only at or after its deadline; the later admission carries the original backoff and contention (R-10). |
| AC-7 | Successful and failed scheduled GC and backup each emit one successor anchored at completion; only the matched scheduled completion advances cadence; a notification completion creates none. |
| AC-8 | Switch reasons and alert subjects accept ordinary Unicode and reject NUL and forbidden controls before changing state. |
| AC-9 | Expiry needs the active set seq and a due timestamp; a due expiry restores the default and emits one notification (R-11). |
| AC-10 | A claim counts the overlap of its wait with historical pause rows; a stage admission attributes zero seconds to pause. |
| AC-11 | A gate without an applicable stopping deadline stays open, and a dated non-stopping default is refused. |
| AC-12 | Open alerts are unique by `(kind, subject)`; clearing needs an open alert id. Gate openings, accepted alert changes, imported broker events and switch expiry notify the configured target; operator switch writes, rejected inputs and an empty target emit nothing. Commands reference the causing input and the event to render; replay shares one id cursor with the aggregate. |

## Step 4e regressions
1. A waiting execute backoff retry needs the predecessor route in the snapshot; a nil route is an evaluation error before and at the deadline, even when a role default or the routing table could supply one.
2. Equally specific strongest routing matches are an evaluation error in either row order; a stronger matching row wins.
3. The production id source gives the same UUIDv7 sequence for the same input: Unix milliseconds of the input timestamp, then the first 74 bits of SHA-256 over the 16 UUID bytes followed by the one-based cursor as a big-endian uint64.
4. An operator replacement earlier than the active switch's creation emits `event.rejected(invalid_transition)` and keeps the switch; one at the same timestamp succeeds.

## Boundaries
Step 4 exercises R-8 and R-11 by feeding a real stale proposal to the owning aggregate; capacity and pause tests compare fresh snapshots. Startup refusal of missing or disabled pins and the SQL deadline query are step 5; the one-transaction writer probes and the wake loop are step 6; persisted waits and the matched live broker wait sample are step 12; health-driven clearing, Discord delivery and the import path are step 13.
