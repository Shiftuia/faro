> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 01 report: design baseline

## Summary
I wrote faro's design baseline from the accepted plan, the research notes, the raw inputs, and a read-only look at v1 and agent-skills. There is no code, schema or SQL; contracts are step 02.

| deliverable | path | size |
|---|---|---|
| architecture ADR | `docs/adr/0001-faro-architecture.md` | ~180 lines |
| task store ADR | `docs/adr/0002-task-store.md` | ~170 lines |
| project spec | `docs/PROJECT_SPEC.md` | FR-1–FR-89, NFR-1–NFR-18, each phase-tagged |
| work-type catalog | `docs/work-types.md` | 11 types + vault lane + how to add a type |
| v1 findings map | `docs/v1-findings-map.md` | B1–B19, R1–R14, N1–N13, chat 1–18, board E1–E25 (89 rows) |
| open questions | `docs/open-questions.md` | 8 questions, each with an applied default |

Key decisions made inside the plan's frame:
- **Two-level state.** A task state (claimed, held, blocked…) is separate from a stage-run state (waiting, starting, running, stopping, plus four terminal states). Waits are never states; they are typed reasons computed live.
- **`succeeded` vs `failed`.** A stage run `succeeded` when it produced a valid typed result, even a red check or a `fix` verdict; the graph routes on that result. `failed` means there is no valid result, and it goes through one retry-ladder table.
- **Gates.** Every human-in-the-loop stop is a gate with a closed set of options per kind. There is no hidden triage or breaker; a repeated failure signature opens a gate.
- **Routing.** Routing is an ordered, most-specific-match table, with eligibility as a pure function. Pools are matched by id, never by label, which is the N1 root cause.
- **hostres.** hostres is mandatory: faro waits when it is down and keeps running units alive. No "off" mode, no preempt.
- **Single writer.** One engine loop, a transactional outbox, and adapter idempotency by command id.

## Where I think the plan is wrong or incomplete
1. **Plan §5.5 places hostres "в том же репо v2"; decision log 3 makes it a separate repo.** Evidence: decision log 3; `~/dev/hostres` exists with its own README. I applied the decision log. Alternative: edit plan §5.5 so the two agree.
2. **The v1 and faro overlap is not covered.** Decision log 1 keeps v1 running until each repo moves, and v1 is untouched, so v1's CPU tokens never reach hostres. Both executors can admit to the same CPUs during Ф3–Ф5. Alternative: a hostres `reserved_external` capacity switch, lowered as repos move (open question Q1).
3. **Roles need fields that `role.yaml` lacks.** Plan §1 says a role carries "права, модель по умолчанию". agent-skills `role.yaml` v1 has only `version, id, status, description, instructions, skills` (`role_tools.py:316-368`), and v1 roles have no default model or permissions. No step in plan §9 adds them. Alternative: a faro config bridge now, plus a small agent-skills step before Ф4 (Q8).
4. **Fixing N1 at the root needs stable pool ids from the usage collector.** v1 matches windows by label strings (`config.toml:219-223`, `usage.py`). faro matches by id (FR-32). If the automation usage document has no stable id per window, the collector needs one, and that is an automation change not in plan §9. Alternative: add it to the Ф4 routing step as an adjacent automation change.
5. **HQ visibility for stop/continue #2.** Ф3 delivers "экспорт для HQ", but HQ itself moves only in Ф5, and HQ is Dima's only UI. Without a HQ change, Dima reviews the 10 Ф3 research tasks through Randy and the CLI. Alternative: a minimal read-only HQ tasks panel on `/v1` as an adjacent HQ step in Ф3.
6. **Phases missing in plan §9.** `host.inspect` and `ops.deploy` are not named in any phase. I tagged both Ф5, next to `host.change` and the repo moves.
7. **`adr` cannot be a pure `research.repo`.** `research.repo` is read-only, but an ADR needs a write. I modelled `adr` as a path-limited `rw` worktree (`docs/adr/**`, checked by faro) → approval gate → docs-only integrate.
8. **`partially_landed` is both a state and an outcome.** Plan §5.4 calls it an explicit state with a block; the brief lists it as a terminal state. I made it a task state with an open `partial_land` gate, and `done(partially_landed)` is the terminal outcome after `accept_partial`.
9. **Remote-worker scope.** Plan §1.11 says "этап выполняется на другой машине". Dima's review at the end of the remote-worker note narrows the first scope to faro-run command stages (checks); agents, integration and deploy stay on the host. I designed the seam for any stage and the first scope per Dima's review (ADR-0001 §12).
10. **`micro` has no gates.** The caller cannot answer a gate, so every `micro` failure is terminal with a typed reason. This is a deliberate exception to "a block is a human decision".

Not applied, because the decision log overrides the research: P0 contracts in v1, the shadow mode and the per-work-type waves from the landscape note. The replay corpus is kept only as fixture-based tests (NFR-18).

## Process notes
- No spec-lite was written: this step has no code, and the brief's AC-1–AC-7 are its acceptance criteria.
- The `kanban.db` consumer list comes from `grep` over the four roots named in the brief (read-only). 18 code or skill sites, see ADR-0002 §10. Consumers that use the `hermes kanban` CLI rather than the DB file were outside the brief's grep and are not listed.
- Nothing outside this repo was modified. v1, `kanban.db`, the host and other repos were only read.

## Acceptance self-check
| AC | status | evidence |
|---|---|---|
| AC-1 | met | six documents exist; both ADRs have Context / Decision / Alternatives / Consequences |
| AC-2 | met | ADR-0002 §3 task transitions (every state has exits; terminal states reject events), §4 gate states; ADR-0001 §5 stage-run states |
| AC-3 | met | `docs/v1-findings-map.md`: B1–B19, R1–R14, N1–N13, chat 1–18, E1–E25, each mapped or `dropped` with a reason |
| AC-4 | met | `docs/work-types.md` §2: all 11 types from plan §5.4 with stages, gates, workspace, permissions, role, profile, contract, terminal outcomes, phase |
| AC-5 | met | disagreements are listed above and in `docs/open-questions.md`; no decision-log item is contradicted |
| AC-6 | met | ADR line counts in the commit; every FR/NFR line carries a `[Ф…]` tag |
| AC-7 | met | committed and pushed to `origin main` |
