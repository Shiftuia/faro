> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2.

# ADR-0003: contracts layout, phases, agent-facing profile, code generation

- Status: proposed (step 02; revised in step 04: F-25, F-27, F-32; step 05: X-10; step 06: future-phase machinery deleted, G-16)
- Date: 2026-11-26
- Related: [ADR-0001](0001-faro-architecture.md) §2, §4, §11; NFR-2, NFR-19, FR-29; [contracts/README.md](../../contracts/README.md)

## Context
JSON Schema in `contracts/` is the single source for Go types, HQ TypeScript types, the schemas handed to agent CLIs and the DDL enums. Four constraints pull on the schemas:
1. The CLIs accept only a subset of JSON Schema for structured output, and Claude's and OpenAI's subsets differ.
2. Go generators handle `$defs`, `enum` and `anyOf` well, and conditionals, `oneOf` and dotted names poorly.
3. faro fails closed: every input is validated by the full schema, including per-kind payload rules.
4. Dima's rule: no regex anywhere, `pattern` in JSON Schema included. The `exhaustive` linter must not force Ф3 code to handle values of later phases.

Steps 04–05 met constraint 4 with `contracts/next/` and a 1,098-line `vocabulary.json` that patched the live files phase by phase, plus three pre-written migrations. Review 0003 (G-16) showed that every Ф3 fix then had to be made four times, and Ф3 got no safer.

## Decision
1. **Layout.** One file per contract, `$id` `faro/<name>.v1`, file `<name>.v1.json`, cross-file `$ref` by file name. Shared ids, enums and value objects live in `common.v1`. Ф3 has 15 files; small shapes live in the file that uses them (config sections in `config.v1`, the task read model and wait reasons in `api-read.v1`, the switch request in `api-write.v1`).
2. **Phases (G-16, replaces F-32's patch file).** `contracts/`, `config/work-types/` and `db/migrations/0001_init.sql` hold **exactly the Ф3 vocabulary and nothing else**. Later phases exist only as prose and tables in the ADRs' "Later" sections and in `PROJECT_SPEC.md` tags. When a phase starts, its step designs that phase's schemas, enum values, declarations and its one migration, and lands them in one commit with the generated types and every `exhaustive` switch. The validator fails if `contracts/next/`, `db/queries/next/`, `config/work-types/next/` or a second migration exists before its phase.
3. **No regex (decision 3, NFR-19).** No schema uses a regex keyword, and the validator fails on one (vendored hostres files included). Identity is `format: uuid` (UUIDv7). Order is an integer `seq`. AC ids are integers `n`. Structured values are objects. Everything else is an enum or an opaque, length-bounded string compared whole. Syntactic rules that remain (hex SHA, UTC `Z`, absolute path, env var name) are Go semantic checks by decoding or byte loops, listed in `x-faro-semantic-rules`. The Go module imports no `regexp` (forbidigo/depguard, tests included).
4. **Two profiles.**
   - *Full profile* (records, config, events, commands, jobs, API): all of draft 2020-12, including `if/then` for per-kind payloads and per-gate-kind option sets.
   - *Agent-facing profile* (`x-faro-agent-facing: true`, agent outputs only; Ф3: `result.research`): the documented intersection of the Claude and OpenAI subsets (contracts/README.md). Codegen writes a wire copy `contracts/wire/<name>.json` stripped to an allowlist of keywords. faro-produced results (`delivery`) are never output schemas.
   - What the profile cannot express is a semantic rule checked after schema validation, failing as `invalid_output`.
5. **Events and commands.** One `kind` enum per envelope. Payload defs are snake_case (`$defs/payload/stage_run_ended`, F-27). `x-faro-origin` marks each kind input or derived. Generated Go has the envelope with a raw payload, one type per payload, and a generated kind → type table, so `exhaustive` covers every switch.
6. **Tagged objects instead of `oneOf`.** `job.v1.spec` is `{type, agent, deliver}`, a work-type edge target is `{stage, gate, end}`, and `stage_run.ended` is `{state, result, failure}`: exactly the field the tag names is non-null (semantic rule or `if/then`).
7. **Generators.** Go types: `go-jsonschema` (omissis fork, v0.24.x). Runtime validation: `santhosh-tekuri/jsonschema/v6`. HQ TypeScript: `json-schema-to-typescript` 16.x. Generated code is committed; CI regenerates and fails on a diff.
8. **Codegen check (Ф3 step 1).** Accepted if generated Go types for `common`, `event`, `job` and `task-spec` round-trip every example in `contracts/examples/` (unmarshal, validate, marshal, byte-compare after canonicalisation), with the vendored hostres `$id`s mapped to hostres's `contractv1` package. Fallback: a small in-repo generator for this restricted profile.
9. **Work-type graph rules** live in the loader; `validate_contracts.py` runs the same rules over `config/work-types/`. It is temporary design-time tooling, replaced by Go tests in Ф3 step 1.
10. **DDL mirrors.** Every enum column has a `CHECK (col IN (…))` with an `-- enum:` marker naming its schema enum; the validator compares them. A later phase that widens a CHECK rebuilds the table in its own migration (SQLite 12-step procedure, foreign keys off, one transaction, backup first).
11. **Other services' contracts are vendored, never mirrored (X-10).** `contracts/hostres/v1/` holds hostres's schemas byte for byte at the commit named in `contracts/hostres/PIN.json`. faro `$ref`s them by their `$id` (the sent `lease-request`, the enum-free `usage-summary`) and defines its own projection for anything with a daemon-sent enum (`hostres_lease`, `hostres_wait`, `hostres_event_ref`), so stored data stays valid when hostres adds a value. Re-vendoring is one commit with the new pin; Go tests verify the offline pin both ways against the pinned module and run a checkout-drift check (`TestHostresCheckoutDrift`) when a local `~/dev/hostres` checkout is present.

## Alternatives
- One profile for everything (the agent subset): loses per-kind payload validation, so fail-closed is weaker.
- `oneOf` discriminated unions: outside both CLIs' subsets and poor in go-jsonschema.
- `pattern` for ids: needs Dima's approval for each regex; UUIDv7 with `format: uuid` and integer seq remove the need.
- Keep `contracts/next/` and the patch file (F-32 as applied in step 04): rejected in step 06 (G-16): four copies of every fix, and a later phase will redesign its shapes anyway once real Ф3 data exists.
- Protobuf or CUE as the source: an extra toolchain; the CLIs need JSON Schema anyway.
- Hand-written Go types with schema tests: two sources (NFR-2).

## Consequences
- Ф3 code sees only Ф3 values; no stub handlers for later kinds, and nothing to keep in step with them.
- A later phase pays its own design cost when it starts, with Ф3's real data in hand.
- Lengths, bounds and cross-field rules in agent results are Go semantic checks.
- Three points become fixtures: claude `stream-json` + `--json-schema` + `--resume` (Ф3 step 2), go-jsonschema on our shapes (Ф3 step 1), Codex `--output-schema` (Ф4).
