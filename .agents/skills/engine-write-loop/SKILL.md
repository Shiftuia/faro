---
name: engine-write-loop
description: Use when changing or debugging the engine, its single-transaction write loop, scheduling and wake-ups, internal inputs and Submit, startup and requeue, dispatch and command claims, the write API handlers, intake replay, or derived ids.
---
# Engine single-transaction loop

The rules are in `docs/SPEC.md` ("Write path and scheduler", INV-9, INV-11, INV-16, INV-17, INV-18) and ADR 0001.

## Shape
- `engine.New(db, cfg, agentSkillsCommit, now, afterRead)` builds the only writer. `afterRead` is a test observer called at the production read/apply boundary: after every evaluation (the idle one included), and for intake and command results after the deciding facts are read and before they are applied. Production passes nil.
- `store.WriteTx` (`store/tx.go`) runs one `BEGIN IMMEDIATE` on one connection. The engine serializes its own write transactions, so they never meet `SQLITE_BUSY`; another process's writer can.
- Entry points: `Startup` (after the lock), `Schedule` (drain decisions to a fixed point), `Run` (schedule and sleep until `NextDeadline`, woken by any commit), `Submit` (internal inputs), `ClaimCommandAttempt`, the write API (`CreateTask`, `CancelTask`, `AnswerGate`, `SetSwitch`), the alert writes, the broker journal (`engine/journal.go`) and the capacity pass (`engine/capacity.go`; see the resource-broker skill).
- Load and save: `engine/load.go` builds the task aggregate and the queue snapshot from the same loader; `engine/save.go` writes state rows; `engine/apply.go` runs an aggregate and returns its derived-id cursor; `engine/derived_ids.go` is the production id source.

## Order inside one input (do not reorder)
1. Validate syntax and schema (`422`, no key consumed) outside the transaction.
2. In the transaction: `EventByIdempotencyKey(actor_kind, actor_id, key)`; a replay or conflict is decided here, before any admission rule.
3. Fresh intake: aliases, declaration rules, roles, `reject_if_paused`; a failure returns without writing. A fresh domain rejection still commits the input and its `event.rejected`.
4. Append the input, `Apply`, save rows, append derived events, insert outbox rows from `Apply` and `notify.For` (one derived-id cursor for both), commit.

## Scheduler
- One decision per transaction: sample `now` inside it, read the snapshot, `queue.Evaluate`, apply through the owning aggregate (`core/task` or `core/ops`), commit. Repeat until nothing is decided; then `NextDeadline(now)` in the idle transaction.
- A decision its aggregate rejects rolls back and returns an error from `Schedule` and `Run`; never retry it in a loop.
- Never carry a time sample, a snapshot or a decision into another transaction (ADR 0001).

## Internal inputs (`Submit`)
- Accepts `stage_run.started`, `stage_run.unit_quiesced`, `stage_run.ended`, `command.finished`; `SubmitCompletion` applies an end and the start it owes (same command attempt) in one transaction, both or neither: a rejected start leaves only its rejection, and a rejected end is an error that writes nothing, so the attempt can still end the run another way. Capacity observations arrive through the capacity pass or the broker journal, and an escalation submits its child in the report's transaction (`engine/escalate.go`).
- Run reports are decided in `engine/transitions.go` on facts read in the same transaction. Refused with an error and no record (the reporter looks again): a `start_job` report of a `stopping` run, a stop's end before `stage_run.unit_quiesced`, while capacity is held or awaited (an unanswered request included) or that misses a capacity loss, a restarted start's end other than a success before `stage_run.unit_quiesced`, a start naming no reference of a run that has one, and outside a stop any start while the request is pending with no reference bound. `classify` replaces a result unfit for its stage when a stop or a restart decides. A repeat of a rejected run report is an error: only an applied one proves its transition.
- A report must match its outbox command and the current claimed attempt; an older attempt is recorded as `event.rejected(stale_attempt)`; any other mismatch is an error that writes nothing.
- Check original strings for UTF-8 before the first marshal (`engine/text.go`): a bad result body is emptied so the run ends `invalid_output`; bad text elsewhere is `schema_invalid`.
- Unknown kinds append only `event.rejected {rejected_kind, schema_invalid}`.

