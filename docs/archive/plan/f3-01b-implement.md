> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2 and docs/status.md.

# Ф3 step 1b: implement `0001-module-contracts` (implementation run)

You implement faro Ф3 step 1 (`docs/phase-3-slice.md`, row 1). The acceptance tests are in `acceptance/step1/` and were written in a separate run. **Do not edit `acceptance/`.** If a test looks wrong, give the evidence in `questions` and implement everything else.

Work on branch **`f3-step1`** in this worktree. Commit and push only that branch, never `main`.

## Read first
- `acceptance/step1/README.md`. It is the interface: packages, registry, make targets, pins, the leaf mapping, the `validate_contracts.py` check mapping. `REPORT.md` too.
- `docs/adr/0001`–`0004`, `docs/PROJECT_SPEC.md` and `contracts/README.md`.
- hostres as the reference implementation of the same idea: `~/dev/hostres/` (`contractv1`, `contractv1/types`, `contractv1/enum`, `docs/adr/0003-codegen.md`, `Makefile`, `scripts/check.sh`, `.golangci.yml`, `.go-arch-lint.yml`). Reuse the patterns: go-jsonschema with `--only-models` through the `tool` directive, jsonschema/v6 against embedded schemas, a refusing regexp engine, project formats as byte loops, `readBounded`, the 32-byte number rule, and 256-byte error messages. Reviews `~/dev/hostres/docs/reviews/0005`–`0007` list the bugs to avoid.

## Deliver
- The Go module, `make contracts`, `make check`, lint configuration and arch-lint.
- Contract changes to `contracts/`:
  - `uuidv7`;
  - `maximum` on every integer;
  - re-vendor the hostres contracts at the pin;
  - update `PIN.json`;
  - the wire copy of `result.research`.

  The hostres dependency goes in `go.mod` as a pseudo-version at the pinned commit. The module is `github.com/Shiftuia/hostres`, a private GitHub repo. If `go mod download` cannot reach it, set `GOPRIVATE=github.com/Shiftuia/*`, which makes Go fetch it with git over the existing credentials. Never use a `replace` to a local path in the committed `go.mod`.
- The `contract` package (types only) and `contract/decode` (registry).
- Go tests that replace `scripts/validate_contracts.py`. Delete the script and every reference to it.
- `docs/adr/0005-codegen.md` (at most 50 lines): what was copied from hostres and what differs.

## Rules
- Go only. No regex. No cgo. Scratch goes only in `$TMPDIR`.
- `make check` passes **3 times in a row**.

## Acceptance
- **AC-1:** three green `make check` runs. Show the tails.
- **AC-2:** `git diff --stat $(cat BASE)..HEAD -- acceptance/` is empty, where BASE is this brief's commit.
- **AC-3:** `scripts/validate_contracts.py` is gone.
- **AC-4:** committed and pushed on `f3-step1`.
