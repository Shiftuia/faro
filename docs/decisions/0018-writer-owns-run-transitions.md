# 0018 The writer owns run transitions; a daemon start is crash-only

## Context
Two review rounds left one class open: stop, start and recovery reports raced (K-24, K-25, K-27, K-29). Capacity was released on a claimed stop, a rejected report counted as a replay, and recovery attached to a dead daemon's units.

## Decision
- The writer transaction alone commits run transitions, on the facts it reads. From a stop's commit only the stop completes the run. A report the facts no longer allow writes nothing; a superseded attempt is `stale_attempt`; only an applied report proves a transition.
- `stage_run.unit_quiesced` records that a unit is quiet for good. A `stopping` run's capacity is released only after it, and the run ends only after it too, once it neither holds nor awaits capacity.
- A run that ends before its `started` is recorded commits both in one transaction (`SubmitCompletion`).
- A reported result unfit for its stage counts for nothing when a stop or a restart can decide: `stopped`, `capacity_lost` or `lost`.
- Daemon start is crash-only: count a complete valid result found before the first stop, including a result written while Faro was down. Collect normally beside an inactive unit. Otherwise drain, record quiescence, use the result found before the stop or end `lost` with `daemon_restart`, and release capacity. No attach, no resubmission under the same name, no recovery pair. A committed stop keeps its own outcome. Old files stay; the retry has a fresh workspace.
- Only the stop of a unit this daemon submitted lists jobs. Every other drain, a stop first claimed after a restart included, uses `StopUnit` and `GetUnit` alone.
- Planned restarts drain first: admit nothing, wait for running runs, restart (tooling in step 13).
- Payload admission (the wrapper asks the daemon for one-shot entry) is proposed, not built (Pareto): it is a new authenticated channel. A unit activating after cancel runs until the stop drains it.
- The worker uses the `Launcher` port. The worker never requests, observes or releases capacity; `closed.json` shuts a run dir before its stop or collection; a refusal of a reservation still observed held waits 30 s; the host ports have fakes.

## Consequences
A restart that drains without a valid result discards live work and uncollected failures and costs a ladder attempt. A cancelled run stays charged while its unit runs or is unknown, and `stopping` while the broker cannot answer. The real `StopUnit` must replace a queued start (step 10). `Handle` stays product dead code.

## Status
Active
