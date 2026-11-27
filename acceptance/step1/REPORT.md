# Report: Ф3 step 1a (acceptance tests for `0001-module-contracts`)

Briefs: `plan/f3-01a-acceptance.md`, then the amendment `plan/f3-01a2-repin-leaf.md`. Branch `f3-step1`. Only `acceptance/step1/` changed.

## Delivered (1a)
- 55 tests in 9 files (`contract`, `strict`, `schema_rules`, `worktype`, `ddl`, `pin`, `source`, `tooling`, `helpers`), each citing its NFR, FR, ADR § or brief item.
- `README.md` defines the interface:
  - packages `contract` (types and typed enums, no validator) and `contract/decode` (`Decoders`, `DecodeWithLimit`, `DefaultMaxMessageBytes`);
  - the 52 required registry keys;
  - `contracts/wire/result.research.v1.json`;
  - the make targets, the `check.sh` order and the lint configs.

  It maps every check of `validate_contracts.py` to its tests.
- The hostres lessons are binding:
  - a schema validator with a refusing regexp engine;
  - duplicate keys, invalid UTF-8 and lone surrogates rejected;
  - number literals of at most 32 bytes, and a 1 MiB cap that can only be lowered;
  - errors of at most 256 bytes, and zero generator output;
  - `maximum` on every integer, and `uuidv7` for identities.
- The pin is checked both ways against the **pinned module** in the module cache, not `~/dev/hostres`:
  - the embedded `contracts.V1` and the cached `contracts/v1` must equal the vendored files byte for byte;
  - PIN.json and go.mod must name the same commit;
  - there must be no `replace`.

## Amendment 1a2: hostres types leaf
- The pin moves to hostres main `5c7331f6c826f1c7c051654764a9cc05256aba92`, which adds `contractv1/types`. Its `contracts/` are byte-identical to `e575bf7` (`git diff e575bf7 5c7331f -- contracts/` is empty), so every row check from 1a still holds.
- `TestHostresIDsMapToTypesLeaf`, which replaces `TestHostresIDsMapToContractv1`, requires faro's hostres `$id`s to decode into types of package `contractv1/types`, with nothing reachable from `contractv1` itself. `checkGeneratedType` accepts `contract` or `contractv1/types`.
- `contract` may not import `contractv1` or `reflect`. `contract/decode` may import `contractv1`.
- `TestCoreIsPure` bites in step 1:
  - **types:** the closure of `./contract` holds no `os`, `io/fs`, `net/...`, `regexp`, `math/rand`, `reflect` or `jsonschema`; its only non-standard packages are faro's `contract` packages and the two hostres leaves; and it must contain `contractv1/types`;
  - **core:** the closure of `./core/...` is the ADR-0001 §1 allowlist, which is `core/*` plus `contract` plus the standard library without `os`, `io/fs`, `net`, `database`, `math/rand`, `crypto/rand` and `regexp`.
- The README has a new section, "Hostres leaf mapping", and an Amendments entry.

## How the tests were checked (scratch only, under $TMPDIR; nothing committed)
- **Rows:** every mutation row and exception list came from a Python survey of the schemas, with three simulations: `uuid` → `uuidv7`, `maximum` added to every integer, and the new hostres contracts. Under those conditions all examples stay valid and every row is rejected.
- **1a runs:** the tests compiled and ran through `go test -overlay`, using a scratch `go.mod` and stub packages.
  - The schema, DDL, query, OpenAPI, work-type and profile tests pass on the current tree.
  - A throwaway jsonschema/v6 decoder passes every strictness test, plus the fixture, outbound and inbound tests.
- **1a2 runs:**
  - The package compiles against hostres `5c7331f`.
  - `contractv1.Decoders` yields `types.UsageSummary` and `types.LeaseRequest` in package `contractv1/types`.
  - `go list -deps ./contract` for a stub `contract` that imports the leaf gives exactly `contractv1/enum` and `contractv1/types`, with no standard packages, so a correct `contract` can pass.
  - `TestPinFile` and `TestVendoredEqualsPinnedModule` fail until the re-pin, as intended.
- `TestGeneratedCodeIsCurrent` and the tests that run `go list` themselves need an on-disk `go.mod`, so they were not run in scratch.

## Open points (also in the step result)
1. **Pure core: resolved by 1a2.** The conflict raised in 1a (`contractv1`'s closure holds `os`, `net/url`, `regexp`, `math/rand` and `jsonschema/v6`) goes away by mapping to `contractv1/types`.
2. **No `fmt` or `encoding/json`, in `contract` or in the core.** The closure bans exclude them, because `fmt` and `encoding/json` pull in `os`, `io/fs` and `reflect`. So the generated types cannot use `json.RawMessage` for event payloads; a raw payload is `any` or a typed union. go-jsonschema with `--only-models` already emits zero imports, as in hostres.
3. The registry lives in `contract/decode`, not `contract`.
4. The wire copy path is `contracts/wire/result.research.v1.json`.
5. Timestamps must be `Z` with an upper-case `T`.
6. Stage result bodies are open by schema, so the unknown-member and case rows skip them.
