> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2 and docs/status.md.

# Ф3 step 1d: fix review 0005 (implementation run)

Work on branch `f3-step1` in this worktree. Inputs:
- `docs/reviews/0005-f3-step1-code-review.md` (R1-1…R1-15);
- the acceptance amendment `acceptance/step1/` (commits d69867f and bd870b1), plus its README/REPORT amendment section, which lists the tests that now fail.

**Do not edit `acceptance/`.** Each finding gets a row in `plan/f3-01d-fix-log.md`.

## Do
- **Re-pin hostres to `9b0b43db72c2b6e896b37ca4d0a9b3bd39f87d40`.** This covers the `go.mod` pseudo-version, re-vendored contracts and `PIN.json`.
  - Restore `required: ["wait_timeout_s"]` in `common.v1#/$defs/hostres_lease_request` (R1-3). hostres now marshals an explicit `null`.
  - Update `docs/adr/0005-codegen.md`, and point ADR-0003 at `PIN.json` (R1-12).
- **R1-1.** `cost_usd`: a validator-free model type that keeps the validated decimal literal exactly and marshals it as a JSON number. Keep the `contract` package's closure ban: no `encoding/json`, no `fmt`. For example, a named string type holding the literal, with the marshal handled in `contract/decode`.
- **R1-2.** Define one signed int64 range `$def` and reference it from both `exit_code` fields.
- **R1-4.** Add a faro endpoint check on `config.hostres.endpoint`: only the supported schemes and address forms (`unix:///abs/path`), as the tests pin.
- **R1-5.** In `.golangci.yml`, set `exhaustive` `default-signifies-exhaustive: false`. Fix the switches this breaks.
- **R1-6.** Generate the kind→payload registry table from the schemas in `internal/contractgen`. Generation fails on any mismatch.
- **R1-7.** `scripts/check.sh` checks tracked changes **and untracked outputs** immediately after `make contracts`.
- **R1-8.** Add `require gopkg.in/yaml.v3 v3.0.1`.
- **R1-9.** Keep core on the `time` allowlist the tests pin.
- **R1-10.** In the generator, read schemas with `UseNumber()` so `maximum` stays exact.
- **R1-11.** Escape input-derived segments first, cap each one at 64 bytes, then cap the whole message at 256 bytes.
- **R1-14.** Drop `session_ttl_s` from `required` in `config.v1` so its default applies, as the tests pin. Reject year `0000`.
- **R1-15.** Write `specs/0001-module-contracts.md`, one page with numbered acceptance criteria, including the `wait_timeout_s` wire decision.
- **R1-13.** No code change is needed unless a test demands one.

## Rules
Go only. No regex. `make check` three times in a row, after `go clean -testcache`.

## Acceptance
- **AC-1:** three green runs. Show the tails.
- **AC-2:** `git diff --stat $(cat BASE)..HEAD -- acceptance/` is empty. BASE = bd870b1.
- **AC-3:** a fix-log row for every R1-n.
- **AC-4:** pushed on `f3-step1`.
