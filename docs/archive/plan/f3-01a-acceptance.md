> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2 and docs/status.md.

# Ф3 step 1a: acceptance tests for `0001-module-contracts` (test author run, tests only)

You write the **acceptance tests** for faro Ф3 step 1 (see `docs/phase-3-slice.md`, row 1). A separate run on a different model implements the step and **may not edit `acceptance/`**.

## Context
- hostres Ф2 steps 1–3 are done. The hostres Go module is `github.com/Shiftuia/hostres` at `~/dev/hostres` (main `e575bf7`); its contract types live in `github.com/Shiftuia/hostres/contractv1`.
- hostres contracts changed after faro's pin (`contracts/hostres/PIN.json`, `a7876d2`):
  - `format: uuidv7` on broker ids;
  - integer `maximum`s;
  - a required `ttl_s` in heartbeat-response.

  So step 1 **re-pins to hostres `e575bf7`**.
- Look at how hostres did its step 1 and copy what worked: `~/dev/hostres/acceptance/step1/`, `docs/adr/0003-codegen.md`, the `contractv1` decode design built on jsonschema/v6 with project formats, `scripts/check.sh`, and its reviews `docs/reviews/0005`–`0007`. Their lessons are binding here too:
  - a schema validator, not hand-written rules;
  - one representation (a token tree with `UseNumber`), rejecting duplicate keys and invalid UTF-8;
  - a 1 MiB cap that can only be lowered, and number literals of at most 32 bytes;
  - error messages of at most 256 bytes;
  - zero generator warnings;
  - `maximum` on every integer;
  - `uuidv7` for faro ids;
  - a refusing regexp engine.

## Read (faro)
- `docs/phase-3-slice.md`
- `docs/adr/0001`–`0004`
- `docs/PROJECT_SPEC.md` (the NFRs)
- `contracts/` and `contracts/README.md`
- `contracts/hostres/PIN.json`
- `db/migrations/0001_init.sql`
- `scripts/validate_contracts.py`: this is what step 1 replaces. Your Go tests must cover everything it checks.
- `docs/acceptance-scenarios.md`

## Step 1 delivers (your tests define "done")
- A Go module `github.com/Shiftuia/faro` (Go 1.27) and a lint config:
  - `exhaustive`;
  - no `regexp` anywhere in our packages, including tests (an AST test, as in hostres);
  - `go-arch-lint` layer rules from ADR-0001: core imports no IO, no clock, no DB, no network;
  - core import bans tested with `go list -deps`, as hostres does for `policy`.
- `make contracts`:
  - go-jsonschema types for faro's schemas;
  - hostres `$id`s map to `github.com/Shiftuia/hostres/contractv1` (a `go.mod` require pinned to the hostres commit; a pseudo-version is fine);
  - the wire copy of `result.research`;
  - a strict decoder registry like hostres's.
- Go tests that replace `validate_contracts.py`:
  - schemas compile;
  - every example round-trips, and every invalid example is rejected;
  - no `pattern`;
  - the DDL markers and enums equal the contract enums;
  - **the pin is checked both ways**: the vendored hostres contracts equal the hostres module's `contracts/v1` at the pinned commit, byte for byte.
- `validate_contracts.py` is deleted.

## Write, in `acceptance/step1/` only
- The tests, plus `README.md` defining the minimal interface: package paths, registry shape, make targets. Each test cites its NFR, FR or ADR §.
- Re-pinning the vendored hostres contracts and updating `PIN.json` is the implementer's job. Your tests must fail until that is done.

## Must not
- Write implementation code outside `acceptance/`.
- Use regex.
- Use the network at test time.

Work on branch **`f3-step1`** in this worktree, commit there, and push the branch. The orchestrator merges after implementation.

## Acceptance
- **AC-1:** every check of `validate_contracts.py` maps to a test (list the mapping in the README).
- **AC-2:** the README interface is defined.
- **AC-3:** the branch is pushed, and only `acceptance/step1/` changed.
