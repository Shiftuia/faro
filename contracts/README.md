# contracts

The single source of every faro data shape (NFR-2): JSON Schema draft 2020-12. Go types, HQ TypeScript types, the
agent CLIs' `--json-schema` / `--output-schema` files, the DDL enums and the OpenAPI file all derive from these.
Check everything with `python3 -I scripts/validate_contracts.py` (needs `jsonschema` ≥ 4.18 and PyYAML).
Decision record: [ADR-0003](../docs/adr/0003-contracts-and-codegen.md).

## Files
| schema | what | source in docs |
|---|---|---|
| `common.v1` | ids, every shared enum, small value objects | all |
| `task-spec.v1` | intake request (POST /v1/tasks, `faro task create`), idempotency key | ADR-0002 §2, §7 |
| `task.v1` | task record (read model); `$defs`: summary, dep, comment, artifact | ADR-0002 §2, §6 |
| `stage-run.v1` | stage-run record | ADR-0001 §5 |
| `work-type.v1` | work-type declaration; instances in `config/work-types/*.json` | work-types.md |
| `role-bridge.v1` | `[roles.<id>]` entry (Q8) | ADR-0001 §8 |
| `routing.v1` | accounts, pools, models, candidate table | ADR-0001 §7 |
| `config.v1` | daemon config (embeds routing and roles) | FR-75, NFR-15 |
| `event.v1` | envelope, one `kind` enum, `$defs/payload/<kind>` per kind | ADR-0001 §4 |
| `command.v1` | outbox command envelope, `$defs/payload/<kind>` per kind | ADR-0001 §3 |
| `job.v1` | worker seam: one stage run | ADR-0001 §12 |
| `gate.v1` | gate record, per-kind options and defaults, `answer_request` | ADR-0002 §4 |
| `wait-reason.v1` | wait kind enum + typed details | FR-26 |
| `switch.v1` | switches, `set_request` | ADR-0001 §10, FR-84 |
| `manual-action.v1` | host.change manual action | FR-69 |
| `repo-contract.v1` | per-repo steps, deploy, docs-only and vault rules | FR-49–FR-65 |
| `plan.v1`, `result.dev.v1`, `result.research.v1`, `result.report.v1`, `result.adr.v1`, `review.v1`, `micro-result.v1` | agent stage results | work-types §1.1, §2 |
| `checks.v1`, `integration.v1`, `deploy.v1`, `verify.v1`, `delivery.v1` | faro stage results | work-types §1.1 |
| `micro-callback.v1` | callback body to `micro` callers | work-types: micro |
| `api-read.v1`, `api-write.v1`, `api.v1.yaml` | /v1 responses, write requests, OpenAPI 3.1 | ADR-0002 §8 |
| `examples/*.json` | `{schema, valid, instance}` documents; negatives prove fail-closed | — |

## Naming and references
- `$id` is `faro/<name>.v1`; the file is `<name>.v1.json`. A document's own `schema` field is `faro.<name>.v1`
  (API responses: `faro.api.v1.<name>`, as ADR-0002 §8 says).
- Cross-file `$ref`s use the file name (`common.v1.json#/$defs/task_id`), so file-based tools (OpenAPI, codegen)
  resolve them; validators register each schema under its `$id` and its file name.
- `x-faro-*` keywords are annotations for the loader, docs and the validator script; validators ignore them.

## Versioning and compatibility
- A schema's major version is in its name. Within `v1`, only additive changes: a new optional field in a request,
  a new field in a response, a new `$def`. Readers ignore nothing: an unknown field in an input is an error (fail
  closed), so a new *input* field ships in the reader before any writer sends it.
- Adding an enum value is a breaking change for readers (the `exhaustive` lint must force every switch), so it
  lands in one commit with the generated types, the DDL migration of the `CHECK`, and every switch.
- Removing or retyping a field, or tightening a constraint, is a new major (`<name>.v2`), served next to `v1`
  until every consumer moves (ADR-0002 §8). Stored JSON (`events.payload_json`, `stage_runs.result_json`) keeps
  its original schema forever; readers dispatch on the stored schema id.
- A stage-result schema change changes `output_schema_sha256` on new stage runs; a resume keeps the schema of
  its first attempt.
- `hostres-v1` is owned by `~/dev/hostres` and only referenced here (`config.v1` `hostres.contract`,
  `common.v1` `hostres_lease_ref`, `wait-reason.v1` `hostres_queued`). faro models only its client-side ids.

## Agent-facing profile (stage results)
Schemas marked `"x-faro-agent-facing": true` are passed to `claude -p --json-schema` and `codex exec --output-schema`
as is. They use only the intersection both documents accept; `validate_contracts.py` enforces it:

| rule | Claude source | OpenAI/Codex source |
|---|---|---|
| root is `type: object`, never `anyOf` | — | Structured Outputs, *Supported schemas*: "the root level object of a schema must be an object, and not use `anyOf`" |
| every object: `additionalProperties: false`, every property in `required`; optional = `["T","null"]` | Structured outputs, *JSON Schema limitations*: `additionalProperties` "must be set to `false` for objects" | "all fields … must be specified as `required`"; "emulate an optional parameter by using a union type with `null`" |
| no `allOf`, `oneOf`, `not`, `if/then/else`, `dependent*`, `patternProperties` | `oneOf`, `not` not supported | "`allOf`, `not`, `dependentRequired`, `dependentSchemas`, `if`, `then`, `else`" not supported |
| no `minLength/maxLength`, `minimum/maximum`, `multipleOf`, `maxItems`; `minItems` only 0 or 1 | "Numerical constraints", "String constraints", "Array constraints beyond `minItems` of 0 or 1" not supported | — |
| `anyOf` never next to `type`/`properties`; branches valid in the subset | "`anyOf` in the same schema object as keywords such as `type` or `properties`" not supported | "nested schemas must each be a valid JSON Schema per this subset" |
| local `$ref` to `#/$defs/…` only; no recursion | "External `$ref`" and "Recursive schemas" not supported | definitions supported |
| `enum` of scalars only; no `const`, no `default` | "`enum` and `const` (strings, numbers, booleans, or nulls only)" | `const`/`default` not listed → avoided |
| `format` ∈ date-time, time, date, duration, email, hostname, ipv4, ipv6, uuid | list includes these (+ `uri`) | same list without `uri` |
| `pattern` without lookaround, backreferences, `\b` | those are unsupported | `pattern` supported |
| ≤ 16 union-typed fields, 0 optional fields, nesting ≤ 10 | limits: 16 union parameters, 24 optional parameters per request | "up to 5000 object properties total, with up to 10 levels of nesting" |

