# Report: Ф3 step 1a (acceptance tests for `0001-module-contracts`)

Briefs: `docs/archive/plan/f3-01a-acceptance.md`, then the amendment `docs/archive/plan/f3-01a2-repin-leaf.md`. Branch `f3-step1`. Only `acceptance/step1/` changed.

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

## Amendment 1c: code review 0005
Brief `docs/archive/plan/f3-01c-acceptance-amend.md`. Only `acceptance/step1/` changed. The suite now has 67 tests; 12 are new, and `TestOpenAPIRefsResolve` moved to `openapi_test.go`.

**Findings about the tests themselves:**
- **R1-7.** `TestGeneratedCodeIsCurrent` now:
  - baselines **tracked** files only;
  - requires `contract/types_gen.go` and the wire copy to be tracked;
  - fails on any untracked or ignored file in `contract/` or `contracts/wire/`;
  - reports a file the generator creates that is not tracked.

  `TestCheckScriptRunsStepsInOrder` requires an untracked-output check (`git status --porcelain` or `git ls-files --others`) between `make contracts` and `go vet`.
- **R1-8.** `api.v1.yaml` is parsed with `gopkg.in/yaml.v3`, rejecting duplicate keys and multiple documents. Mapping nodes are walked for operations, bodies and `$ref`. The new test covers an unclosed `[` under `info`, a duplicate key, a second document and a quoted `"$ref"`.
- **R1-12.** `TestHostresCheckoutDrift` runs against `$HOSTRES_CHECKOUT` or `~/dev/hostres` with `git show`. A difference at the pinned commit fails; drift at HEAD is a skip with a message.
- **R1-13.** The regex scan walks `contracts/` (examples included) and `config/` recursively, and the YAML keys of `api.v1.yaml`.
- **R1-14.** Year `0000` is rejected, `0001` and `9999` accepted. There is a nonzero default test (`hostres.session_ttl_s` → 300), and a schema rule that no required property carries a default.

**Tests for implementation findings:**
- R1-1: exact `cost_usd` 2^53+1, and `1e400` preserved.
- R1-2: `exit_code` at ±int64 bounds.
- R1-3: `wait_timeout_s` explicit null and `required`.
- R1-4: endpoint forms.
- R1-5: a golangci-lint fixture with a control case, plus the config check.
- R1-6: the kind enum = payload defs = registry keys, distinct payload types, and a generated kind table.
- R1-9: a `time` symbol allowlist for the core, with negative cases.

**Measured against implementation `3c5e7e5`,** with a scratch `go.mod` overlay that adds `gopkg.in/yaml.v3`: 54 tests pass and 13 fail. The 13 are listed in README "Expected to fail…": `TestNumbersRoundTripExactly`, `TestExitCodeSignedRange`, `TestLeaseRequestKeepsExplicitNull`, `TestEndpointForms`, `TestExhaustiveIgnoresDefault`, `TestLintConfig`, `TestPayloadRegistryEqualsSchemaKinds`, `TestCheckScriptRunsStepsInOrder`, `TestDateTimeYearBounds`, `TestNoDefaultOnARequiredProperty`, `TestDefaultAppliedToOmittedOptional`, and, after the move to `9b0b43d`, `TestPinFile` and `TestHostresModuleIsPinned`. Without the `go.mod` require, the package does not compile.

**Verified:**
- the R1-5 fixture's control case passes with the repository's golangci-lint config;
- every new rejected value is outside the schema, or its expected schema change is stated in the test;
- every accepted value is schema-valid.

## Amendment 1e: verification 0006
Brief `docs/archive/plan/f3-01e-acceptance-amend.md`. Only `acceptance/step1/` changed. The suite now has 71 tests; 5 are new, in `review0006_test.go`.

