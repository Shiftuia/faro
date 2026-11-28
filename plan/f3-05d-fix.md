# Ф3 step 5d: close review 0024. Round 2 of 2 (D-122); after this, merge or Dima.

Input: `docs/archive/reviews/0024-f3-05-review.md`. Use the simplest fix it gives for each finding. Read `AGENTS.md` first.

## Part 1: test author (Codex). Change only `acceptance/step5/`.
Pin each finding with one failing case:
1. `MigrateDown` on a populated database, with a `start_job` outbox row that references a task and a run.
2. Raw access to sqlc must not be reachable from the `store` API: neither `Queries.NextDeadline` nor `WithTx(...)` may bypass `CanonicalTS`.
3. A missing effective role, where `research.execute` names a bridge role that has been renamed.
4. A delivery retry in backoff after a transient delivery failure must pass startup.
5. An instruction symlink and a `null` instructions element are both rejected.
6. Two clients sharing one `token_sha256` are rejected.
7. Exotic: a claim made earlier than `not_before` affects 0 rows.
8. Exotic: `spec_json` of `{}` or `{"repos":null}` is rejected at startup, while `[]` stays valid.

`git commit` will fail in your sandbox. Leave the changes uncommitted.

## Part 2: implementer (Claude Sonnet). Do not edit `acceptance/`.
- Fix findings 1–8 as the review says. In particular:
  - reorder the down migration;
  - make the sqlc `Queries` a private field instead of embedding it, and expose only canonical wrappers;
  - validate the reverse role reference;
  - project `kind` and apply account rules to execute runs only;
  - reject non-regular instruction blobs and `null` elements;
  - reject duplicate token digests;
  - add `not_before <= now` to the claim;
  - require `repos` to be a present array.
- Give the optional filters (`ListTasks.State`, `ListTasks.BeforeSeq`, `EventsSince.TaskID`) nullable types instead of `interface{}`.
- Scope the `errcheck` exclusion for `(*sql.Rows).Close` to the generated package only. Do not use regex.
- Environment: use `TMPDIR=/home/shiftuia/.hermes/cache/scratch` and `GOFLAGS=-count=1`. Never open `~/dev/services/_secrets` or any `.env` file.
- Run `go clean -testcache`, then `make check` three times. Commit and push `f3-step5`.
