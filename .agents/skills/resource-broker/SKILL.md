---
name: resource-broker
description: Use when changing or debugging the broker port, the none broker or a fake one, the engine's capacity pass or broker journal, capacity observations and the settle rule, broker history resets as the engine applies them, the opaque broker reference, the broker alerts or the broker columns.
---
# Resource broker port

The rules are in `docs/SPEC.md` ("Resource broker (port)", INV-18 to INV-22) and ADR 0008, ADR 0010 and ADR 0015. This skill is the working map.

## Shape
| File | Holds |
|---|---|
| `broker/broker.go` | the port: `Request`, `Observe`, `Release`, the observation types, `ErrUnavailable` |
| `broker/journal.go` | `Journal`: what an adapter reads and writes durably, implemented by the engine |
| `broker/none.go` | `NewNone`: every request held at once, released in memory |
| `engine/capacity.go` | `ReconcileCapacity`, the pending request, recording an answer, resolving a start report's reference |
| `engine/journal.go` | the journal writes, event import, the history reset |
| `core/task/ended.go` | `applyCapacityObserved`: which observation is kept and when it stops a run |

`engine.NewWithBroker` wires a broker; `engine.New` wires none, and `ReconcileCapacity` then fails. `Engine.Run` does not call the pass yet (see `docs/status.md`).

## Two ways to drive a broker
- The pass: `ReconcileCapacity` calls the port for every run that needs capacity or still holds some. The fake and `none` are driven this way.
- A following adapter: it long-polls and subscribes on its own and writes through the journal. The hostres manager does this and also implements the port.

## Rules that are easy to break
- The pass requests only for a run that accepts capacity and whose `start_job` was claimed. It commits `broker_pending` first; a pending request is repeated under the same `(run, request id)` after any error and after a restart, even once the run no longer wants it. When the run can no longer carry the answer, the reservation is released and the mark cleared.
- An answer is applied only if the stored reference is still the one asked about and the version is higher. The input is `stage_run.capacity_observed`; the pass keys it `capacity:<generation>:<run>:<version>`, a following adapter keys its own observations.
- A reference is a JSON object stored byte for byte. Never parse it, log its members or derive anything from it outside its adapter.
- An observation may carry a rewritten reference; the engine then rebinds the run to it. A `stage_run.started` naming an earlier observed reference, or the same JSON spelled differently, resolves to the current one; any other reference is `invalid_transition`.
- `core/task` accepts a first observation only while the start is unresolved (`started_at` null, `starting` or `stopping`). A `lost` one whose reason is not `released` stops a starting or running run as `capacity_lost`, which retries like `lost`. A terminal run keeps a settled observation.
- Every journal write compares what the caller observed inside one `BEGIN IMMEDIATE` transaction. `ConfirmCapacity` and `HoldOpenBrokerRuns` run a callback inside it, so the callback must be short and must not call the engine.
- History reset: one transaction raises the generation, settles every open run with what the adapter says is left of it, ends a still-starting run that never had an observation as `capacity_lost` (a signature per loss, so the breaker does not fire) and raises `broker_history_reset`.

## Alerts and columns
- `broker_unreachable` and `broker_contract` have the stage-run id as subject, `broker_history_reset` `<host_id>:<generation>`; `broker_session_lost` is declared and nothing raises it. Clearing the last two kinds that are not outages belongs to step 13.
- `stage_runs.broker_*` and `broker_cursor`: owners in the table of `docs/SPEC.md`. `rescan_needed` and its queries stay because `acceptance/h2` pins them; the reset sets and clears it in one transaction.

## Adding a broker
Add `adapters/<name>`, add its value to the config `broker` enum and its settings table, and follow the architecture skill. Nothing in core, engine, store or the DB should change.

## Tests
`acceptance/step6/broker_boundary_test.go` runs the lifecycle against a fake broker and `none`: ambiguous reply replay, cancel while waiting, capacity loss.
