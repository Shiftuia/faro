# 0009 Migrations freeze at the first real deployment

## Context
Faro has no deployed database yet, and step 7 changed `0001_init.sql`. A database created by an earlier build would have started with a different schema and been "recovered" against it.

## Decision
Until the first real deployment (Ф5) only fresh databases are supported and `db/migrations/0001_init.sql` may change. `store.MigrateUp` creates the schema only in an empty database and stamps SQLite `user_version` with a fingerprint of the embedded migrations' names and bytes; startup refuses a database whose fingerprint is missing or different, before any recovery write. After the first deployment every schema change is a new numbered migration.

## Consequences
Any edit to a migration file, comments included, changes the fingerprint and refuses older databases; edit `0001_init.sql` only together with a real schema change.

## Status
Active
