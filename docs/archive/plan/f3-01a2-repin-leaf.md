> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2 and docs/status.md.

# Ф3 step 1a-2: re-pin to the hostres types leaf (test author run)

You wrote `acceptance/step1/`. Work on branch `f3-step1` in this worktree and change **only `acceptance/step1/`**.

The conflict you raised in 1a is resolved. hostres main **`5c7331f`** adds `github.com/Shiftuia/hostres/contractv1/types`, a validator-free leaf: `go list -deps` gives exactly `contractv1/enum` and `contractv1/types`, with no std. `contractv1` keeps type aliases of it. Read `~/dev/hostres/docs/adr/0003-codegen.md` and `~/dev/hostres/contractv1/types/`.

Update the tests:
- The pin moves to `5c7331f` (the full SHA is in `git -C ~/dev/hostres rev-parse 5c7331f`).
- Faro's hostres `$id`s map to **`contractv1/types`**, not to `contractv1`. Decoding faro messages stays in faro's `contract/decode`, which may import hostres `contractv1` for validation.
- `TestCoreIsPure` must already **bite in step 1**:
  - the closure of `contract` (types only) contains no `os`, `io/fs`, `net/...`, `regexp`, `math/rand`, `jsonschema` or `reflect`;
  - the closure of `core/...` is limited to the allowlist ADR-0001 gives for core, plus `contract`.
- Update the README and the REPORT.

Acceptance:
- **AC-1:** only `acceptance/step1/` changed.
- **AC-2:** the README states the leaf mapping.
- **AC-3:** pushed on `f3-step1`.
