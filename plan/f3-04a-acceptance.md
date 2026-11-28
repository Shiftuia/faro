# Ф3 step 4 (`0004-core-queue-ops`), part a: acceptance tests (Codex, test author)

## Read first
- `AGENTS.md`;
- `docs/status.md` Next item 3, which defines the step-4 scope;
- `docs/acceptance-scenarios.md`: every case tagged for step 4, plus R-11;
- `docs/adr/0006-f3-hardening-and-ownership.md` §1.1 (scheduling, intake, the single evaluator, `account_disabled`) and §1.4 (R-11 at the `core/ops` boundary);
- `docs/PROJECT_SPEC.md` FR-23 (`agent_slots` drain-down) and the queue/scheduling FRs;
- D-107, D-113, D-122.

## Scope (tests only, changes only in `acceptance/step4/`)
- **`core/queue.Evaluate`:** a pure function from snapshot to next decision plus waits. Pin determinism, so that the same snapshot always gives the same output. Pin that scheduling and the read-side waits come from the same evaluator, so they never disagree. Cover:
  - FIFO and priority as specified;
  - per-account and per-repo limits;
  - the `agent_slots` drain-down when the limit is lowered below current use (FR-23);
  - a pinned retry on a disabled account, which gives the `account_disabled` wait;
  - the `reject_if_paused` intake.
- **`core/ops`:**
  - the unconditional reschedule of scheduled maintenance;
  - the NUL and control-character text checks;
  - R-11: stale input is rejected when an operator write lands between proposal and application.
- **Boundary rule (D-113).** For each read/apply boundary that step 4 introduces, write one test showing that a concurrent write between read and apply cannot produce a wrong decision.
- Tag each test with its case id. Do not depend on doc file paths: a docs restructure is running in parallel and will move ADRs into `docs/archive/`.
- Build helpers only from public package APIs, and add a stub API in `acceptance/step4/README.md` that lists the functions the implementer must provide.
- Run `go clean -testcache` and `make check`. List the tests that fail against HEAD, which is expected.
- `git commit` will fail in your sandbox. Leave the changes uncommitted, and end with the list of tests and the stub API.
