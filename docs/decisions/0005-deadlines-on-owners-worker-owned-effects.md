# 0005 Deadlines live on their owners; the worker owns run effects

## Context
A separate timer table duplicated durable deadlines and invited cancellation races, and daemon-owned pipes and watchdogs tied payloads to the daemon's survival.

## Decision
Deadlines live on `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after` and `outbox.not_before`. The engine owns capacity through the broker port. The worker owns watchdogs, raw streams and the transcript pointer, and after a restart collects or drains under ADR 0018.

## Why not the alternative
A central timer ledger and daemon-owned supervision duplicate authority: two records of one deadline can disagree, and a daemon crash would kill or orphan the work it supervises.
