# Acceptance tests: Ф3 step 1 (`0001-module-contracts`)

These tests define "done" for row 1 of `docs/ARCHITECTURE.md §8` (origin: `docs/archive/phase-3-slice.md`): the Go module and lint, `make contracts`, a strict decoder registry, and Go tests that replace `scripts/validate_contracts.py`. They were written from the contracts, the ADRs and the brief `docs/archive/plan/f3-01a-acceptance.md` before any implementation existed, then amended (see Amendments; 1c follows code review 0005). **The implementing run must not edit `acceptance/`.** If a test looks wrong, raise it with evidence instead.

## Run
```
go test ./acceptance/...          # everything, including the regeneration check
go test -short ./acceptance/...   # skips TestGeneratedCodeIsCurrent (it runs make contracts in a copy)
make check                        # scripts/check.sh
HOSTRES_CHECKOUT=/path/to/hostres go test -run TestHostresCheckoutDrift ./acceptance/step1/
```
The tests read `contracts/`, `config/work-types/`, `db/` and the tooling files through paths relative to this directory, and the pinned hostres module from the local module cache (`go list -m`, `GOPROXY=off`). They use no network and no regex.
- `-short` also skips `TestExhaustiveIgnoresDefault`, which runs `golangci-lint` in a copy of the tree. It is skipped too when `golangci-lint` is not on `PATH`.
- `TestHostresCheckoutDrift` runs only when `$HOSTRES_CHECKOUT` (default `~/dev/hostres`) is a git checkout; it only reads it (`git ls-tree`, `git show`).

## What the implementation must provide

