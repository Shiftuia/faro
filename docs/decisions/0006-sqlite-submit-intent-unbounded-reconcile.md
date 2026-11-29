# 0006 Submit intent in SQLite, reconciled without a bound

## Context
A design with a bounded `failed(unreconciled)` start, ownership transfer between a leases coordinator and the worker, `observation_kind` and terminal-run file scans created orphaned grants and extra contracts. hostres already offers same-session replay of a request id and a lookup by request after the session ends (kept 180 days).

## Decision
`(hostres_session_id, hostres_request_id)` is committed on the stage run before the first submit. One function, `reconcileIntent`, resolves every lost or ambiguous reply on start, stop and restart: replay in the current session, look up by request once it has ended, and never reuse the request id in a newer session without a confirmed `404` in the current history. It loops with capped backoff and no retry or time bound, holding the run in `starting` or `stopping` with `hostres_unavailable` and an alert. Session references live until each intent and open lease resolves. `OpenLeases` excludes `unknown` views instead of tracking an observation kind; disabled pinned accounts are refused at startup.

## Consequences
An outage stalls runs loudly instead of failing them. Waiting for a whole `start_job` goroutine on `stop_job` was rejected: a stop interrupts the start at once.

## Status
Active
