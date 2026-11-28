# Ф3 step 5 (`0005-store-config-roles`), part a: acceptance tests (Codex, test author)

Read first:
- `AGENTS.md`;
- `docs/INVARIANTS.md`;
- `docs/status.md` Next item 2, which defines the step-5 scope;
- `docs/SPEC.md`: the store, config and roles FRs;
- `docs/ARCHITECTURE.md`: the store, config and roles sections;
- the step-5 cases in `docs/SPEC.md` or the acceptance scenarios;
- `specs/0004-core-queue-ops.md`, which shows the format;
- D-113 and D-122.

Scope: change only `acceptance/step5/`.
- Pin every step-5 behaviour that status Next item 2 and the SPEC assign. This includes:
  - goose migrations up and down;
  - sqlc-bound queries;
  - `store.ReadTx` snapshot semantics;
  - `store.CanonicalTS` as the sole timestamp parameter codec for every timestamp-comparing query;
  - the fixed `OpenGateDeadlines` projection, with `Kind` and `OpenedSeq`;
  - config loading that fails closed on unknown keys;
  - the startup referential-integrity check that names conflicting tasks, including the disabled-pin refusal (D-123);
  - roles.
- **D-113 boundaries.** Step 5 owns the store, so for every read/apply boundary here, test it with real SQLite transactions, not with pure functions. The step-6 transaction probes listed in `acceptance/step4/README.md` stay in step 6 unless they fall naturally into the store.
- Expect the simplest implementation (D-122), and do not over-specify internal names. Put the stub API in `acceptance/step5/README.md`.
- Run `go clean -testcache` and `make check`. List the tests that fail against HEAD.
- `git commit` will fail in your sandbox. Leave the changes uncommitted, and end with the test list and the stub API.
