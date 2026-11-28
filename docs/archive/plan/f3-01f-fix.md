> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2 and docs/status.md.

# Ф3 step 1f: close verification 0006 (implementation run)

Branch `f3-step1`, this worktree. Inputs: `docs/reviews/0006-f3-step1-fix-verification.md` and the acceptance amendment 1e, whose README/REPORT list the tests that currently fail. **Do not edit `acceptance/`.** Add one fix-log row per item to `plan/f3-01d-fix-log.md`.

## Fix
- **R2-1.** Put `"format": "faro-endpoint"` in `contracts/common.v1.json#/$defs/endpoint` on disk, and delete the in-memory schema rewrite. Export `decode.SchemaDocuments()` as the tests pin.
- **R2-2.** Remove the regex `exclusions.rules` from `.golangci.yml`. Lint must pass without it.
- **R2-3.** Make core comply with the narrowed `time` allowlist.
- **R2-4.** Map every `"type": "number"` field to `contract.Decimal`, driven by the schema type and not by Go names.
- **R2-6.** Give `Decimal` an `UnmarshalJSON` that preserves the literal. It must have zero imports, or the decoding must live in `contract/decode`.
- **R2-9, R2-10, R2-11.**
  - R2-9: remove the dead `float64` const case.
  - R2-10: truncation never splits an escape sequence.
  - R2-11: align `check.sh` with the test on untracked `_test.go` files.

## Acceptance
- **AC-1.** Run `go clean -testcache`, then `make check` three times in a row; all three are green.
- **AC-2.** `acceptance/` is unchanged.
- **AC-3.** Pushed on `f3-step1`.
