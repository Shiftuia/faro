# 0006 Submit intent in SQLite, reconciled without a bound

## Context
A design with a bounded `failed(unreconciled)` start, ownership transfer between a leases coordinator and the worker, `observation_kind` and terminal-run file scans created orphaned grants and extra contracts. hostres already offers same-session replay of a request id and a lookup by request after the session ends (kept 180 days).

## Decision
The adapter commits the normalized submit intent in `broker_ref` through the journal before sending. Replay within the same session, look up by request after it ends, and resubmit in a newer session only after a confirmed 404 in the current history. Reconcile ambiguity with capped backoff and no retry or time bound. Keep the old credentials while an intent or unsettled lease needs them.

## Consequences
An outage stalls runs with `broker_unavailable` and raises `broker_unreachable`. A stop interrupts an in-flight start and resolves the intent before settling the run.

## Status
Active
