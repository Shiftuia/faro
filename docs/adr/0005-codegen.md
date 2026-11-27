# ADR-0005: contract code generation and strict decoding

- Status: accepted (Ф3 step 1)
- Date: 2026-11-27
- Related: [ADR-0001](0001-faro-architecture.md) §1, [ADR-0003](0003-contracts-and-codegen.md), hostres `docs/adr/0003-codegen.md`

## Context
Faro needs validator-free Go models and typed string enums for its pure `core` (NFR-6, NFR-7), strict draft 2020-12 decoding with zero regex imports (NFR-4, NFR-19), hostres `$id` mapping without mirrors (X-10), and agent-facing wire copies (`contracts/wire/`).

## Decision
Reuse hostres ADR-0003's codegen and strict decoding architecture, with four faro-specific differences:

1. **Copied from hostres:**
   - `github.com/atombender/go-jsonschema` (`v0.24.1`) pinned via Go's `tool` directive with `--only-models --tags json --disable-omitempty`, zero generator warnings enforced by `scripts/check.sh`.
   - `github.com/santhosh-tekuri/jsonschema/v6` (`v6.0.3`) compiled once at `init()` from embedded schemas (`contracts/embed.go`), `AssertFormat()`, and a refusing `UseRegexpEngine`.
   - Single-pass `parseStrictObject` (`UseNumber`, duplicate-key, UTF-8, lone-surrogate, RFC 8259 trailing-byte checks), `readBounded` with lowerable 1 MiB cap, 32-byte number literal rule, schema `default` application before typed `populateValue`, and 256-byte bounded errors.
   - Structural byte-loop format checkers (`uuid`, `uuidv7`, `date-time`, `hostname`, RFC 3986 `uri`) and `maximum <= 2^63-1` on every integer.

2. **What differs in faro:**
   - **Package split:** validator-free models live in `contract` (imports only `github.com/Shiftuia/hostres/contractv1/types`, closure `{contractv1/enum, contractv1/types, contract}` with zero stdlib); strict decoding and the 52-key registry live in `contract/decode`.
   - **Staging in `internal/contractgen`:** before calling `go-jsonschema` into `$TMPDIR`, `contractgen` normalizes string-only enums, promotes nested `$defs/payload/<kind>` defs, unwraps required-nullable `anyOf: [T, null]` into typed pointers (restoring non-`omitzero` JSON tags in AST), disambiguates colliding root/def names, replaces hostres placeholders with `hostrestypes.LeaseRequest` / `*hostrestypes.UsageSummary` aliases, and strips `x-faro-agent-facing` schemas into `contracts/wire/`.
   - **UTC-only timestamps:** `date-time` in `contract/decode` requires uppercase `T` and trailing uppercase `Z` (rejecting numeric offsets like `+00:00`, per NFR-12).
   - **`hostres_lease_request` round-trip:** dropped redundant `required: ["wait_timeout_s"]` (keeping `wait_timeout_s: {type: null}`) so `hostrestypes.LeaseRequest`'s `omitzero` tag round-trips through strict re-decoding.

## Alternatives
- Hand-written Go models or validator: drifts from schemas and duplicates rules (NFR-2).
- Mapping hostres `$id`s to `contractv1` instead of `contractv1/types`: pulls `jsonschema/v6`, `os`, `net`, and `regexp` into `core`'s closure (NFR-6).

## Consequences
- `core/` imports `contract` with zero IO, clock, reflection, or validator transitive dependencies.
- `make contracts` is deterministic, offline, and silent; `scripts/check.sh` fails on any warning or diff.
