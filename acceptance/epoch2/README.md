# Schema epoch 2 acceptance

## Assumed API

- `store.Migrate(ctx, db *sql.DB, set fs.FS, backupDir string) error` applies
  the pending forward migrations of `set` (files `NNNN_<name>.sql`, Up only,
  in name order). `store.MigrateUp(ctx, db)` is `Migrate` of
  `db.Migrations()` with no backup directory. `store.OpenWriter` refuses a
  file without the epoch-2 mark before it changes anything.
- An epoch-2 database has `PRAGMA application_id = 0x4641524F` and
  `PRAGMA user_version` = the fingerprint of the applied prefix.
- Reference tables `ref_event_kinds`, `ref_alert_kinds`, `ref_stage_kinds`,
  `ref_failure_classes`, `ref_clis`, `ref_efforts`, `ref_outcome_codes`
  (`value, origin, added_seq`), `result_schemas`
  (`id, sha256, schema_json, origin, added_seq`) and `result_routing_keys`
  (`schema_id, key`). `origin` is free text.
- `engine.(*Engine).ApplyConfig` registers the vocabulary in the
  `config.applied` transaction and lists what it registered in the payload's
  `vocabulary`.
- `testdata/epoch1.db.gz` is an empty epoch-1 database, recorded at 52b0ed0 by
  a throwaway program that calls `store.OpenWriter` then `store.MigrateUp` on
  a missing file and closes it (WAL mode, no sidecars), gzip level 9.

## Acceptance

- A fresh file is epoch 2 with every reference table and no ledger.
- A test-only migration runs once, after one restore-checked copy in the
  backup directory; a restart copies and changes nothing.
- A migration failing after its first statement leaves the previous schema
  and fingerprint; the next start resumes there.
- An edited applied migration, a newer database, an epoch-1 file and a
  foreign file are refused, byte-identical; the epoch-1 refusal names the
  runbook.
- A database migrated by release v0.53.0's migrations (0001 to
  `0009_pass_indexes.sql`) is upgraded by the build, `stranded_since`
  included, to the same schema and fingerprint as a fresh file.
- The first start registers the build vocabulary, the configured CLIs and
  the declared outcomes; only a new value records another `config.applied`.
- A result schema id with other bytes refuses the start.
- The schema refuses an unregistered value in every open column.

Run `go test -short ./acceptance/epoch2`. Before the code lands the package
does not build: `store.Migrate` is missing.
