---
name: contracts-and-codegen
description: Use when changing a JSON Schema under contracts/, an example, the OpenAPI file, the generated Go models, the strict decoder registry, the agent-facing wire copy, x-faro annotations, or make contracts and internal/contractgen.
---
# Contracts and code generation

The rules are in `docs/SPEC.md` ("Contracts, codegen and strict decoding", INV-4, INV-5, INV-8, NFR-23) and ADR 0004.

## Files
| schema | what |
|---|---|
| `common.v1` | ids, every shared enum, value objects (route, usage, invocation, transcript pointer), the broker reference, observation and event reference |
| `task-spec.v1` | intake request, shape only; per-type rules live in the declaration |
| `stage-run.v1`, `run-manifest.v1` | the run read model; the manifest adds `faro_revision`, `written_at`, `cli_home` |
| `work-type.v1` | declarations (`x-faro-loader-rules`, `x-faro-interruptible`, `x-faro-resource-profiles`) |
| `config.v1` | daemon config, routing, `[roles.<id>]` bridge, maintenance intervals (`x-faro-loader-rules`) |
| `event.v1`, `command.v1` | envelopes plus one payload per kind (`x-faro-origin`) |
| `job.v1` | the `start_job` payload: every worker input |
| `gate.v1` | the gate record; `x-faro-gate-kinds` is the only source of option semantics |
| `repo-contract.v1` | `faro-contract.toml` (Ф3: env, temp root, vault rules) |
| `result.research.v1` | the agent result (agent-facing) |
| `delivery.v1` | the deliver result (Faro-produced, never an output schema) |
| `api-read.v1`, `api-write.v1`, `api.v1.yaml` | `/v1` responses, write requests and the OpenAPI of the 11 operations |

## Workflow
1. Edit the schema (and `contracts/examples/`; every new shape needs a valid example, and a constraint needs an `*.invalid.json` one).
2. `make contracts` regenerates `contract/types_gen.go`, `contract/gate_kinds_gen.go`, `contract/resource_profiles_gen.go`, `contract/decode/registry_gen.go`, `core/task/research_constraints_gen.go` and `contracts/wire/result.research.v1.json`. It must print nothing. Commit the outputs; `make check` fails on any diff or untracked output.
3. A new enum value lands with the migration that widens its `CHECK` and every switch (`exhaustive` ignores `default`). Within `v1` only additive changes; removing, retyping or tightening is a breaking change (`docs/SPEC.md` "Upgrades", ADR 0028).
4. Schema `description` text becomes Go doc comments in `contract/types_gen.go`: write it as a why, without document sections or retired ids (the comment rules of `AGENTS.md`).

## Rules
- No `pattern`, `patternProperties`, `oneOf` or `const`-driven unions; tagged nullable objects instead. Formats are checked by structure in Go (`contract/decode/formats.go`).
- Every integer has an integer `maximum` at most 2^63-1; every `number` is `contract.Decimal`; no required property carries a `default`.
- Agent-facing schemas stay inside the Claude and OpenAI subset, as `profileErrors` in `acceptance/step1/schema_rules_test.go` checks it: the root is `type: object` and never `anyOf`; every object has `additionalProperties: false` and requires every property, optionals typed `["T", "null"]`; no `allOf`, `oneOf`, `not`, `if`/`then`/`else`, `dependent*`, `pattern` or `patternProperties`; no length or numeric bounds and no `maxItems`, `minItems` only 0 or 1; `$ref` only to local `#/$defs/…`, never recursive; `enum` of scalars only, and no `const` or `default`; `format` only from date-time, time, date, duration, email, hostname, ipv4, ipv6 and uuid (OpenAI lists no `uri`); at most 16 union-typed fields and nesting 10.
- Bounds the wire copy cannot carry are stated in descriptions generated from `internal/contractgen/agent_constraints.go`, and a length keyword in the full schema needs a backing entry there.
- A new optional input field is additive only once its reader has shipped: land the reader (schema, generated types, the code that accepts it) before any writer sends the field, since an unknown input field is an error.
- `contract` imports no other package; `contract/decode` compiles the schemas exactly as on disk with a refusing regexp engine.
- Messages are capped at 1 MiB; only `DecodeReadAnswer` takes more, for the listed `/v1` read answers (ADR 0021). A new read answer schema joins its list.
- `contracts/hostres/` is the vendored pin: never edit it (see the hostres-adapter skill).

## Sources for the agent-facing profile
Claude structured outputs (<https://platform.claude.com/docs/en/build-with-claude/structured-outputs>), Claude Code headless (<https://code.claude.com/docs/en/headless>) and OpenAI structured outputs (<https://developers.openai.com/api/docs/guides/structured-outputs>). Assumed and pinned by the recorded CLI fixtures: Claude Code does not enforce `format`; a run without valid output has no `structured_output` and is `invalid_output`.

## Tests
`acceptance/step1/` (registry, round trip, strictness, schema rules, wire copies, pin, generated code is current), `acceptance/h2/` (generator parity), `internal/contractgen/main_test.go`.
