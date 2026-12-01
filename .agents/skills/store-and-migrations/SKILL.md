---
name: store-and-migrations
description: Use when changing the SQLite schema, a migration, a query or the sqlc bindings, the store package, timestamp or cost storage, startup integrity checks, or the schema fingerprint that refuses databases from another build.
---
# Store, migrations and the schema fingerprint

The rules are in `docs/SPEC.md` ("SQLite store and ownership", INV-7, INV-8, INV-10, INV-23) and ADR 0009.

## Files
- `db/migrations/0001_init.sql`: the only migration of Ф3 (10 `STRICT` tables). `db/` embeds it.
- `db/queries/queue.sql`, `db/queries/read_api.sql`, `db/queries/write.sql`: named sqlc queries. `sqlc.yaml` generates `store/internal/sqlcgen`.
- `store/migrate.go` (`MigrateUp`, `MigrateDown`, fingerprint), `store/startup.go` (`CheckStartup`), `store/tx.go` (`WriteTx`, `ReadTx`), `store/timestamp.go` (`CanonicalTS`), `store/queries.go` and `store/writes.go` (wrappers that canonicalise every timestamp parameter).

## The fingerprint (ADR 0009)
- `MigrateUp` on an empty database runs goose and then stamps `PRAGMA user_version` with a hash of every embedded migration's name and bytes. On a non-empty database it only checks the stamp. Goose may run or stamp only when the ledger is absent or holds exactly one applied version-0 row; any other ledger is refused (K-78). Before opening, every non-empty database is classified on a private copy (main file plus WAL), so recovery and sidecars never touch the original (K-79; K-80, K-84, K-85 open). `CheckStartup` checks it again inside the startup snapshot, before any recovery write.
- Consequence: **any byte change to a migration file, comments included, refuses every database created before it.** Until Ф5 that is allowed (only fresh databases are supported), but do not touch `0001_init.sql` for cosmetic reasons. Its comments still cite retired document sections; leave them until the next real schema change (K-12 in `docs/status.md`).
- After the first deployment: freeze `0001` and add numbered forward migrations.

## Changing the schema
- Contracts first (`contracts/`), then DDL, then queries, then logic, in one step that owns them (ADR 0013).
- Every enum column has `CHECK (col IN (...))` with an `-- enum: <schema def>` marker; tests compare it with the contract enum. No `LIKE`, `GLOB` or regex (INV-2).
- Timestamp columns use the 30-character check; cost columns stay `TEXT`.
- `*_event_id` foreign keys are `DEFERRABLE INITIALLY DEFERRED` to `events.id`.
- `OpenLeases` and the partial index `stage_runs_open_lease` must keep the same predicate.

## Changing a query
- Edit `db/queries/*.sql`, then run `sqlc generate` (sqlc v1.31.1, `sqlc.yaml`). Keep query comments ASCII-only in `queue.sql`, qualify columns where sqlc would otherwise mis-infer, and cast where it would emit `interface{}`. sqlc copies each `-- ` comment line into the generated Go as `// `, so the comment rules of `AGENTS.md` apply to query comments too. Never edit `store/internal/sqlcgen` by hand: if sqlc cannot run in your environment, stop and report it in the step result's `questions`.
- Add a `store` wrapper for every new query; every timestamp parameter goes through `CanonicalTS` (a test follows the calls). Keep the generated handle private.
- A timestamp-comparing query is one of the nine named in the spec; adding one means adding it to the codec tests.

## Startup integrity
`CheckStartup` refuses, naming every conflicting task and active run: another schema, unconfigured roles or repos, specs without `repos`, unresolvable pinned execute roles, active execute runs with a missing or incompatible role, missing or disabled pinned accounts, non-waiting execute runs without an account, corrupt backoff retries.

## Tests
`acceptance/step5/` (goose round trip, bindings, `ReadTx` snapshot, timestamp codec, startup checks), `acceptance/h2/` (SQL shapes and indexes), `acceptance/step1/ddl_test.go` (DDL markers, queries compile), `acceptance/step7/` (fingerprint at goose version 1, the `pre-7e` fixture under `acceptance/step7/testdata/pre-7e`).