### Module, packages, tooling
| item | requirement |
|---|---|
| `go.mod` | `module github.com/Shiftuia/faro`, `go 1.27` or `1.27.x`; `require github.com/Shiftuia/hostres` at tag `v0.6.0` = commit `397845db22b7d20b1702f0225838380ba3aa39a5` (decision D-130; a pseudo-version ending `-397845db22b7` is also accepted; the tag is checked against the `go.sum` content hash), **no `replace`** for hostres; go-jsonschema as a `tool` directive; `require gopkg.in/yaml.v3` (the tests parse `api.v1.yaml` with it, review 0005 R1-8; already in `go.sum` at v3.0.1) |
| `contract` (`github.com/Shiftuia/faro/contract`) | the generated types, committed, with at least one `// Code generated ... DO NOT EDIT.` file; typed string enums (below). Its non-test files import no validator (`*jsonschema*`), `regexp`, `os`, `io/fs`, `net`, `database`, `math/rand`, `crypto/rand`, `syscall`, `path/filepath`, `log`, `embed`, `unsafe`, `reflect`, not `contract/decode` and not hostres `contractv1`. Its whole closure is pure (see "Hostres leaf mapping" and "Pure core"), so no `encoding/json` or `fmt` either. It may import `time` and the hostres leaves `contractv1/types` and `contractv1/enum` |
| `contract/decode` | the strict decoder registry (below). It imports `github.com/santhosh-tekuri/jsonschema/v6` and calls `UseRegexpEngine` on its compiler with an engine that refuses every regex. It may import hostres `contractv1` (for its schemas, formats or decoders). Every file of it that names a payload kind (the literal `stage_run_ended`) is generated (R1-6). It compiles the schemas exactly as on disk: `func SchemaDocuments() map[string]any` returns the document value handed to the compiler for every faro file (`common.v1.json` …) and vendored file (`hostres/v1/<name>`). Each equals the file on disk, and only the root `$id` of a faro file may be absolutised. No literal-key map write other than `"$id"` is allowed (R2-1) |
| `core` | at least one package under `core/` (a `core/doc.go` root is enough in step 1). See "Pure core" |
| `contracts/wire/result.research.v1.json` | the wire copy (below); `contracts/wire/` holds exactly one file per `x-faro-agent-facing` schema |
| `Makefile` | targets `contracts` (generates `contract/` and `contracts/wire/`) and `check` (runs `scripts/check.sh`). `make -s contracts` works offline in a copy of the tree without `.git`, prints **nothing** (zero generator warnings) and reproduces `contract/` and `contracts/wire/` byte for byte from the **tracked** files alone. `contract/types_gen.go` and `contracts/wire/result.research.v1.json` are tracked, and neither directory holds an untracked or ignored file (R1-7) |
| `scripts/check.sh` | executable, `set -e` in any form; outside comments, in this order: `make … contracts`, `git diff --exit-code …`, `go vet ./...`, `golangci-lint run`, `go-arch-lint check`, `go test ./...`; between `make contracts` and `go vet`, an untracked-output check (`git status --porcelain …` or `git ls-files --others …`) besides `git diff --exit-code` (R1-7). That check exempts untracked `_test.go` files, as `TestGeneratedCodeIsCurrent` does: untracked generated outputs fail, untracked tests do not (R2-11). Never `validate_contracts` |
| `.golangci.yml` (or `.yaml`) | depguard or forbidigo with `regexp` denied, `exhaustive` enabled, a core rule naming `os/exec`, `database/sql`, `math/rand`, `crypto/rand`, `net`; no `tests: false`; **not** `default-signifies-exhaustive: true`. A core switch over a faro enum that misses a value fails `exhaustive` even with a `default` (R1-5). No exclusion rule with a regex value: no `path`, `path-except`, `paths`, `paths-except`, `text` or `source` under `exclusions` or `issues`, and no `exclude`/`exclude-rules` (R2-2, NFR-19) |
| `.go-arch-lint.yml` (or `.yaml`) | `version:`, `components:`, `deps:` with `mayDependOn`, naming `core` and `contract` (the ADR-0001 §1 table) |
| contracts | `common.v1#/$defs/uuid` is `format: uuidv7` (only the kernel `boot_id` stays `uuid`); **every** integer, faro's and vendored, has an integer `maximum` ≤ 2^63−1; vendored hostres = hostres `contracts/v1` at `397845d` (`v0.6.0`, D-130); the re-pin changed 11 schemas (hostres D-109: free tenant names, `clock_rebased` and `clock_monotonic` removed), and `PIN.json` was updated (commit, `"tag": "v0.6.0"`, sha256s; D-130). Since 1c:
  - both `exit_code`s declare `minimum` −2^63 (R1-2);
  - `hostres_lease_request` has `required: ["wait_timeout_s"]` again (R1-3);
  - `config.v1` `hostres.session_ttl_s` is optional with its default 300, because no required property may carry a default (R1-14);
  - since 1e, `common.v1#/$defs/endpoint` carries `"format": "faro-endpoint"` on disk (R2-1);
  - every `type: number` node decodes into `contract.Decimal`. This is computed from the schemas: `TestNumberFieldsAreDecimal` pairs schema nodes with decoded Go types, and every number node must be reached by an example (R2-4) |
| retired | `scripts/validate_contracts.py` deleted; `README.md`, `contracts/README.md` and `AGENTS.md` no longer name it |

### The registry
```go
package decode // github.com/Shiftuia/faro/contract/decode

const DefaultMaxMessageBytes = 1 << 20

// Decoders maps each registry key to its strict decoder (cap DefaultMaxMessageBytes).
var Decoders map[string]func([]byte) (any, error)

// DecodeWithLimit decodes with a cap of min(maxBytes, DefaultMaxMessageBytes); maxBytes <= 0 means the default.
// An unknown key is an error.
func DecodeWithLimit(schema string, data []byte, maxBytes int) (any, error)
```
- **Keys** have the form of the examples' `schema` member: `faro/<name>.v1` for a file root, `faro/<name>.v1#/<JSON Pointer>` for a def. The registry has at least (`requiredKeys`, 52 today):
  1. the `$id` of every `contracts/*.json` whose root is `type: object` (12);
  2. the `schema` of every example;
  3. every request and response body of `api.v1.yaml` (a `$ref` at `… > content > application/json > schema` in the parsed YAML);
  4. every payload def, `faro/event.v1#/$defs/payload/<kind with dots as underscores>` (19) and `faro/command.v1#/$defs/payload/<kind>` (4);
  5. `faro/common.v1#/$defs/` + `hostres_lease_request`, `hostres_lease_ref`, `hostres_lease`, `hostres_wait`, `hostres_event_ref`.

  Every key, required or extra, must name an existing schema node.