Sources: <https://platform.claude.com/docs/en/build-with-claude/structured-outputs>,
<https://code.claude.com/docs/en/headless> and `/cli-reference` (`--json-schema`; result in `structured_output`),
<https://developers.openai.com/api/docs/guides/structured-outputs> (*Supported schemas*),
<https://developers.openai.com/codex/noninteractive> (`--output-schema`). Read 2026-11-26.

**Exceptions and assumptions** (each is pinned by a CLI fixture in Ф3/Ф4, NFR-18):
1. Codex's page does not say that `--output-schema` uses the Structured Outputs strict subset. We assume it does and stay inside it.
2. Claude Code treats `format` as an annotation and does not enforce it; Claude's size limits are stated for the API per request. faro re-validates every result with the full schema anyway (FR-29).
3. `null` inside an `enum` (e.g. `checks.v1` `attribution`) is documented for Claude, not explicitly for OpenAI. It is used only in faro-produced results (checks, integration, deploy, delivery), which are never sent to a CLI as an output schema.
4. Rules the profile cannot express are semantic checks after schema validation, failing as `invalid_output`: AC-id set equality and verdict consistency (`review.v1` `x-faro-semantic-rules`), `question` required iff `blocked`, `manual_action` required for host.change, commit SHAs exist on the task branch.
5. `micro` callers' registered output schemas must pass the same profile check; `micro-result.v1` inlines them into `$defs/output`.
6. Stage-result schemas repeat small `$defs` (question, manual action) instead of referencing `common.v1`; the validator checks the copies stay equal.

## Stage routing keys and gate option effects
The graph routes on a *routing key* derived from the typed result (`work-type.v1` `x-faro-outcomes`): an agent
result's `status`/`verdict`; checks/integrate `red` split by attribution into `red_in_diff | red_outside_diff | red_unattributed`;
`skipped` when a stage's condition is false. Gate options map to a coarse task transition (`common.v1` `gate_effect`):

| option | effect | option | effect |
|---|---|---|---|
| approve, applied | resume (next stage of the gate stage) | reject, not_applied | fail (`rejected`, `not_applied`) |
| retry, retry_once, retry_other_candidate, extend_budget | resume (same stage) | cancel | cancel |
| wait_for_main | resume at checks, waits `main_not_moved` | allow_rerun | resume + `checks.rerun_allowed` (audited) |
| fix_task | resume after a new fix task (dependency) | continue_without | resume, failed parent unlinked |
| continue | resume at integrate (remaining repos) | wait (dependency_failed) | park (→ draft) |
| accept (loop_exhausted, review only) | resume at integrate, reason required | accept_landed, accept_partial | accept (`landed`, `partially_landed`) |
| rollback | resume at deploy in rollback mode | agent option ids (decision) | resume at the asking stage with the answer |

## Code generation plan
| target | tool | why |
|---|---|---|
| Go types (`contract` package) | [`github.com/atombender/go-jsonschema`](https://github.com/omissis/go-jsonschema) (omissis fork, v0.24.x, Aug 2026) | maintained (releases Mar–Aug 2026); generates structs plus `UnmarshalJSON` that checks the schema's rules; enums become named string types with constants, which the `exhaustive` linter can check (to confirm in the first Ф3 codegen step); cross-file refs, one Go package per schema |
| Go runtime validation | [`github.com/santhosh-tekuri/jsonschema/v6`](https://github.com/santhosh-tekuri/jsonschema) (v6.0.x) | full draft 2020-12 incl. `if/then`, `$defs`, formats; the generated types are not trusted alone — every input is validated by schema first (fail closed) |
| HQ TypeScript | [`json-schema-to-typescript`](https://github.com/bcherny/json-schema-to-typescript) 16.x | the standard tool; string-literal unions for enums, `$defs`, local file refs; HQ already builds with Node |

- Generation runs from one script (`make contracts`) into committed files; CI regenerates and fails on any diff (NFR-2).
- Conditionals (`if/then` per event/command/wait kind) are ignored by both generators. The envelope is generated
  with a raw payload, each `$defs/payload/<kind>` as its own type, and one generated table maps kind → type;
  the `exhaustive` lint then covers every switch over `kind`.
- Risk: go-jsonschema does not state draft 2020-12 conformance. The keywords we use (`$defs`, `enum`, `const`,
  `anyOf`, `type` arrays) are all in its feature list. If a cross-file `$ref` or an `$id`/file-name mismatch trips
  it, the first Ф3 step adds a bundling pass before codegen; the schemas do not change.
- Not chosen: quicktype (one tool for both languages, but it is built around inferring types from samples and
  generates no validating unmarshal; not evaluated further), `google/jsonschema-go` (a validator and schema
  builder, not a code generator), `json-schema-to-ts` (type-level inference inside TypeScript only).
