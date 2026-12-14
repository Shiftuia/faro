# Broker boundary acceptance

## Assumed API

- Package `github.com/Shiftuia/faro/broker` defines `Broker` with
  `Request(context.Context, Request) (Observation, error)`,
  `Observe(context.Context, contract.UUID, contract.BrokerRef) (Observation, error)`
  and `Release` with the same signature as `Observe`. `Request` has UUID
  fields `RunID` and `RequestID` (the start command ID), and `Profile contract.ResourceClass`.
  `ErrUnavailable` marks a retryable exchange. `NewNone() Broker` holds immediately.
- `broker.Observation`, `Status` and `Reason` alias the corresponding
  `contract.BrokerObservation`, `BrokerStatus` and `BrokerReason` types.
  The observation has `Ref contract.BrokerRef` (opaque JSON bytes),
  `Status` (waiting, held, lost, ended), optional `Reason *BrokerReason`,
  `Version int`, `Settled bool`, `WaitedMs *int` and `Usage *BrokerUsage`
  (`CPUMs int`). A lost observation may settle later.
- `engine.NewWithBroker(db, cfg, sha, now, afterRead, broker)` extends the
  existing constructor. `(*engine.Engine).ReconcileCapacity(ctx) error` runs
  a synchronous request, observe and release pass for admitted, claimed or
  settling work. The ordinary scheduler, dispatch and report APIs still apply.
- In config, top-level `broker` selects hostres or none. Tests inject a fake
  using the same constructor. Hostres settings stay in `hostres` and none can
  omit them. `gates.allowed_actors` maps decision and failure to human actor
  IDs. Open gates persist the list in `allowed_actors_json` and publish it in
  their opening event. Routing fixtures use the neutral CLI key subscription.
- A start job carries `resource_profile`. A worker start carries nullable
  `broker_ref`. The stage-run view has `BrokerRef` and `Capacity`.
  `stage_run.capacity_observed` carries `generation` and `capacity`.
  Capacity columns on stage runs use the `broker_` prefix. The cursor table
  is `broker_cursor`. Loss uses `capacity_lost` in stop and failure kinds.
- The hostres transport tests use `github.com/Shiftuia/faro/adapters/hostres`,
  the existing manager surface, and `hostres.StateFor(*engine.Engine) hostres.State`.
  Hostres wire views, session and request IDs are private to its opaque blob.
- `api.NewReadHandler(db, cfg)` serves task detail. Its task record exposes
  `rerun_of_task_id`, which an explicit rerun supplies in ordinary task intake.

## Acceptance and expected red tests

- AC-1. The architecture matrix checks the package graph. Its intentionally
  invalid module fixture passes by producing the expected violations.
- AC-2. Vocabulary checks cover Faro Go source, SQL, schemas and decoded
  alert and event kinds.
- AC-3. The Step 6 lifecycle runs with the independent fake and none. The
  fake drives ambiguous reply replay, waiting cancellation and capacity loss.
- AC-4. Real decision and failure gates enforce their configured actors.
- AC-5. A rerun links its earlier task through task detail.
- `faro serve` constructs each notifier (`discord.New`, `webhook.New`) once, before it registers the
  vocabulary, in the function that registers it or through one helper
  called only there (`TestServeBuildsItsNotifierOnceBeforeRegistering`).

Run `go test -short ./acceptance/... ./tools/archcheck`. At the prior revision,
architecture and vocabulary fail on existing dependencies and terms. Step 1
and Step 4 also fail on the old contracts, pin and actor names. H2 and Steps
3 and 5 need the new contracts and query bindings. Steps 6 and 7 need the
broker, read handler and adapter. Kfix needs the hostres v0.7.0 exports.

`outcome_vocabulary_test.go`: no string literal of `core/graph`, the worker or `harvest` equals a shipped execute outcome but `done` and `blocked`.

`fake_executable_test.go`: test code writes every fake executable with `internal/fakebin.Write(path, content, perm) error` only: exact content and perm whatever the umask, an
existing file replaced, nothing else left beside it, and no "text file busy" while goroutines fork (renaming a temp file into place is not enough).
