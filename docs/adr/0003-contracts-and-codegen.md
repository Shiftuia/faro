# ADR-0003: contracts layout, agent-facing schema profile, code generation

- Status: proposed (step 02)
- Date: 2026-11-26
- Related: [ADR-0001](0001-faro-architecture.md) §4, §6, §13 ("generator chosen in step 02"); NFR-2, FR-29; [contracts/README.md](../../contracts/README.md)

## Context
ADR-0001 makes JSON Schema in `contracts/` the single source for Go types, HQ TypeScript types and the schemas
handed to agent CLIs, and leaves the generator open. Three constraints pull on the schemas at once:
1. The CLIs accept only a subset of JSON Schema for structured output, and the subsets of Claude
   (structured outputs / `claude -p --json-schema`) and OpenAI (Structured Outputs / `codex exec --output-schema`) differ.
2. Go generators handle `$defs`, `enum` and `anyOf` well, and conditionals (`if/then`) poorly.
3. faro fails closed: every input is validated by the full schema, including per-kind payload rules.

## Decision
1. **Layout.** One file per contract, `$id` `faro/<name>.v1`, file `<name>.v1.json`, cross-file `$ref` by file
   name. Shared ids and enums live in `common.v1`; every enum there has a mirrored DDL `CHECK` with an
   `-- enum:` marker, and `scripts/validate_contracts.py` compares them.
2. **Two profiles.**
   - *Full profile* (records, config, events, commands, jobs, API): all of draft 2020-12, including `if/then`
     conditionals for per-kind payloads and per-gate-kind option sets.
   - *Agent-facing profile* (stage results, `x-faro-agent-facing: true`): the documented intersection of the
     Claude and OpenAI subsets — object root, `additionalProperties: false` and all properties required
     everywhere, `["T","null"]` for optional, local `$defs` only, no `allOf/oneOf/not/if`, no length or numeric
     bounds, `minItems` 0/1, a short format list, ≤ 16 unions, no recursion. These schemas are self-contained
     (no cross-file refs), so the file is passed to the CLI unchanged.
   - Anything the agent-facing profile cannot express is a *semantic rule* checked after schema validation
     and failing as `invalid_output` (e.g. AC-id set equality in `review.v1`).
3. **Events and commands.** One `kind` enum per envelope; payloads in `$defs/payload/<kind>`; `if/then`
   binds them for validators. Generated Go has the envelope with a raw payload plus one type per payload and
   a generated kind → type table, so `exhaustive` covers every switch.
4. **Generators.** Go types: `go-jsonschema` (omissis/atombender, v0.24.x). Runtime validation in Go:
   `santhosh-tekuri/jsonschema/v6`. HQ TypeScript: `json-schema-to-typescript` 16.x. Generated code is committed;
   CI regenerates and fails on a diff.
5. **Work-type graph rules** live in the loader, and `validate_contracts.py` runs the same rules over
   `config/work-types/*.json` today (reachability, outcome coverage per contract, no path from `landed` to an agent
   stage, terminal outcomes).

## Alternatives
- One profile for everything (agent subset): loses per-kind payload validation and gate option sets → weaker fail-closed.
- `oneOf` discriminated unions for events: rejected by both CLIs' subset where it matters, and go-jsonschema output is poor for them.
- Protobuf or CUE as the source with JSON Schema exported: an extra toolchain; the CLIs need JSON Schema anyway.
- Hand-written Go types with schema tests: two sources, the drift NFR-2 forbids.
- quicktype: a single tool for Go and TS, but sample-oriented and without validating unmarshal.

## Consequences
- Stage-result schemas repeat a few small `$defs` (question, manual action); the validator checks the copies.
- Some rules (lengths, bounds, cross-field) live in Go semantic checks, listed per schema in `x-faro-semantic-rules` or descriptions.
- Two unverified points become Ф3/Ф4 fixtures: that Codex's `--output-schema` enforces the Structured Outputs
  subset, and that go-jsonschema resolves our cross-file refs (fallback: a bundling pass, no schema change).
