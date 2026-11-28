> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 03: independent design review (review only)

You are an **independent reviewer**, not the author of steps 01–02. Review faro's design package as the senior engineer who will have to implement it with AI agents and run it for years. Be critical and concrete.

## Scope
- `docs/` (ADRs, PROJECT_SPEC, work-types, v1-findings-map, db.md, open-questions)
- `contracts/`, `config/work-types/`
- `db/migrations/`, `db/queries/`
- `scripts/validate_contracts.py`
- `plan/01-report.md`, `plan/02-report.md`

Context:
- `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md` and its decision log. These are binding; do not re-argue them.
- `~/dev/hostres/docs/adr/0001-hostres-architecture.md`, to check that faro's client side agrees with it.
- v1 is at `~/dev/shuffler`. Use it read-only, to check that real v1 behaviour worth keeping is not lost.

## Already decided after step 02 (the fix step applies these; do not report them as findings)
- **No regex anywhere,** including JSON Schema `pattern`. Any regex needs Dima's approval. All ids become UUIDv7 (`format: uuid`). Lint forbids `regexp` module-wide.
- **Quota pools get `applies_to`** (models or model families). A candidate is eligible only if every applicable pool is above its reserve. This covers per-model quotas inside one CLI (Claude: weekly all-models plus a per-model weekly such as Fable; agy: Gemini Pro and the other models). `/v1/routing` and the HQ panel show remaining, reset time and reserve per account × pool.
- **Interactive borrow and GPU yield are deferred in hostres.** Classes are queue order only. faro must not depend on yield.
- `scripts/validate_contracts.py` is temporary design-time tooling. It is replaced by Go tests in Ф3.
- Step 02's open questions are accepted with their defaults: `faro-contract.toml`, `loop_exhausted` accept → integrate with a reason, `dependency_failed` wait → park, and the others.

## Review for
1. **Simplicity and size.** The plan says "do not over-engineer simple problems". Is 31 tables, 66 event kinds, 12 command kinds and 11 work types proportionate for one user and about 30 tasks a day?
   - Name concrete merges and deletions, and say what requirement each keeps.
   - Name what can be deferred to a later phase without a later schema rewrite.
2. **Correctness of the state machines.** Task, stage run, gate and integration:
   - unreachable or dead-end states;
   - missing transitions under crash, hold during integrate, or cancel during deploy;
   - idempotency holes in the outbox and dispatch;
   - double-landing, which was the v1 "re-dispatch after merge" bug.
3. **Coupling and cohesion.** Does the component and import table really prevent the v1 failure modes: the import cycle, multiple owners of one rule, and the KV dump? Is anything owned twice across ADR-0001, ADR-0002 and `db.md`?
4. **Contracts.**
   - Consistency between schemas, DDL, ADR tables and work-type declarations.
   - Agent-facing schemas: are they really usable as claude `--json-schema` and codex `--output-schema`? Check the cited docs.
   - Are the codegen choices sound?
5. **Determinism.** Is every decision a function of typed inputs? Find any place where prose, time or randomness can still decide.
6. **Implementability by agents in phases.** Can Ф3 (walking skeleton) be built as specified without pulling in Ф4–Ф6 schema? Propose the minimal Ф3 slice of tables, events and contracts.
7. **v1 parity.** Is any important working v1 capability missing from the design? Examples: checkpoint and resume, the steer channel, repo-contract steps, the docker guard, the TMPDIR per run, and the land evidence.

## Deliverable
`docs/reviews/0001-design-review.md`. Findings are numbered `F-n`, each with:
- severity: blocker / major / minor / nit;
- location;
- the problem;
- evidence;
- a **concrete fix**. A finding without a fix is not allowed.

Add a section **"Minimal Ф3 slice"** and a section **"Proposed cuts"**, with an estimated count of tables, events and kinds after the cuts. End with a verdict and a list of what is good and must be kept.

## Acceptance
- AC-1: all seven areas are covered, even if with no findings.
- AC-2: every finding has severity, location, evidence and a fix.
- AC-3: the "Minimal Ф3 slice" and "Proposed cuts" sections exist, with numbers.
- AC-4: only the review file is added. Commit and push it. Nothing else changed.