- **Success value:** non-nil, a named type (or pointer to one) of package `contract`, or of the hostres leaf `contractv1/types` where the def is a hostres `$id`. Two schemas never share a type. `json.Marshal` of it is semantically equal to the input (`jsonDiff`: member order, whitespace and number spelling do not matter; an absent member equals `null`, or the schema `default` of that property name; `0`, `false`, `""`, `[]` are not absent) and the decoder accepts its own output.
- **hostres `$id`s** (`lease-request`, `usage-summary`) decode into the leaf type of that schema; see "Hostres leaf mapping".
- **Strict:** the decoder rejects, with an error message of **at most 256 bytes**:
  - every `*.invalid.json` example; none is exempt;
  - an unknown member in any object at any depth; a member name in another case;
  - an enum value outside its enum; a wrong JSON type; a `const` mismatch;
  - for every integer member: `2^63` and `1.5`;
  - formats, by structure without regex: `uuidv7` (version nibble 7, variant 8/9/a/b, lowercase) on every faro and hostres identity (UUIDv4, variant c and upper case are rejected; the listed CLI session ids, hostres request ids and `boot_id` accept a UUIDv4); `date-time` as UTC with `Z` (fractional seconds allowed; `+00:00`, `z`, `t` or a space rejected); `hostname`; `uri` (a scheme is required); `faro-endpoint` (`unix:///abs/path` or `http://host:port`);
  - input that is not exactly one JSON object (empty, scalar, array, truncated, trailing bytes; surrounding whitespace is fine);
  - a duplicate member in any object; invalid UTF-8; an unpaired UTF-16 surrogate escape;
  - a number literal longer than 32 bytes, even when its value is valid;
  - input over 1 MiB, also through `DecodeWithLimit` with a larger limit;
  - since 1c:
    - an `exit_code` outside int64 (R1-2);
    - `config.hostres.endpoint` other than `unix:///abs/path` or `http://host:port`, for example `ftp://host/path` or `unix:relative` (R1-4);
    - a `date-time` in year `0000` (`0001` and `9999` are accepted, R1-14).
- **Exact numbers (R1-1, R1-2):** schema-valid numbers keep their exact value through decode and `json.Marshal`:
  - `cost_usd` `9007199254740993` (2^53+1, which a `float64` field rounds);
  - `cost_usd` `1e400`: **preserved exactly, not rejected**. The decoder accepts what the schema accepts (one representation, no schema drift, hostres ADR-0003 §2–§3), and a bound on costs would be a schema `maximum`, not a decoder rule;
  - `exit_code` at −2^63 and 2^63−1.
- **Defaults (R1-14):** an omitted optional property with a schema default comes back with that default. The test case is `hostres.session_ttl_s` → 300, which is not a zero value.
- **Explicit null (R1-3):** re-encoding a lease request emits `"wait_timeout_s": null`, and omitting the member is rejected.

  The only objects exempt from the unknown-member and case rows are stage result bodies (`openObjects`: the schema is the `$id` the record names, validated by FR-29); the role map keys of config (`mapObjects`) are data, so case renaming skips them.

### Typed enums
For every string enum a registry message can carry outside `allOf`/`if`/`then`/`else`/`not`/`dependent*` (68 today, `reachableStringEnums`), package `contract` (or a subpackage other than `decode`) declares a named type whose string constants (`const X T = "v"` or `const X = T("v")`) are exactly the enum's values. Any type name. Hostres enums are typed in `contractv1/enum` and `contractv1/types`.

### Hostres leaf mapping
Every hostres `$id` a faro schema references (`https://hostres.invalid/contracts/v1/lease-request.schema.json`, `…/usage-summary.schema.json`) maps in the generated faro types to the hostres validator-free models leaf **`github.com/Shiftuia/hostres/contractv1/types`**, not to `contractv1`. That leaf's `go list -deps` closure is exactly `contractv1/enum` and `contractv1/types`, with no standard packages (hostres ADR-0003 §1). `contractv1` aliases every leaf type (`type X = types.X`), so reflection reports the leaf path either way.
- `TestHostresIDsMapToTypesLeaf`:
  - the type hostres `contractv1.Decoders` yields for each referenced schema lives in `contractv1/types`;
  - that type is reachable from a type a faro decoder returns;
  - no faro struct has the same JSON members (no mirror, X-10);
  - no reachable type lives in `contractv1` itself.
