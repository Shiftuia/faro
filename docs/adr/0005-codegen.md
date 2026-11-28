# ADR-0005: contract code generation and strict decoding

- Status: accepted (Ф3 step 1; updated in steps 1d/1f for code review 0005 and verification 0006; amended 2026-11-28 by [ADR-0006](0006-f3-hardening-and-ownership.md) H1)
- Date: 2026-11-27 (amended 2026-11-28)
- Related: [ADR-0001](0001-faro-architecture.md) §1, [ADR-0003](0003-contracts-and-codegen.md), [ADR-0006](0006-f3-hardening-and-ownership.md), hostres `docs/adr/0003-codegen.md`

## Context
Faro needs validator-free Go models and typed string enums for its pure `core` (NFR-6, NFR-7), strict draft 2020-12 decoding with zero regex imports (NFR-4, NFR-19), hostres `$id` mapping without mirrors (X-10), and agent-facing wire copies (`contracts/wire/`).

## Decision
Reuse hostres ADR-0003's codegen and strict decoding architecture, with faro-specific rules:

1. **Copied from hostres:**
   - `github.com/atombender/go-jsonschema` (`v0.24.1`) pinned via Go's `tool` directive with `--only-models --tags json --disable-omitempty`, zero generator warnings enforced by `scripts/check.sh`.
   - `github.com/santhosh-tekuri/jsonschema/v6` (`v6.0.3`) compiled once at `init()` from embedded schemas (`contracts/embed.go`), `AssertFormat()`, and a refusing `UseRegexpEngine`.
   - Single-pass `parseStrictObject` (`UseNumber`, duplicate-key, UTF-8, lone-surrogate, RFC 8259 trailing-byte checks), `readBounded` with lowerable 1 MiB cap, 32-byte number literal rule, schema `default` application before typed `populateValue`, and bounded errors (input-derived segments escaped first and capped at 64 bytes; total error capped at 256 bytes).
   - Structural byte-loop format checkers (`uuid`, `uuidv7`, `date-time`, `hostname`, RFC 3986 `uri`) and `maximum <= 2^63-1` on every integer (plus `minimum: -2^63` on signed `int64` / `exit_code`).

2. **What differs in faro:**
   - **Package split:** validator-free models live in `contract` (imports only `github.com/Shiftuia/hostres/contractv1/types`, closure `{contractv1/enum, contractv1/types, contract}` with zero stdlib); strict decoding and the 52-key registry live in `contract/decode`.
   - **Staging and generation in `internal/contractgen`:** schemas are parsed with `json.Decoder.UseNumber()` so 64-bit integer bounds stay exact. Before calling `go-jsonschema` into `$TMPDIR`, `contractgen` normalizes string-only enums and numeric `const`s, strips redundant `$ref` sibling bounds in the staged copy, promotes nested `$defs/payload/<kind>` defs, unwraps required-nullable `anyOf: [T, null]` into typed pointers (restoring non-`omitzero` JSON tags in AST), disambiguates colliding root/def names, replaces hostres placeholders with `hostrestypes.LeaseRequest` / `*hostrestypes.UsageSummary` aliases, maps every schema `"type": "number"` (`float64` / `*float64`) to `Decimal` / `*Decimal` by AST type rather than Go name, rewrites `Int64` to `int64`, generates `contract/decode/registry_gen.go` from `$defs/kind` + `$defs/payload` (failing on any mismatch), and strips `x-faro-agent-facing` schemas into `contracts/wire/`.
   - **Exact decimals (`contract.Decimal`):** every schema `"type": "number"` field uses the validator-free named string type `Decimal` in `contract` with zero-import `MarshalJSON() ([]byte, error)` and `UnmarshalJSON([]byte) error` that preserve validated decimal literals verbatim as JSON numbers (keeping `2^53+1`, `1e400`, and exact decimal fractions without `encoding/json` or `fmt` in `contract`). SQLite persists `invocations.cost_usd` as exact canonical `TEXT` (never `REAL`) and Go sums totals with exact decimal arithmetic (D-116, ADR-0006).
   - **UTC-only timestamps and Faro endpoints:** `date-time` requires uppercase `T`, trailing uppercase `Z`, and RFC 3339 years `0001..9999` (rejecting year `0000` and numeric offsets like `+00:00`, per NFR-12). Wire inputs accept 0..9 fractional digits; SQLite storage and query parameters use canonical fixed-width 30-char UTC (`2006-01-02T15:04:05.000000000Z`, D-116). `common.v1#/$defs/endpoint` declares `"format": "faro-endpoint"` on disk (`unix:///abs/path` or `http://host:port`) while keeping generic RFC 3986 `uri` validation for hostres schemas; `contract/decode` compiles the on-disk schemas without in-memory rewrites (aside from absolutising root `$id`) and exposes `decode.SchemaDocuments()`.
   - **Contract-generated lookup tables (H2, D-104, D-117):** in addition to `contract/gate_kinds_gen.go` and `core/task/research_constraints_gen.go` (D-111), `internal/contractgen` generates zero-stdlib `contract/resource_profiles_gen.go` from `contracts/work-type.v1.json` `x-faro-resource-profiles` (`agent`, `light`). Broader primitive-validator codegen stays deferred in favor of targeted schema-to-SQL persistence checks first (ADR-0006 §2).
   - **Explicit `wait_timeout_s: null` (ADR-0001 §9):** pinned to hostres `9b0b43db72c2b6e896b37ca4d0a9b3bd39f87d40` (`contracts/hostres/PIN.json`), where `hostrestypes.LeaseRequest.WaitTimeoutS` marshals an explicit `null` without `omitzero`. `common.v1#/$defs/hostres_lease_request` retains `required: ["wait_timeout_s"]` with `type: "null"`.
   - **Strict lint and CI:** `.golangci.yml` sets `exhaustive` `default-signifies-exhaustive: false` with no regex exclusion rules (NFR-19), and `scripts/check.sh` checks both tracked diffs (`git diff --exit-code`) and untracked outputs (`git ls-files --others -- contract/ contracts/wire/ ':!*_test.go'`) immediately after `make contracts`.

## Alternatives
- Hand-written Go models, payload registry, or validator: drifts from schemas and duplicates rules (NFR-2).
- `float64` for `cost_usd`: silently rounds `2^53+1` and fails on schema-valid `1e400`.
- Mapping hostres `$id`s to `contractv1` instead of `contractv1/types`: pulls `jsonschema/v6`, `os`, `net`, and `regexp` into `core`'s closure (NFR-6).

## Consequences
- `core/` imports `contract` with zero IO, clock, reflection, or validator transitive dependencies.
- `make contracts` is deterministic, offline, and silent; `scripts/check.sh` fails on any warning, diff, or untracked generated output.