## Startup and dispatch
- `Startup`: `store.CheckStartup` in one `store.ReadTx` (refusals name every conflicting task and run), then one transaction of `RequeueDispatchedCommands`.
- `dispatch.Once` selects due `pending` rows and calls the writer's claim with the seen attempt; only a claim that affected one row hands the command to its adapter. `dispatch.Runner.Send` executes job commands on the caller's goroutine and cancels a run's in-flight `start_job` context when its `stop_job` is sent. `Runner.Serve` loops over the due `start_job` and `stop_job` rows, each send on its own goroutine; maintenance and notification rows stay `pending`.

## Known gaps
Nothing creates the first scheduled maintenance command (Known defects in `docs/status.md`). `Engine.ApplyConfig` writes `config.applied` and the `work_types` rows in one transaction and writes nothing when the newest one records the same config, skills commit and declarations. `cmd/faro` calls it after `Startup`, before it binds a listener (ADR 0024): the declarations are pinned at intake (FR-12), the role manifests are validated at load (FR-19), and `config.applied` is an input appended in one transaction (FR-70), after the startup checks and before any task is claimed. On Linux with broker `hostres`, `faro serve` runs the scheduler, the capacity pass and dispatch over the host ports; with broker `none` or on another platform it serves the write and read handlers and schedules nothing.

## Tests
`acceptance/step6/` (writer transactions in both commit orders, wake-up under `testing/synctest`, write API replay matrix), `acceptance/step4/` (pure evaluator), `engine/*_test.go`. See the acceptance-tests skill for the pinned probes.

## Read API
- Every read is one `store.ReadTx` on a query-only pool: `engine.TaskDetailWith`, `StageRunRead`, `TaskList`, `Queue`, `Events`, `Insight` and `Health`. `api.NewReadHandlerWith(db, cfg, ReadDeps{Now, Host, BrokerSample})` serves seven GET route patterns, with three insight names on one pattern. `NewReadHandler` uses default deps, so without host facts `/v1/health` returns `internal`.
- Query strings fail closed as `422 schema_invalid`: a malformed pair (parse `RawQuery`; `URL.Query` drops it), unknown or repeated parameter, bad bound, unknown state, a task filter that is no UUIDv7. An unknown insight name or run id is `404 not_found`. `/v1/health` checks no credential.
- Waits come from `queue.Evaluate`. The adapter's live sample (`BrokerSample`) is attached to a `broker_waiting` wait only when it names the run and its reference is one whole JSON value equal to that of the run's current observation; the stored `broker_waited_ms` is never a sample, and the time insight sums it from settled observations only.
- Cost sums use `engine/decimal.go`, which `Engine.StageRun` (the worker's read) shares: the exponent's value is bounded before any digit is expanded (X-18), the sum is exact, and only the final value must fit 32 characters, else `internal`. `TaskTotals` repeats a run per invocation, so running seconds are read once per run from the run records.
- A read answer is at most `decode.MaxReadAnswerBytes` (ADR 0021): an events page ends early to fit, any other oversized answer is `internal`.
- Insight percentiles are nearest rank (the ceil(p*n)-th smallest). Health is red for a failed schema check or an unreachable or incompatible broker, yellow for any open alert, green otherwise; `broker_warnings_24h` never colours it.
- The `cli` package is the client: reads (`task list|show`, `stage-run show`, `queue`, `events`, `insights`, `health`) are one GET, no redirect followed, the answer decoded by `decode.DecodeReadAnswer`; `task submit` and `task create` post a spec and `gate answer` answers a gate. One command table in `cmd/faro` drives dispatch and help. Reads go to `FARO_URL` with `FARO_TOKEN` when set, else to the configured Unix socket; the writes always use the Unix socket (FR-2). The daemon serves the live read endpoints and the write API on that socket and the optional loopback TCP listener.