- Validation is not the leaf's job. faro's `contract/decode` validates faro messages, and it may import `contractv1`.

### Pure core
`TestCoreIsPure` bites from step 1 on:
- **Types.** `go list -deps ./contract` holds no `os`, `io/fs`, `net` (and below), `regexp`, `math/rand`, `reflect` or `*jsonschema*` package. Its only non-standard packages are faro's `contract` packages (`decode` excluded), `contractv1/types` and `contractv1/enum`, and it must contain `contractv1/types`.
- **Core.** `go list -deps ./core/...` lists at least one `core` package. Its closure is limited to the ADR-0001 §1 allowlist for core:
  - faro `core/*`;
  - `contract`, with the closure above;
  - the standard library without `os` (and below), `io/fs`, `net` (and below), `database`, `math/rand`, `crypto/rand` and `regexp`. So no `fmt` and no `encoding/json`, which pull in `os`.
- **Core files.** Non-test core files import none of the `contract` bans above directly. They use package `time` only through the symbol allowlist `coreTimeSymbols` (R1-9, tightened by R2-3):
  - allowed: types, units, month and weekday constants, the layout constants, `UTC`, `FixedZone` and `ParseDuration`;
  - allowed only with an explicit `time.UTC` as the location argument: `time.Date(…, time.UTC)` and `time.ParseInLocation(layout, s, time.UTC)`;
  - refused: `Now`, timers, `LoadLocation`, `Local`, `Unix`, `UnixMilli`, `UnixMicro`, `Parse`, any selector named `Local` (the call `t.Local()` and the method value `t.Local`), and a dot import. The reason: `Unix*` return Local-zone times, and `Parse` uses Local when the offset matches it. Initialising Local reads `$TZ` and `/etc/localtime`, which is filesystem access (NFR-6) and makes output host-dependent (NFR-8, NFR-12).

  The check resolves aliases. `TestTimeCheckCatchesForbiddenUses` holds the negative and positive cases.

