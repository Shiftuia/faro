# AGENTS.md: faro

Faro is shuffler v2. It is a deterministic executor of AI-agent work with its own task store, multi-subscription CLI routing, and host-resource leases from `hostres`. Read `README.md` first.

## Ground rules (all steps)
- **Plan of record:** `~/second-brain/areas/self-hosted-services/shuffler-v2-plan.md`. The decisions in it are accepted; see its "Журнал решений". Do not re-litigate them. If you find a real problem with one, raise it in your step result `questions` with evidence and a concrete alternative.
- **Work method:**
  - Write a spec-lite with numbered `AC-n` before code.
  - Write contracts (JSON Schema in `contracts/`, DDL in `db/migrations/`) before logic.
  - Acceptance tests come from a separate run. The implementing run must not edit `acceptance/`.
  - Architecture choices are ADRs in `docs/adr/NNNN-*.md` with Context / Decision / Alternatives / Consequences.
- **Stack (ADR-0001):**
  - Go: one static binary.
  - SQLite in WAL mode, with a single writer.
  - `sqlc` for queries, `goose` for migrations.
  - Go types generated from the JSON Schemas in `contracts/`, which are the single source.
  - The `exhaustive` linter, plus import rules enforced by a linter.
  - The core is pure: `(state, typed event) -> (state, commands)`. No IO, clock, or filesystem in `core/`.
- **No decision from free text.** Every LLM output is schema-validated JSON. Every CLI signal comes from structured or terminal events. Tool output is parsed only from machine formats (JSON, `--porcelain`, `-z`, JUnit XML).
- **No regex anywhere (Dima's rule, NFR-19).** No `regexp` import in the Go module, tests included (forbidigo/depguard), and no `pattern` or `patternProperties` in any JSON Schema (the validator fails). Use `format`, `enum`, structure, integers, decoding or byte loops instead. Anything that still seems to need a regex goes to `docs/open-questions.md` for Dima; do not add it.
- **Ids and order.** Identity ids are UUIDv7, generated outside the pure core. Order, cursors and fencing use the writer's integer seq. Unit names never contain a dashed UUID.
- **Fail closed** on unknown input, unknown config keys, and unknown states.
- **v1 (`~/dev/shuffler`) is read-only reference.** Never modify it, never run its services or CLI mutations, and never write to `~/.hermes/kanban.db`. The v1 tests describe its implementation, not the required behaviour.
- **Host:** read-only inspection only. No installs, no sudo, no systemctl mutations, no docker mutations. Host dependencies such as the Go toolchain are declared in the automation repo's Ansible by a separate step.
- **Language:** English in the repo. Dima reads Russian, and the step summary is read by Randy, so English is fine there.
- Every new decision gets a D-NNN entry in docs/decisions.md in the same commit; docs/status.md is updated on every merge to main.
- **Git:** commit with clear messages and push to `origin main` after every commit. Never force-push.
- **Size:** keep documents tight. An ADR is ≤ ~250 lines, and a spec-lite is ≤ 1 page. Prefer tables and lists to prose.

## Layout (target)
- `docs/adr/`: architecture decisions.
- `docs/PROJECT_SPEC.md`: numbered requirements.
- `docs/work-types.md`: catalog of work types.
- `docs/v1-findings-map.md`: maps v1 findings to requirements.
- `docs/phase-3-slice.md`: the exact Ф3 vocabulary and the ordered Ф3 steps.
- `docs/acceptance-scenarios.md`: step-by-step recovery and release-gate cases for the acceptance runs.
- `contracts/`: JSON Schemas of the current phase only (no `next/`: a later phase designs its own when it starts); `contracts/hostres/`: hostres.v1 vendored at a pinned commit (never edited).
- `config/work-types/`: declarations of the current phase.
- `db/migrations/`: SQL schema, one migration per phase, written when that phase starts.
- `specs/NNNN-*.md`: spec-lite per increment.
- `acceptance/`: acceptance tests.
- `plan/NN-*.md`: step briefs.
- `plan/NN-report.md`: step reports.
