# 0005 Deadlines live on their owners

## Context
A separate timers table duplicated durable deadlines and invited cancellation races. Daemon-owned stdout pipes and watchdogs tied payloads to Faro restarts. Copying transcripts doubled storage, and per-run CLI homes broke resume.

## Decision
Deadlines live on `gates.deadline`, `switches.expires_at`, `stage_runs.retry_after` and `outbox.not_before`. The engine owns capacity through the broker port. The worker owns watchdogs, raw streams and the transcript pointer. After restart the worker collects or drains under ADR 0018.

## Consequences
A missed wake-up delays a level-triggered decision. The watchdogs and raw streams survive loss of the daemon.

## Status
Active
