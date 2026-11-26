# ADR-0003: contracts layout, phases, agent-facing profile, code generation

- Status: proposed (step 02; revised in step 04: review F-25, F-27, F-32; decisions 2 and 3; step 05: X-10)
- Date: 2026-11-26
- Related: [ADR-0001](0001-faro-architecture.md) §2, §4, §13; NFR-2, NFR-19, FR-29; [contracts/README.md](../../contracts/README.md)

## Context
JSON Schema in `contracts/` is the single source for Go types, HQ TypeScript types, the schemas handed to agent CLIs and the DDL enums. Four constraints pull on the schemas:
1. The CLIs accept only a subset of JSON Schema for structured output, and Claude's and OpenAI's subsets differ.
2. Go generators handle `$defs`, `enum` and `anyOf` well, and conditionals, `oneOf` and dotted names poorly.
3. faro fails closed: every input is validated by the full schema, including per-kind payload rules.
4. Dima's rule: no regex anywhere, `pattern` in JSON Schema included. The `exhaustive` linter must not force Ф3 code to handle Ф6 values (F-32).

## Decision
1. **Layout.** One file per contract, `$id` `faro/<name>.v1`, file `<name>.v1.json`, cross-file `$ref` by file name. Shared ids, enums and value objects live in `common.v1`.
2. **Phases (F-32).** `contracts/` holds exactly the Ф3 vocabulary: 21 schemas, and the enum values Ф3 uses. `contracts/next/` holds the 11 later schemas (`x-faro-phase`) and `vocabulary.json`, which lists per phase what is appended to live enums and rules and what is merged into live `$defs` and properties. Applying phases in order gives that phase's vocabulary. The validator applies them to check later examples, later work-type declarations and each phase migration. When a phase starts, its part moves into the live files in one commit, together with the generated types, every `exhaustive` switch and the phase migration.
3. **No regex (decision 3, NFR-19).** No schema uses a regex keyword, and the validator fails on one. Identity is `format: uuid` (UUIDv7). Order is an integer `seq`. AC ids are integers `n`. Structured values are objects (`{hour, minute}`, `{system, name, version}`, `{host, port}`). Everything else is an enum or an opaque, length-bounded string compared whole. Syntactic rules that remain (hex SHA, UTC `Z`, absolute path, env var name) are Go semantic checks by decoding or byte loops, listed in `x-faro-semantic-rules`. The Go module imports no `regexp` (forbidigo/depguard, tests included).
4. **Two profiles.**
   - *Full profile* (records, config, events, commands, jobs, API): all of draft 2020-12, including `if/then` for per-kind payloads and per-gate-kind option sets.
   - *Agent-facing profile* (`x-faro-agent-facing: true`, agent outputs only; F-25): the documented intersection of the Claude and OpenAI subsets (contracts/README.md). Codegen writes a wire copy `contracts/wire/<name>.json` stripped to an allowlist of keywords. claude gets it inline, codex as a path, agy as `--json-schema` if its fixtures pass. faro-produced results (`delivery`, `checks`, `integration`, `deploy`, `verify`) are never output schemas, so they use refs and bounds freely.
   - What the profile cannot express is a semantic rule checked after schema validation, failing as `invalid_output`.
5. **Events and commands.** One `kind` enum per envelope. Payload defs are snake_case (`$defs/payload/task_submitted`, F-27). `event.v1` `x-faro-origin` marks each kind input or derived. `if/then` binds payloads for validators; generated Go has the envelope with a raw payload, one type per payload, and a generated kind → type table, so `exhaustive` covers every switch.
6. **Tagged objects instead of `oneOf`.** `job.v1.spec` is `{type, agent, deliver, …}` with exactly the field named by `type` non-null (semantic rule). The pattern is reused wherever a union is needed (F-27).
7. **Generators.** Go types: `go-jsonschema` (omissis fork, v0.24.x). Runtime validation: `santhosh-tekuri/jsonschema/v6`. HQ TypeScript: `json-schema-to-typescript` 16.x. Generated code is committed; CI regenerates and fails on a diff.
8. **Codegen spike (Ф3, first step).** Accepted if generated Go types for `common`, `event`, `job` and `task-spec` round-trip every example in `contracts/examples/` (unmarshal, validate, marshal, byte-compare after canonicalisation). Fallback: a small in-repo generator for this restricted profile; no regex is left to support.
9. **Work-type graph rules** live in the loader; `validate_contracts.py` runs the same rules over `config/work-types/` (Ф3) and `config/work-types/next/` (their phase). It is temporary design-time tooling, replaced by Go tests in Ф3.
10. **DDL mirrors.** Every enum column has a `CHECK (col IN (…))` with an `-- enum:` marker naming its schema enum. The validator compares each marker with the enum at the migration's `-- phase:`. Widening a CHECK in a later phase rebuilds the table (the SQLite 12-step procedure, foreign keys off, one transaction, backup first).
11. **Other services' contracts are vendored, never mirrored (X-10).** `contracts/hostres/v1/` holds hostres's schemas byte for byte at the commit in `PIN.json`. faro `$ref`s them by their `$id` (the sent `lease-request`, the enum-free `usage-summary`) and defines its own projection for anything with a daemon-sent enum, so stored data stays valid when hostres adds a value. Codegen maps those `$id`s to the hostres Go client's `contractv1` types (checked by the codegen spike). Re-vendoring is one commit with the new pin; the validator fails when `~/dev/hostres` moves past the pin.

## Alternatives
- One profile for everything (the agent subset): loses per-kind payload validation and per-kind option sets, so fail-closed is weaker.
- `oneOf` discriminated unions: outside both CLIs' subsets and poor in go-jsonschema.
- `pattern` for ids (allowed by the decision log entry of 26.11 before Dima tightened it): needs his approval for each regex; UUIDv7 with `format: uuid` and integer seq remove the need.
- Lookup tables instead of CHECKs for high-churn enums (F-32 item 3): adding a value would need no rebuild, but the enum would then be a set of rows rather than a CHECK on the column (AC-3 of step 04). Rebuilds at faro's size take seconds.
- Protobuf or CUE as the source: an extra toolchain; the CLIs need JSON Schema anyway.
- Hand-written Go types with schema tests: two sources (NFR-2).

## Consequences
- Ф3 code sees only Ф3 values; no stub handlers for later kinds.
- Stage-result schemas repeat a few small `$defs` (question, manual action); the validator checks the copies.
- Lengths, bounds and cross-field rules in agent results are Go semantic checks.
- Three points become fixtures: Codex `--output-schema` uses the strict subset (Ф4), claude `stream-json` + `--json-schema` + `--resume` (Ф3 spike, ADR-0004 §3), and go-jsonschema on our shapes (Ф3 spike).