**Changes:**
- **R2-1.**
  - `faro-endpoint` joins `knownFormats`.
  - `TestEndpointFormatOnDisk` requires the format in `common.v1.json` on disk.
  - `TestDecoderCompilesTheSchemasOnDisk` compares `decode.SchemaDocuments()` (new API: the documents the compiler received) with the files on disk. Only the root `$id` of a faro file may differ. An AST guard forbids literal-key map writes other than `"$id"` in `contract/decode`.
- **R2-2.**
  - `walkYAML` lists `yaml.ScalarNode, yaml.AliasNode`, so its switch is exhaustive and needs no lint exclusion.
  - `TestLintConfigHasNoRegexExclusions` parses `.golangci.yml` and rejects regex-valued exclusion keys.
- **R2-3.** The core `time` allowlist drops `Unix`, `UnixMilli`, `UnixMicro` and `Parse`. `Date` and `ParseInLocation` are allowed only with a `time.UTC` argument. Any `Local` selector is refused, the method value included. There are 17 cases (13 negative, 4 positive). Reason: these calls resolve the Local zone, which reads `$TZ` and `/etc/localtime` (NFR-6) and makes output host-dependent (NFR-8, NFR-12).
- **R2-4.** `TestNumberFieldsAreDecimal` walks schema nodes together with the decoded Go types (registry keys and payload kinds), from the schemas rather than Go names. Every `type: number` node must decode into `contract.Decimal` and must be reached by an example.
- **R2-11.** `TestCheckScriptRunsStepsInOrder` requires the `check.sh` untracked check to exempt `_test.go`, as the regeneration test does.
- **R2-8 nit.** The YAML regex scan checks the property-name suffix ` > properties`.

**Measured against `89ccfae`,** with a scratch overlay that stubs `decode.SchemaDocuments` (nil): 67 pass and 4 fail. The 4 are `TestEndpointFormatOnDisk`, `TestDecoderCompilesTheSchemasOnDisk`, `TestLintConfigHasNoRegexExclusions` and `TestCheckScriptRunsStepsInOrder`. Without `SchemaDocuments`, the package does not compile.

## Open points (also in the step result)
00. **1e:**
   - `SchemaDocuments` is a new exported API, added because an in-memory rewrite cannot be observed from outside otherwise.
   - The `time` allowlist may be too narrow for steps 3–4, which would then raise an amendment.
   - Not taken up here, implementation-side minors of 0006: R2-5 (drift as a skip, as briefed in 1c), R2-6, R2-7, R2-9 and R2-10.
0. **1c:**
   - **Defaults.** No optional faro property had a nonzero default (`session_ttl_s` is required, so its default is dead). The tests therefore expect it to become optional.
   - **1e400.** The choice is "preserved exactly", not "rejected".
   - **Re-pin (addendum c0e0bd3).** hostres step 3k landed as `9b0b43db72c2b6e896b37ca4d0a9b3bd39f87d40`, so `hostresPin` moved there. `git diff 5c7331f 9b0b43d` touches only `contractv1/types/types_gen.go` (3 lines), so the vendored files and sha256s are unchanged. The leaf closure is still `{contractv1/enum, contractv1/types}`.
   - **yaml.v3.** The import breaks compilation until `go.mod` requires `gopkg.in/yaml.v3`.
1. **Pure core: resolved by 1a2.** The conflict raised in 1a (`contractv1`'s closure holds `os`, `net/url`, `regexp`, `math/rand` and `jsonschema/v6`) goes away by mapping to `contractv1/types`.
2. **No `fmt` or `encoding/json`, in `contract` or in the core.** The closure bans exclude them, because `fmt` and `encoding/json` pull in `os`, `io/fs` and `reflect`. So the generated types cannot use `json.RawMessage` for event payloads; a raw payload is `any` or a typed union. go-jsonschema with `--only-models` already emits zero imports, as in hostres.
3. The registry lives in `contract/decode`, not `contract`.
4. The wire copy path is `contracts/wire/result.research.v1.json`.
5. Timestamps must be `Z` with an upper-case `T`.
6. Stage result bodies are open by schema, so the unknown-member and case rows skip them.
