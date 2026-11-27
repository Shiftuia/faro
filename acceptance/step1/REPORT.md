# Report: Ф3 step 1a (acceptance tests for `0001-module-contracts`)

Brief: `plan/f3-01a-acceptance.md`. Branch `f3-step1`. Only `acceptance/step1/` changed.

## Delivered
- 55 tests in 9 files (`contract`, `strict`, `schema_rules`, `worktype`, `ddl`, `pin`, `source`, `tooling`, `helpers`), each citing its NFR, FR, ADR § or brief item.
- `README.md` defines the interface: packages `contract` (types and typed enums, no validator) and `contract/decode` (`Decoders`, `DecodeWithLimit`, `DefaultMaxMessageBytes`), the 52 required registry keys, `contracts/wire/result.research.v1.json`, the make targets, the `check.sh` order and the lint configs. It maps every check of `validate_contracts.py` to its tests (AC-1).
- The hostres lessons are binding: a schema validator with a refusing regexp engine, duplicate keys, invalid UTF-8 and lone surrogates rejected, number literals ≤ 32 bytes, a 1 MiB cap that can only be lowered, errors ≤ 256 bytes, zero generator output, `maximum` on every integer, and `uuidv7` for identities.
- The pin is checked both ways against the **pinned module** in the module cache, not `~/dev/hostres`: the embedded `contracts.V1` and the cached `contracts/v1` must equal the vendored files byte for byte, PIN.json and go.mod must both name `e575bf7`, and there must be no `replace`.

## How the tests were checked (scratch only, under $TMPDIR; nothing committed)
- **Rows:** every mutation row and exception list came from a Python survey of the schemas, with three simulations: `uuid` → `uuidv7`, `maximum` added to every integer, and hostres at `e575bf7`. Under those conditions all examples stay valid and every row is rejected.
- **Projections:** the inbound and outbound checks pass against the `e575bf7` fixtures. The old validator crashes on those fixtures (an IPv6 URI in `urllib`).
- **Compile and run:** the tests compile and run through `go test -overlay`, using a scratch `go.mod` and stub packages.
  - Schema, DDL, query, OpenAPI, work-type and profile tests pass on the current tree.
  - A throwaway jsonschema/v6 decoder over the simulated contract passes every strictness test, plus the fixture, outbound and inbound tests.
  - The rest fail as intended until step 1 lands: pin, `uuidv7`, `maximum`, and all module and tooling tests.
- `TestGeneratedCodeIsCurrent` and the `go list` tests could not run in scratch because there is no on-disk `go.mod`.

## Open points (also in the step result)
1. **Pure core vs `contractv1` (conflict, for step 3).**
   - `go list -deps github.com/Shiftuia/hostres/contractv1` at `e575bf7` includes `os`, `io/fs`, `net/url`, `net/netip`, `math/rand`, `regexp` and `jsonschema/v6`.
   - With the hostres `$id`s mapped to `contractv1`, `core → contract → contractv1` breaks the `go list -deps` ban as soon as core imports `contract`.
   - In step 1 the core is an empty root, so `TestCoreIsPure` passes.
   - Proposed fix: before step 3, hostres adds a validator-free types leaf (as review 0007 did for enums), and faro maps its `$id`s there. The tests already keep faro's own validator out of `contract`.
2. The registry lives in `contract/decode`, not `contract`, so the types stay importable by the core (ADR-0001 §1 says `contract` imports nothing).
3. The wire copy path is `contracts/wire/result.research.v1.json`, mirroring the source file name.
4. Timestamps must be `Z` with an upper-case `T` (lower case rejected). This matches the old validator and `x-faro-semantic-rules`, and is stricter than RFC 3339.
5. Stage result bodies (`/result`, `/payload/result/body`) are open by schema; they are validated against the `$id` their record names (FR-29), so the unknown-member and case rows skip them.
