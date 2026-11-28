> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 01: architecture ADRs, project spec, v1 findings map, work-type catalog (design, no code)

**Goal:** turn the accepted plan into the repo's design baseline. Dima reviews this baseline, and every later step builds on it, so it must be precise, internally consistent, and short. Contracts (JSON Schema, DDL) are **step 02**, not this step. Here you define the entities and invariants those contracts will encode.

## Inputs (read-only)
- **Plan of record (accepted):** `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md`. Read all of it, including the decision log. Dima's answers there are binding:
  - go straight to v2;
  - the own task store replaces Hermes Kanban;
  - hostres is a separate repo and mandatory;
  - the GPU is exclusive;
  - no preempt;
  - v1 is untouched;
  - the multi-CLI/multi-subscription routing must be kept, simplified;
  - roles/profiles are first-class.
- Research notes in `~/second-brain/areas/self-hosted-services/research/`:
  - `2026-11-shuffler-reset-current-state.md`: v1 inventory and every finding with its status;
  - `2026-11-shuffler-reset-task-tracker.md`;
  - `2026-11-shuffler-reset-landscape-and-stack.md`;
  - `2026-11-shuffler-reset-resource-broker.md`;
  - `2026-11-shuffler-architecture-review.md`;
  - `2026-11-shuffler-fabro-ideas.md`;
  - `2026-11-shuffler-remote-worker.md`.
- Raw inputs: `~/second-brain-data/self-hosted-services/shuffler-reset-2026-11/`. This holds the chat issues list, the board audit `E-board.md`, and the drain list.
- v1 code, as reference for behaviour worth keeping, never as a spec: `~/dev/shuffler`. Read its `docs/adr/`, `config.toml`, `lane/AGENTS.md`, `shuffler/schemas/`, and repo-contract handling.
- Role/profile inputs: `~/dev/agent-skills` (layout, role manifests) and `~/dev/shuffler/shuffler/roles.py`.

## Deliverables
1. `docs/adr/0001-faro-architecture.md`. It covers:
   - the components and their allowed dependencies (an import-rule table);
   - the pure core and its transition-function signature;
   - the single writer and the transactional outbox;
   - the event envelope;
   - how agent CLIs are run: structured output via `--json-schema` / `--output-schema`, and terminal-event classification;
   - routing: accounts, pools, reserves, and the `(work type × stage × tier) → ordered candidates` table;
   - roles/profiles: how a role composes with a work type;
   - the hostres dependency and its failure behaviour;
   - pause/drain/hold;
   - self-deploy;
   - remote-worker seams, which are design only for now;
   - the stack choices, with rejected alternatives in one line each.
2. `docs/adr/0002-task-store.md`. It covers:
   - the own task store in place of Hermes Kanban;
   - the task lifecycle states and the allowed transitions (a table);
   - dependencies, comments with a typed author, and intake (CLI/API/Discord adapter/external systems);
   - idempotency keys;
   - the HQ read API surface, versioned;
   - migration: Hermes Kanban becomes a frozen read-only archive, and open cards are imported per repo when that repo moves to faro, in the new typed format;
   - which existing consumers of `kanban.db` must be ported. List them by grepping for `kanban.db` in `~/dev/services/hq`, `~/dev/automation`, `~/dev/agent-skills` and `~/.hermes/scripts`, read-only.
3. `docs/PROJECT_SPEC.md`. Numbered requirements `FR-n` / `NFR-n`, each one line with a testable statement. Derive them from plan §1. Every requirement is tagged with the phase that delivers it (Ф2–Ф6 from plan §9).
4. `docs/work-types.md`. The catalog from plan §5.4, made precise. For each type, give:
   - the stage graph, as a mermaid diagram or a list;
   - the gates;
   - the workspace kind;
   - the permissions per stage (rw/ro/web/host shims);
   - the default role;
   - the resource profile class;
   - the output contract name;
   - the terminal states, including `partially_landed` for `dev.multi`;
   - which phase delivers it.

   Also cover how a new work type is added: declaration plus an optional adapter interface.
5. `docs/v1-findings-map.md`. One row per v1 finding, covering B1–B19, R1–R14, N1–N13, chat issues 1–18, and the board incidents in `E-board.md`. Each row says one of:
   - which FR/NFR or ADR section prevents it; or
   - "dropped" with the reason.

   Nothing may be left unmapped.
6. `docs/open-questions.md`. Each question for Dima comes with a recommended default. Keep it to 10 or fewer, and only list real decisions.
7. `plan/01-report.md`. The summary, plus anything in the plan you believe is wrong, with evidence and an alternative.

## Acceptance
- AC-1: all six documents exist. Each ADR has Context / Decision / Alternatives / Consequences.
- AC-2: the task lifecycle and stage-run state machines are complete tables. Every state has its exits, and there are no implicit states.
- AC-3: every finding listed in the current-state note and the chat issues list appears in `v1-findings-map.md` with a mapping.
- AC-4: every work type from plan §5.4 is in the catalog with every field listed above.
- AC-5: the documents do not contradict the plan's decision log. Any disagreement is in the report or the open questions, not silently applied.
- AC-6: each ADR is about 250 lines or fewer, and `PROJECT_SPEC` has no requirement without a phase tag.
- AC-7: all work is committed and pushed. Nothing outside this repo was modified.

## Must not
- Write Go code, schemas, or SQL. That is step 02.
- Touch v1, the kanban DB, the host, or other repos.
