# Spec 0001: Module, Contracts, Codegen, and Strict Decoding (`0001-module-contracts`)

- **Phase / Step:** Ф3 step 1 (`docs/phase-3-slice.md` row 1; hostres prerequisite H1)
- **References:** [ADR-0001](../docs/adr/0001-faro-architecture.md) §1–§2, §9; [ADR-0003](../docs/adr/0003-contracts-and-codegen.md); [ADR-0005](../docs/adr/0005-codegen.md); `docs/PROJECT_SPEC.md` (NFR-2, NFR-4, NFR-6, NFR-7, NFR-12, NFR-19, NFR-20, NFR-23)

## Scope
Stand up the `github.com/Shiftuia/faro` Go module, lint and architecture gates, deterministic code generation (`make contracts`), strict schema-driven decoder registry (`contract/decode`), and Go contract acceptance tests replacing the retired `scripts/validate_contracts.py`.

## Key Contract & Wire Decisions
| area | decision |
|---|---|
| Module & packages | `github.com/Shiftuia/faro` (Go 1.27.x), `go-jsonschema` pinned via `tool`, `github.com/Shiftuia/hostres` pinned in `go.mod` + `contracts/hostres/PIN.json` to `9b0b43db72c2b6e896b37ca4d0a9b3bd39f87d40` (no `replace`). |
| Validator-free models | `contract` holds generated Go types and typed string enums; imports only `github.com/Shiftuia/hostres/contractv1/types` (closure `{contract, contractv1/types, contractv1/enum}`, zero stdlib, no `encoding/json`, `fmt`, `os`, `reflect`, or validators). |
| Pure core | `core/` closure excludes `os`, `io/fs`, `net`, `database`, `math/rand`, `crypto/rand`, `regexp`; `time` usage restricted to pure UTC symbols (`coreTimeSymbols`, `Date`/`ParseInLocation` with `time.UTC` only; no `Now`, `LoadLocation`, `Local`, `Unix*`, `Parse`, timers). |
| `wait_timeout_s` wire shape | Faro narrows `hostres_lease_request` with `required: ["wait_timeout_s"]` and `type: "null"` (ADR-0001 §9). Omission is rejected; marshaling `contract.HostresLeaseRequest` (`= hostrestypes.LeaseRequest` at hostres `9b0b43d`) emits `"wait_timeout_s": null` explicitly. |
| Exact numbers | Every schema `"type": "number"` field maps to validator-free `contract.Decimal` (named string type with zero-import `MarshalJSON()` and `UnmarshalJSON()`) preserving schema-valid decimals verbatim (`9007199254740993`, `1e400`, `0.1`). Every integer has `maximum <= 2^63-1`; both `exit_code` fields reference `common.v1#/$defs/int64` (`-2^63..2^63-1`). |
| Strict decoding & formats | `contract/decode` compiles embedded draft 2020-12 schemas as stored on disk (`decode.SchemaDocuments()`) with `santhosh-tekuri/jsonschema/v6`, `AssertFormat()`, and a refusing `UseRegexpEngine`. Single-pass `UseNumber()` parser rejects duplicate keys, invalid UTF-8, lone surrogates, >32-byte number literals, >1 MiB inputs (lowerable only), and non-RFC 8259 trailing bytes. Structural checkers validate `uuid`, `uuidv7`, UTC-only `date-time` (years `0001..9999`, uppercase `T`/`Z`), `hostname`, RFC 3986 `uri`, and `faro-endpoint` (`unix:///abs/path` or `http://host:port`, declared on disk in `common.v1#/$defs/endpoint`). |
| Defaults & errors | Schema defaults apply post-validation (`config.v1` `hostres.session_ttl_s` is optional with default `300`; no required property has a default). Input-derived error segments are escaped first and capped at 64 bytes each (without splitting escape sequences or UTF-8 runes), and total error messages are capped at 256 bytes. |
| Generated registry & wire copy | `internal/contractgen` reads schemas with `UseNumber()`, generates `contract/types_gen.go`, `contract/decode/registry_gen.go` (kind→payload table checked for exact enum/def/type parity), and `contracts/wire/result.research.v1.json`. |

## Acceptance Criteria
- **AC-1:** `make -s contracts` runs offline with zero output and reproduces `contract/types_gen.go`, `contract/decode/registry_gen.go`, and `contracts/wire/result.research.v1.json` byte-for-byte from tracked files.
- **AC-2:** `scripts/check.sh` runs in order: `make contracts`, `git diff --exit-code`, untracked-output check (`git ls-files --others`), `go vet ./...`, `golangci-lint run`, `go-arch-lint check`, `CGO_ENABLED=0 go test ./...`.
- **AC-3:** `.golangci.yml` denies `regexp` (including tests), enforces core/contract import bans, and enables `exhaustive` with `default-signifies-exhaustive: false`. `.go-arch-lint.yml` encodes the ADR-0001 §1 dependency rules.
- **AC-4:** `contract/decode` registers all 52 required schema keys; event (19) and command (4) payload entries are generated from schemas (`registry_gen.go`), and generation fails on any kind/payload mismatch.
- **AC-5:** Every valid example and work-type declaration decodes to a distinct generated type, round-trips semantically, and re-decodes; every `*.invalid.json` example is rejected with an error ≤ 256 bytes.
- **AC-6:** Exact round-trip holds for `cost_usd` (`9007199254740993`, `1e400`, `0.1`) and `exit_code` (`-2^63`, `2^63-1`); out-of-range `exit_code`, unsupported `config.hostres.endpoint` forms, and year `0000` timestamps are rejected; omitted `hostres.session_ttl_s` decodes as `300`.
- **AC-7:** `hostres_lease_request` rejects missing `wait_timeout_s` and re-encodes with explicit `"wait_timeout_s": null`; vendored `contracts/hostres/v1/` matches `PIN.json` and the pinned hostres module `9b0b43d` byte-for-byte in both directions.
- **AC-8:** `go list -deps ./contract` and `go list -deps ./core/...` satisfy the pure closure rules; no `.go` file imports `regexp`; no JSON/YAML file under `contracts/` or `config/` uses `pattern`/`patternProperties`.
- **AC-9:** `scripts/validate_contracts.py` is deleted and replaced by Go acceptance tests covering all 9 checks (including YAML-parsed `api.v1.yaml`, DDL `-- enum:` parity, work-type graph rules, and hostres checkout drift).
- **AC-10:** Three consecutive `make check` runs after `go clean -testcache` pass cleanly.
