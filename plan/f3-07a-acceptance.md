# Ф3 step 7 (`0007-leases`), part a: acceptance tests (Codex, test author)

Read first:
- `AGENTS.md` and `docs/INVARIANTS.md`;
- `docs/status.md`, Next items 1–2;
- the `0007` row of the step table and the lease/session sections of `docs/ARCHITECTURE.md`;
- the lease/session sections of `docs/SPEC.md`;
- `acceptance/step6/README.md`;
- D-113 and D-122.

Scope: change only `acceptance/step7/`. The existing step-6 regression is part of this scope too.
- **Step-6 leftover (Next item 1).** Pin the typed `*contract.EventPayloadStageRunEndedResult` wrapper with invalid UTF-8. The result must be `invalid_output`, linked to the run, and usage must be kept.
- **Step 7 behaviour.** Pin:
  - `sessions_file`;
  - the unbounded `reconcileIntent`;
  - the watcher;
  - the crash-final reset;
  - SSE;
  - cases `L-8` and `R-9`.
- **D-113.** For every boundary where lease state is read and then applied, put a concurrent change between the read and the apply, using real SQLite transactions or the real file.
- Use fake hostres and fake clocks. Do not touch the real host.
- Expect the simplest implementation (D-122), and do not over-specify internal names. Put the stub API in `acceptance/step7/README.md`.
- Run `go clean -testcache` and `make check`, and list the tests that fail against HEAD.
- `git commit` will fail in your sandbox. Leave the changes uncommitted, and end with the test list and the stub API.
