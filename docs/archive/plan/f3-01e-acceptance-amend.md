> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2 and docs/status.md.

# Ф3 step 1e: acceptance amendment from verification 0006 (test author run)

Change only `acceptance/step1/`, on branch `f3-step1`. The input is `docs/reviews/0006-f3-step1-fix-verification.md`.

- **R2-1:** add `faro-endpoint` to `knownFormats`. Require `contracts/common.v1.json#/$defs/endpoint` to carry `"format": "faro-endpoint"` on disk. Add a test that the decoder does not rewrite schemas in memory: the compiled schema equals the on-disk bytes.
- **R2-2:** make the `yaml.Kind` switch in `walkYAML` exhaustive (`case yaml.ScalarNode, yaml.AliasNode:`). Add a test that `.golangci.yml` has no `exclusions.rules` with `path` or `text` (regex) values.
- **R2-3:** tighten the core `time` allowlist. Drop everything that resolves the Local zone (`Unix`, `UnixMilli`, `UnixMicro`, `Parse`, `.Local`, method values included). Keep `Date` with an explicit `time.UTC` argument and `ParseInLocation` with `time.UTC`, or whatever the pure core needs. Cite the reason.
- **R2-4:** test that every `"type": "number"` field maps to `contract.Decimal`, computed from the schemas and not from Go names.
- **R2-11:** align `check.sh` and the acceptance test on untracked `_test.go` files. Untracked generated outputs fail; untracked tests are exempt in both.

Update README and REPORT, list the tests that fail until the implementation follows, and push.