## Tests and the spec each pins
| test | file | spec |
|---|---|---|
| `TestRegistryCoversTheContract` | contract_test.go | ADR-0003 §5, §8; NFR-2; brief (registry) |
| `TestExamplesAreWellFormed` | contract_test.go | contracts/README.md (examples); check 3 |
| `TestValidDocumentsDecodeAndRoundTrip` | contract_test.go | ADR-0003 §8; NFR-2; NFR-4; brief (round trip) |
| `TestInvalidExamplesRejected` | contract_test.go | ADR-0003 §8; NFR-4; check 3 |
| `TestPayloadsDecodeByKind` | contract_test.go | ADR-0003 §5; F-27; 0001_init.sql `-- schema:` |
| `TestHostresIDsMapToTypesLeaf` | contract_test.go | brief f3-01a2 (hostres `$id`s → `contractv1/types`); ADR-0003 §11; X-10; NFR-6 |
| `TestUnknownMembersRejectedAtEveryDepth` | strict_test.go | NFR-4; contracts/README.md (unknown field = error) |
| `TestMemberNamesAreCaseSensitive` | strict_test.go | NFR-4; hostres review 0005 |
| `TestUnknownEnumValuesRejected` | strict_test.go | NFR-4; NFR-7 |
| `TestEveryIntegerIsBoundedAndIntegral` | strict_test.go | brief (`maximum` on every integer); NFR-4 |
| `TestFormatAndBoundViolationsRejected` | strict_test.go | check 3 (formats); NFR-4; NFR-19 |
| `TestFaroIdentitiesAreUUIDv7` | strict_test.go | NFR-20; brief (`uuidv7`); hostres review 0005 R-3 |
| `TestTimestampsAreUTC` | strict_test.go | common.v1 `timestamp`; NFR-12; check 3 |
| `TestInputMustBeOneJSONObject` | strict_test.go | NFR-4 |
| `TestDuplicateMembersRejected` | strict_test.go | brief (duplicate keys); hostres review 0006 |
| `TestInvalidTextRejected` | strict_test.go | brief (invalid UTF-8); hostres review 0006 |
| `TestLongNumberLiteralsRejected` | strict_test.go | brief (≤ 32-byte literals); hostres ADR-0003 §3 |
| `TestMessageSizeCap` | strict_test.go | brief (1 MiB cap, lowerable only) |
| `TestErrorMessagesAreBounded` | strict_test.go | brief (≤ 256-byte errors) |
| `TestSchemasCompile` | schema_rules_test.go | check 1; ADR-0003 §1; NFR-19 |
| `TestEveryRefResolves` | schema_rules_test.go | check 2 |
| `TestNoRegexKeyword` | schema_rules_test.go | NFR-19; check 1; review 0005 R1-13 |
| `TestSchemaFormatsAreKnown` | schema_rules_test.go | check 3; NFR-19 |
| `TestIdentitiesAreUUIDv7InTheSchema` | schema_rules_test.go | NFR-20; brief (`uuidv7`) |
| `TestEveryIntegerHasMaximum` | schema_rules_test.go | brief (`maximum` on every integer) |
| `TestNoFuturePhaseMachinery` | schema_rules_test.go | NFR-23; ADR-0003 §2; check 1 |
| `TestOpenAPIRefsResolve` | openapi_test.go | check 8; ADR-0002 §6; phase-3-slice (11 operations); review 0005 R1-8 |
| `TestOpenAPIParserCatchesMalformedAndQuotedRefs` | openapi_test.go | review 0005 R1-8 |
| `TestAgentFacingProfile` | schema_rules_test.go | check 5; ADR-0003 §4 |
| `TestWireCopies` | schema_rules_test.go | brief (wire copy); ADR-0003 §4 |
| `TestWorkTypeGraphRules`, `TestWorkTypeGraphRulesBite` | worktype_test.go | check 4; ADR-0003 §9 |
| `TestMigrationLoadsAndMatchesTheContract` | ddl_test.go | check 6; ADR-0003 §10; brief (DDL markers) |
| `TestMigrationDownDropsEverything` | ddl_test.go | check 6 |
| `TestQueriesCompile` | ddl_test.go | check 7 |
| `TestPinFile` | pin_test.go | ADR-0003 §11; brief f3-01c addendum; D-130 (pin `397845d`, tag `v0.6.0`); check 9 |
| `TestHostresModuleIsPinned` | pin_test.go | brief (go.mod require pinned) |
| `TestVendoredEqualsPinnedModule` | pin_test.go | brief (pin both ways, byte for byte); check 9 |
| `TestHostresFixturesStrictAgainstThePin` | pin_test.go | check 9 |
| `TestProjectionEnumsFollowThePin` | pin_test.go | check 9; contracts/README.md (received) |
| `TestOutboundLeaseRequests` | pin_test.go | check 9 (outbound); ADR-0001 §9 |
| `TestInboundProjections` | pin_test.go | check 9 (inbound); ADR-0001 §9; G-10 |
| `TestNoGoFileImportsRegexp` | source_test.go | NFR-19 |
| `TestSchemaEnumsAreTypedConstants` | source_test.go | NFR-7; ADR-0003 §5 |
| `TestContractTypesCarryNoValidator` | source_test.go | ADR-0001 §1; NFR-6 |
| `TestDecoderIsASchemaValidatorThatRefusesRegex` | source_test.go | brief (schema validator, refusing engine); ADR-0003 §7 |
| `TestCoreIsPure` | source_test.go | NFR-6; ADR-0001 §1–§2; brief f3-01a (`go list -deps`); brief f3-01a2 (bites in step 1) |
| `TestGoModule`, `TestMakeTargets`, `TestGeneratorIsPinned` | tooling_test.go | brief (module, `make contracts`); ADR-0003 §7 |
| `TestCheckScriptRunsStepsInOrder` | tooling_test.go | NFR-2; NFR-7 |
| `TestLintConfig`, `TestArchLintConfig` | tooling_test.go | ADR-0001 §1; NFR-6; NFR-19 |
| `TestContractPackageHasGeneratedCode`, `TestGeneratedCodeIsCurrent` | tooling_test.go | NFR-2; brief (zero generator warnings) |
| `TestValidatorRetired` | tooling_test.go | brief (validator deleted); ADR-0003 §9 |
| `TestExhaustiveIgnoresDefault` | lint_fixture_test.go | review 0005 R1-5; NFR-7; FR-14 |
| `TestPayloadRegistryEqualsSchemaKinds` | payload_registry_test.go | review 0005 R1-6; ADR-0003 §5 |
| `TestHostresCheckoutDrift` | drift_test.go | review 0005 R1-12; ADR-0003 §11; check 9 |
| `TestTimeCheckCatchesForbiddenUses` | source_test.go | review 0005 R1-9; review 0006 R2-3; NFR-6; NFR-8 |
| `TestEndpointFormatOnDisk`, `TestDecoderCompilesTheSchemasOnDisk` | review0006_test.go | review 0006 R2-1; NFR-2 |
| `TestLintConfigHasNoRegexExclusions` | review0006_test.go | review 0006 R2-2; NFR-19 |
| `TestNumberFieldsAreDecimal` | review0006_test.go | review 0006 R2-4; review 0005 R1-1 |
| `TestNumbersRoundTripExactly` | review0005_test.go | review 0005 R1-1, R1-2 |
| `TestExitCodeSignedRange` | review0005_test.go | review 0005 R1-2 |
| `TestEndpointForms` | review0005_test.go | review 0005 R1-4; check 3 (uri) |
| `TestDateTimeYearBounds` | review0005_test.go | review 0005 R1-14; check 3 |
| `TestNoDefaultOnARequiredProperty`, `TestDefaultAppliedToOmittedOptional` | review0005_test.go | review 0005 R1-14; FR-75 |
| `TestLeaseRequestKeepsExplicitNull` | review0005_test.go | review 0005 R1-3; ADR-0001 §9 |

