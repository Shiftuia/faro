# 0028 Upgrades without compatibility code

## Context
A new Faro version can change a work-type declaration, the database schema or the hostres contract while tasks exist. The owner (Dima, 2026-12-01) wants no resources spent migrating work that will not be needed again and no backward-compatible code paths. Finished tasks are kept only for statistics and periodic retrospectives; their results live in the vault and in pull requests, not only in Faro's database.

## Decision
- **Running tasks.** Nothing is upgraded under a running run. Every deploy is: `drain` (no new runs), wait for running runs to end within a timeout, stop, install, start. A run that misses the timeout ends as interrupted and can be started again. No code lets a new version continue an old version's run.
- **Created, not started.** A binary supports only its current work-type versions. At startup, a task pinned to a version that no longer exists and has no running run is closed as `superseded`. `faro task resubmit <id>` creates the same task, same input, on the current version. No old-version code paths are kept.
- **Finished tasks (archive).** Read-only data. Their meaning is never migrated; readers show an unknown shape as raw JSON.
- **Schema after the first real deployment** (ends ADR 0009's fresh-database period):
  - an additive change (new column, table or index) is one forward SQL migration, no down migration;
  - a breaking change needs the owner's explicit approval each time, with the reason stated. Two ways, both without compatibility code in Go: a breaking migration, or an epoch reset (drain, keep the old database file beside the new one as a read-only archive, start with a fresh database; the queue is restored with `resubmit`).
- **hostres contract.** Minor versions are compatible by definition. A major version is rolled out as: drain Faro, upgrade both, start.

## Consequences
Deploy tooling (step 13) owns drain, the timeout, the `superseded` close and `resubmit`. A retired work-type version costs one resubmit per queued task, never a code branch.

## Status
Active
