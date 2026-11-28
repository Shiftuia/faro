> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3–§6 and docs/status.md.

# Ф3 hardening H1: design amendment before step 4 (documents only)

Inputs:
- `plan/trap-hunt.md` (Gemini) and `plan/trap-hunt-verify.md` (Codex check). Where the two disagree, the Codex check wins.
- Decisions D-107, D-112, D-113.

Write a design amendment. Change only `docs/adr/*.md`, `docs/decisions.md` (new D-114…), `docs/status.md` and `docs/PROJECT_SPEC.md` where needed. Do **not** touch code, contracts, SQL or `acceptance/`.

## 1. Single-owner rules (ADR-0001 / ADR-0004)
- **Scheduling.** Take one fresh writer snapshot per scheduling decision. Intake, including `reject_if_paused`, is transactional. One pure evaluator serves both scheduling and the read-side waits.
- **Worker.** The submit/spawn section is fenced and reconciled, including ambiguous replies. Stop may interrupt a long-running start; do not make it wait for `start_job` (X-2).
- **Leases.** One owner for the sessions file, submit-intent refcounts and `ResetHostresHistory`. Reset is final after a crash (a missed hazard in the verify). A session keeps its reference until durable registration or a terminal state.
- **Collector precedence and sandbox attribution.** Only specify where they will be decided (steps 8–10), and keep any FR-58 change explicit.

## 2. Hardening decisions, settled now for later steps to implement
- An ordered timestamp storage format and parameter codec (hazard 6: eight queries).
- Exact cost storage instead of `REAL`.
- `agent_slots` override semantics, including a reduction below current usage (FR-23).
- Resource profiles for `agent` and `light`.
- Startup outbox requeue, and the `dispatched` state's paging and reclaim (hazard 4).
- Maintenance cadence.
- Idempotent replay: one atomic request identity, including rejected inputs (hazard 10).
- The bounded delivery slug, Cyrillic included, and ref validation before push (hazard 11).

## 3. Literal SQL defects (hazard 7)
List each defect with the query and the fix it needs. Each becomes a test in the hardening step that follows.

For each item, name the step that implements it. End with the list of acceptance cases the next step must pin. Commit and push `f3-hardening`.
