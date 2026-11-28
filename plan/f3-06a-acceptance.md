# Ф3 step 6 (`0006-engine-intake`), part a: acceptance tests (Codex, test author)

Read first: `AGENTS.md`, `docs/INVARIANTS.md`, `docs/status.md` Next items 1–2, the `0006` row in the step table of `docs/ARCHITECTURE.md`, the engine/intake/write-API/auth sections of `docs/ARCHITECTURE.md` and `docs/SPEC.md`, `acceptance/step4/README.md` (the step-6 obligations), `acceptance/step5/README.md`, D-113, D-122 and D-123.

Scope: change only `acceptance/step6/`.
- **Step-5 leftovers (Next item 1).** Pin both:
  - (a) startup checks the effective execute role from each queued task's pinned declaration, honouring `role_override`;
  - (b) a git replacement ref cannot change the instruction bytes read under a pinned SHA.
- **Step 6 behaviour.** Pin:
  - the engine single-transaction loop;
  - the startup requeue;
  - pending-only dispatch;
  - the unified write API with auth, where the actor comes from the bearer token;
  - cases `G-1f`, `G-2f`, `R-2`, `R-6`, `R-8` and `R-10`, including R-10's `NextDeadline` and the no-spin proof.
- **The parameterized transaction probe owed by step 4.** It covers FR-34, FR-26, FR-23, FR-76 and H6. A concurrent write committed between the proposal and its application must never produce a wrong decision. It also checks that `reject_if_paused` plus replay goes through the real idempotency-key lookup. Use real SQLite transactions.
- Expect the simplest implementation (D-122), and do not over-specify internal names. Put the stub API in `acceptance/step6/README.md`.
- Run `go clean -testcache` and `make check`, and list the tests that fail against HEAD.
- `git commit` will fail in your sandbox. Leave the changes uncommitted, and end with the test list and the stub API.