## `validate_contracts.py` → tests (AC-1)
| check of the script | tests |
|---|---|
| 1. valid 2020-12 schemas, `$id` = `faro/<stem>`; no `pattern`/`patternProperties` under contracts/ (vendored included) or config/; no future-phase machinery | `TestSchemasCompile`, `TestNoRegexKeyword`, `TestNoFuturePhaseMachinery` |
| 2. every `$ref` resolves | `TestEveryRefResolves`, `TestSchemasCompile` |
| 3. examples valid or rejected as declared; variants are merge patches over a valid base; formats date-time, uuid, uri, hostname by structure | `TestExamplesAreWellFormed`, `TestValidDocumentsDecodeAndRoundTrip`, `TestInvalidExamplesRejected`, `TestFormatAndBoundViolationsRejected`, `TestTimestampsAreUTC`, `TestFaroIdentitiesAreUUIDv7`, `TestSchemaFormatsAreKnown` |
| 4. work types pass the schema and the loader graph rules; aliases unique | `TestValidDocumentsDecodeAndRoundTrip` (config/work-types), `TestWorkTypeGraphRules`, `TestWorkTypeGraphRulesBite` |
| 5. agent-facing schemas inside the claude/codex subset | `TestAgentFacingProfile`, `TestWireCopies` |
| 6. migration loads; every IN list has an `-- enum:` marker equal to its schema enum; JSON columns name a schema; enum columns checked everywhere; integrity; Down drops everything | `TestMigrationLoadsAndMatchesTheContract`, `TestMigrationDownDropsEverything` |
| 7. db/queries compile against the schema | `TestQueriesCompile` |
| 8. api.v1.yaml parses and its `$ref`s resolve | `TestOpenAPIRefsResolve`, `TestOpenAPIParserCatchesMalformedAndQuotedRefs` (YAML parser, R1-8) |
| 9. hostres pin both ways: vendored = PIN.json = hostres `contracts/v1`; fixtures strict; outbound requests; inbound projections incl. unknown values; projection enums = pin + unknown | `TestPinFile`, `TestHostresModuleIsPinned`, `TestVendoredEqualsPinnedModule`, `TestHostresFixturesStrictAgainstThePin`, `TestOutboundLeaseRequests`, `TestInboundProjections`, `TestProjectionEnumsFollowThePin`, `TestHostresCheckoutDrift` (checkout compare, R1-12) |

