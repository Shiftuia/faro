# 0005 Deadlines on their owners; the worker owns leases and watchdogs

## Context
A `timers` table duplicated deadlines already stored on their rows and created cancellation hazards. Storing release receipts raced against terminal lease views. Lease commands emitted by the core broke long hostres waits and future per-host brokers. Daemon-owned stdout pipes or engine watchdogs killed agents on a Faro restart; copying transcripts doubled storage, and per-run CLI homes broke resume.

## Decision
Deadlines live on `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after` and `outbox.not_before`; there is no timer table. The stored lease state is only the view projection ordered by `(history_gen, rev)`; receipts are acted on, never stored, and hostres events only trigger a `GET`. `Worker.Prepare` acquires the lease and reports it in `stage_run.started`; the core emits no lease commands. Watchdogs run inside the unit (`faro worker exec`), the run dir keeps raw streams, and the run records a pointer to the CLI's own transcript.

## Consequences
A missed wake-up only delays a level-triggered decision. A Faro restart never stops an agent. Stop causes are only `cancel` and `lease_lost`.

## Status
Active
