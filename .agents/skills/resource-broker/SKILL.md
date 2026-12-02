---
name: resource-broker
description: Use when changing or debugging the broker port, the none broker or a fake one, the engine's capacity pass or broker journal, capacity observations and the settle rule, broker history resets as the engine applies them, the opaque broker reference, the broker alerts or the broker columns.
---
# Resource broker port

The rules are in `docs/SPEC.md` ("Resource broker (port)", INV-18 to INV-22) and ADR 0001, ADR 0008 and ADR 0030. This skill is the working map.

## Shape
| File | Holds |
|---|---|
| `broker/broker.go` | the port: `Request`, `Observe`, `Release`, the observation types, `ErrUnavailable`, `ErrRefused`; `Launcher` and `Launch`, the worker's only use of a broker |
| `broker/journal.go` | `Journal`: what an adapter reads and writes durably, implemented by the engine |
| `broker/none.go` | the in-process brokers `NewNone` and `NewFake` (every request held at once, released in memory) and `Local`, which picks one by the config selector |
| `engine/capacity.go` | `ReconcileCapacity`, the pending request, recording an answer or a refusal, holding a start report to the run's reference |
| `engine/journal.go` | the journal writes, event import, the history reset |
| `core/task/ended.go` | `applyCapacityObserved`: which observation is kept and when it stops a run |

`engine.New` wires `broker.Local(cfg.Broker)`: `none` or `fake`, nothing for a broker outside the process. The composition root wires such an adapter with `engine.NewWithBroker`. `Engine.Run` repeats the pass in its own goroutine whenever a broker is wired, every second (the first after one, which gives a recovered start's dispatch a head start and guarantees no order) and at once when capacity may be given back; without one `ReconcileCapacity` fails. `core/queue` derives `broker_unavailable` (request unanswered) and `broker_waiting` (starting, reservation waiting) from the stored columns. Changing brokers requires a drain with every reservation settled (X-28).

## Two ways to drive a broker
- The pass: `ReconcileCapacity` calls the port for every run that needs capacity or still holds some. The fake and `none` are driven this way.
- A following adapter: it long-polls and subscribes on its own and writes through the journal. The hostres manager does this and also implements the port.

## Rules that are easy to break
- The pass releases a run that is over, or a `stopping` one whose `stage_run.unit_quiesced` is committed (`broker.Run.Quiesced`). A claimed stop alone only observes, so capacity stays charged while the unit may run.
- The pass makes a first request only for a run that accepts capacity, has not started and whose `start_job` was claimed. It commits `broker_pending` first; a pending request is repeated under the same `(run, request id)` after any error and after a restart, even once the run no longer wants it. When the run can no longer carry the answer, the reservation is released and the mark cleared, but only once the run is over or its stop's unit is recorded quiet; until then the request stays pending (`errUnitMayRun`). An `ended`, settled answer without a reference means nothing was ever held: only the mark is cleared.
- An answer is applied only if the stored reference is still the one asked about and the version is higher. The input is `stage_run.capacity_observed`; the pass keys it `capacity:<generation>:<run>:<version>`, a following adapter keys its own observations.
- A reference is a JSON object. The strict decoder (`contract/decode/refs.go`) and `stage_runs.broker_ref` keep the adapter's bytes, which the port hands back; event payloads and API replies may respell them. Never parse it, log its members or derive anything from it outside its adapter.
- An observation may carry a rewritten reference; the engine then rebinds the run to it. A `stage_run.started` is matched as a JSON value against the current reference and the references of adopted observations (strictly rising `(generation, version)`, so an ignored stale one never counts) and resolves to the current one. While the run has a reference, observed or only bound, any other value, null included, is `invalid_transition`.
- `ErrRefused` ends an unstarted `starting` run `failed(spawn_error)` with one signature, so repeats trip the breaker; the reference stays and `broker_settled` stops further passes. A run with an accepted observation ignores it.
- `core/task` accepts a first observation only while the start is unresolved (`started_at` null, `starting` or `stopping`). A `lost` one whose reason is not `released` stops a starting or running run as `capacity_lost`, which retries like `lost`. A terminal run keeps a settled observation.
- Every journal write compares what the caller observed inside one `BEGIN IMMEDIATE` transaction. `ConfirmCapacity` and `HoldOpenBrokerRuns` run a callback inside it, so the callback must be short and must not call the engine.
- History reset: one transaction raises the generation, settles every open run with what the adapter says is left of it, ends a still-starting run that never had an observation as `capacity_lost` (a signature per loss, so the breaker does not fire) and raises `broker_history_reset`.

## Alerts and columns
- `broker_unreachable` and `broker_contract` have the stage-run id as subject, `broker_history_reset` `<host_id>:<generation>`; `broker_session_lost` is declared and nothing raises it. Nothing clears `broker_contract` or `broker_history_reset` automatically yet.
- `stage_runs.broker_*` and `broker_cursor`: owners in the column ownership table of the store-and-migrations skill. `rescan_needed` and its queries stay because `acceptance/h2` pins them; the reset sets and clears it in one transaction.

## Adding a broker
Add `adapters/<name>`, add its value to the config `broker` enum and its settings table, and follow the architecture skill. Nothing in core, engine, store or the DB should change.

## Tests
`acceptance/step6/broker_boundary_test.go` runs the lifecycle against the independent fake of `acceptance/internal/brokertest` and `none` (ambiguous reply replay, cancel while waiting, capacity loss); `configured_broker_test.go` runs it through config load, `engine.New` and `Run`; `broker_reference_test.go` pins start report fencing; `acceptance/step7/broker_port_test.go` runs one lifecycle over hostres, the fake and `none`.