The hostres comparison differs from the script, and is stricter:
- the offline pin test always runs, because it reads the pinned module from the module cache;
- it compares against the **pinned commit**, not against whatever is checked out;
- `TestHostresCheckoutDrift` keeps the script's checkout signal (R1-12): when a checkout exists, a difference at the pinned commit fails, and drift at HEAD is a skip with a message.

`TestNoRegexKeyword` walks all of `contracts/` and `config/` recursively, `examples/` included, as the script did (R1-13).

Every mutation row (enum, format and bound, unknown member, case, integer, uuidv7, timestamp) was checked against the schemas before commit with draft 2020-12, the script's structural formats plus `uuidv7`, `maximum` added to every integer, and hostres at `e575bf7`, whose `contracts/` are byte-identical to `5c7331f` and `9b0b43d` (`git diff e575bf7 9b0b43d -- contracts/` is empty). So no row asks for more than the contract says once step 1 lands.

## State at the 1a commit (historical)
On the 1a tree, with a scratch module that only stubs the packages, these already passed: `TestSchemasCompile`, `TestEveryRefResolves`, `TestNoRegexKeyword`, `TestSchemaFormatsAreKnown`, `TestNoFuturePhaseMachinery`, `TestOpenAPIRefsResolve`, `TestAgentFacingProfile`, `TestExamplesAreWellFormed`, the work-type, migration and query tests, and `TestProjectionEnumsFollowThePin`. The rest fail until step 1 is implemented: `TestPinFile` and `TestVendoredEqualsPinnedModule` until the re-pin, `TestIdentitiesAreUUIDv7InTheSchema` and `TestEveryIntegerHasMaximum` until the contract changes, and everything that needs the module, the registry or the tooling.

## Expected to fail until the implementation follows verification 0006 (amendment 1e)
At this commit, against implementation `89ccfae`:
- **Compile first.** The package does not compile until `contract/decode` exports `SchemaDocuments() map[string]any` (R2-1). Until then, every test fails.
- **After that**, measured with a scratch overlay that stubs `SchemaDocuments` to return nil, 67 of 71 tests pass and these 4 fail:

| test | finding | what must change |
|---|---|---|
| `TestEndpointFormatOnDisk` | R2-1 | `"format": "faro-endpoint"` in `contracts/common.v1.json#/$defs/endpoint` |
| `TestDecoderCompilesTheSchemasOnDisk` | R2-1 | delete the in-memory `format` rewrite, and export `SchemaDocuments` |
| `TestLintConfigHasNoRegexExclusions` | R2-2 | remove the `exclusions.rules` block from `.golangci.yml`. `walkYAML` is exhaustive now, so no exclusion is needed |
| `TestCheckScriptRunsStepsInOrder` | R2-11 | exempt untracked `_test.go` in the `check.sh` untracked check |

`TestTimeCheckCatchesForbiddenUses` and `TestNumberFieldsAreDecimal` already pass on `89ccfae`: today's core is a root package, and `cost_usd` is already `Decimal`.

## History: expected failures of amendment 1c (review 0005)
At the 1c commit, against implementation `3c5e7e5`:
- **Compile first.** The package does not compile until `go.mod` requires `gopkg.in/yaml.v3` (R1-8). Until then, every test fails.
- **After that** (measured with a scratch `go.mod` overlay that adds the require), 54 of 67 tests pass and these 13 fail:

| test | finding | what must change |
|---|---|---|
| `TestNumbersRoundTripExactly` | R1-1 | `cost_usd` rows only: keep the exact decimal (2^53+1, 1e400) |
| `TestExitCodeSignedRange` | R1-2 | `minimum` −2^63 on both `exit_code`s |
| `TestLeaseRequestKeepsExplicitNull` | R1-3 | restore `required: ["wait_timeout_s"]`; hostres step 3k fixes the `omitzero` tag; then re-pin |
| `TestEndpointForms` | R1-4 | a faro endpoint check |
| `TestExhaustiveIgnoresDefault`, `TestLintConfig` | R1-5 | `default-signifies-exhaustive: false` |
| `TestPayloadRegistryEqualsSchemaKinds` | R1-6 | generate the kind → payload table (`contract/decode/registry.go` names kinds by hand) |
| `TestCheckScriptRunsStepsInOrder` | R1-7 | an untracked-output check in `scripts/check.sh` |
| `TestDateTimeYearBounds` | R1-14 | reject year 0000 |
| `TestPinFile`, `TestHostresModuleIsPinned` | R1-3 (re-pin) | `PIN.json` commit and the `go.mod` require moved to hostres `9b0b43d`; superseded by D-130 (now `397845d`, `v0.6.0`) |
| `TestNoDefaultOnARequiredProperty`, `TestDefaultAppliedToOmittedOptional` | R1-14 | make `hostres.session_ttl_s` optional (default 300), and apply defaults |

