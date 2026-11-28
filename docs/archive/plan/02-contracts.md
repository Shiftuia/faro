> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 02: contracts and DB schema (design, no Go logic)

**Goal:** encode the step-01 baseline as machine-checkable contracts: JSON Schema in `contracts/` and DDL in `db/migrations/`. These are the single source for the generated Go types, the HQ TypeScript types, and the agent `--json-schema` / `--output-schema` outputs. Dima reviews this together with step 01.

## Inputs
- Everything in `docs/`, the baseline from step 01, and `plan/01-report.md`.
- `~/dev/hostres/docs/adr/`, `~/dev/hostres/contracts/` and `~/dev/hostres/docs/client-integration.md`, which are being written in parallel. Reference the hostres contract by name and version, and do not duplicate it. If they are not there yet, model only faro's client-side view: lease request and grant ids.
- v1 schemas as reference only: `~/dev/shuffler/shuffler/schemas/`, plus the repo-contract format in `~/dev/shuffler` (grep `repo-contract`).

## Randy's decisions on the open questions (apply them, and update `docs/open-questions.md` with a "Decided" line each)
- **Q1:** v1 does not run work while faro is built. All other work is paused, so there is no overlap to model. Drop `reserved_external`. A repo's v1 work stays parked until that repo moves to faro.
- **Q2:** accepted. Highest remaining weekly headroom in %, with ties broken by config order.
- **Q3:** accepted. Only stop or wait defaults apply automatically, and approvals never auto-approve.
- **Q4:** accepted for Ф3–Ф4: the CLI and Discord adapter. HQ becomes the place to answer gates later, through `/v1` write endpoints. Reserve their shape now: `POST /v1/gates/{id}/answer` with an actor. Schema only, not built.
- **Q5:** accepted. Ф4 ships with claude and codex. agy joins in file mode once its fixtures pass.
- **Q6:** accepted. Wait for zero active runs.
- **Q7:** accepted. Accept and queue with the `paused` reason, plus `reject_if_paused`.
- **Q8:** accepted. A `[roles.<id>]` config bridge now. An agent-skills step before Ф4 adds the fields to `role.yaml`, and adds a `researcher` role.
- **Report item 5:** accepted. Ф3 includes a minimal read-only HQ tasks panel as an adjacent HQ step, so the `/v1` read-model schemas must be complete enough for that.
- **Report item 4:** accepted. Stable pool ids come from the automation usage collector as an adjacent step in Ф4. Model `pool_id` as an opaque string.

## Deliverables
1. `contracts/` (JSON Schema draft 2020-12, `$id` namespaced `faro/<name>.v1`):
   - the task intake request and response, with an idempotency key;
   - a task record (read model);
   - the work-type declaration schema, so that every type in `docs/work-types.md` validates. Include those declarations as `config/work-types/*.yaml` or `.json` examples, validated by the schema;
   - the role bridge entry;
   - routing config: accounts, pools, the candidate table;
   - `event.v1` envelope, plus a payload schema per event kind, with the kinds listed in one enum;
   - commands (outbox), per kind;
   - stage results per stage contract: plan, execute (dev / research / report / adr), checks, `review.v1` (typed verdict, `AC-n` → evidence), integrate, deploy-proof, deliver, micro output wrapper. These are the schemas handed to the agent CLIs, so keep them flat and CLI-compatible. Note any construct that claude or codex structured output rejects;
   - gates: kinds, options, answer;
   - wait reasons (enum + typed details);
   - switches;
   - `job.v1` for the worker seam;
   - `repo-contract.v1`, the per-repo declaration of steps, deploy, and docs-only rules;
   - the `/v1` read API, either as an OpenAPI 3.1 file `contracts/api.v1.yaml` referencing the schemas, or as schemas plus an endpoint table.
   - `contracts/README.md` covers versioning and compatibility rules, plus the codegen plan: which generator produces Go types and which produces TS types. Pick concrete, maintained tools, check them on the web, and say why.
2. `db/migrations/0001_init.sql` (goose):
   - tables per ADR-0001/0002 and plan §5.7;
   - explicit columns, foreign keys, `CHECK` for every enum, and `NOT NULL` wherever possible;
   - indexes for the queue and read-API queries;
   - an owner table in `docs/db.md` listing each table and column group, the single component that writes it, and the events that change it;
   - no key-value table;
   - a JSON column is allowed only for a schema-validated payload, and the column comment names the schema.
3. `db/queries/*.sql`: sqlc query files for the queue snapshot and the read API, signatures only. Real SQL is fine. No Go.
4. `docs/db.md`, as above.
5. `plan/02-report.md`.

## Acceptance
- AC-1: every entity, state, event kind, command kind, gate kind, wait reason, and stage contract named in `docs/` has a schema or enum. A table in `plan/02-report.md` maps each doc section to its schema.
- AC-2: every schema and every example declaration validates. Run a validator and show the command and its output. Use `python3 -c` with `jsonschema` if it is available, otherwise say what you used.
- AC-3: the DDL loads into an empty SQLite database (`sqlite3 :memory: < db/migrations/0001_init.sql`, with the goose annotations stripped if needed) without errors. Show the output. Every enum is a `CHECK`.
- AC-4: the stage-result schemas use only constructs that both claude `--json-schema` and codex `--output-schema` accept, as documented. Cite the docs. List any exception.
- AC-5: no Go code. Everything is committed and pushed, and nothing outside this repo was modified.