The new tests that already pass on `3c5e7e5`: `TestOpenAPIRefsResolve` (YAML), `TestOpenAPIParserCatchesMalformedAndQuotedRefs`, `TestNoRegexKeyword` (recursive), `TestHostresCheckoutDrift`, `TestTimeCheckCatchesForbiddenUses`, `TestCoreIsPure` and `TestGeneratedCodeIsCurrent` (tracked baseline).

hostres step 3k landed as `9b0b43d` (it drops `omitzero` on nullable pointer fields; `contracts/` unchanged), and the pin moved there in this amendment. So `TestPinFile` and `TestHostresModuleIsPinned` also fail until `PIN.json` and `go.mod` name `9b0b43d`. The vendored files and their sha256s stay as they are.

## Amendments
- **1a2, hostres types leaf (brief `docs/archive/plan/f3-01a2-repin-leaf.md`).** This resolves the conflict raised in 1a: with hostres `$id`s mapped to `contractv1`, the core's closure would hold `jsonschema/v6`, `os`, `regexp` and `math/rand`. hostres main `5c7331f` adds the validator-free leaf `contractv1/types`. Changes:
  - the pin moves to `5c7331f`;
  - `TestHostresIDsMapToContractv1` becomes `TestHostresIDsMapToTypesLeaf`, and decoded hostres types must live in `contractv1/types`;
  - `contract` may not import `contractv1` or `reflect`;
  - `TestCoreIsPure` now also checks the closure of `./contract`, so it bites in step 1, and limits the core's closure to the ADR-0001 allowlist.
- **1c, code review 0005 (brief `docs/archive/plan/f3-01c-acceptance-amend.md`).** Test-side findings:
  - R1-7: tracked-only regeneration baseline, required outputs, the untracked check in `check.sh`;
  - R1-8: a YAML parser, with malformed and quoted-`$ref` cases;
  - R1-12: the checkout-drift test;
  - R1-13: a recursive regex scan;
  - R1-14: year bounds and a nonzero default.

  Tests for implementation findings: R1-1, R1-2, R1-3, R1-4, R1-5 (a lint fixture), R1-6 and R1-9 (a `time` allowlist). No existing test was weakened. `TestOpenAPIRefsResolve` moved to `openapi_test.go`.
- **1e, verification 0006 (brief `docs/archive/plan/f3-01e-acceptance-amend.md`):**
  - R2-1: `faro-endpoint` joins `knownFormats`; the format must be on disk; the decoder compiles the schemas as they are on disk (`SchemaDocuments`, plus an AST guard);
  - R2-2: the `walkYAML` switch covers `ScalarNode` and `AliasNode`, and `.golangci.yml` may have no regex exclusions;
  - R2-3: the core `time` allowlist drops everything that resolves Local, and `Date` and `ParseInLocation` need `time.UTC`;
  - R2-4: every `type: number` node maps to `contract.Decimal`, computed from the schemas;
  - R2-11: `check.sh` exempts untracked tests, like the regeneration test;
  - R2-8 nit: the YAML regex scan's property-name suffix is ` > properties`.

## Not covered here
- The `x-faro-semantic-rules` (hex SHAs, absolute paths, question iff blocked, …): Go semantic checks of the steps that own those values; the script did not check them either.
- The runtime inbound projection (leases, step 7). The tests model the ADR-0001 §9 rule themselves, as the script did.
- Validation of a stage result body against the schema its record names (FR-29, steps 8–9).
