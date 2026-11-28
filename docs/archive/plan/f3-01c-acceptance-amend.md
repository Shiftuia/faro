> Historical, not authoritative. Current: docs/ARCHITECTURE.md §2 and docs/status.md.

# Ф3 step 1c: acceptance amendment from review 0005 (test author run)

You wrote `acceptance/step1/`. Work on branch `f3-step1` in this worktree and change **only `acceptance/step1/`**.

Input: `docs/reviews/0005-f3-step1-code-review.md`. Some findings are about the tests themselves. Fix them:
- **R1-7.** The regeneration check must fail on a clean checkout when `contract/types_gen.go` or the wire copy is missing, or when either is untracked. Account for untracked outputs right after generation.
- **R1-8.** Parse `api.v1.yaml` with a real Go YAML parser (`go.yaml.in/yaml/v3` or `gopkg.in/yaml.v3`; the implementer adds it to `go.mod`). Walk the mapping nodes for operations, bodies and `$ref`. Add a malformed-document case and a quoted-`"$ref"` case.
- **R1-12.** Keep the offline pin test. Add a checkout-drift check that runs only when `~/dev/hostres` (or `$HOSTRES_CHECKOUT`) exists. It compares the vendored contracts with that checkout's `contracts/v1` at the pinned commit (use `git show`) and also reports drift at HEAD. Drift at HEAD is a **skip with a message**, not a failure.
- **R1-13.** Make the no-regex scan walk all of `contracts/` recursively, `examples/` included.
- **R1-14.** Add a boundary test for date-time year `0000` (rejected) and `0001` (accepted). Add a defaults test that uses a nonzero schema default on an omitted optional property.
- **Implementation-side findings that need a test:**
  - **R1-1:** exact round-trip of `cost_usd` `9007199254740993`; `1e400` is either rejected or preserved exactly, so pick one and cite the reason.
  - **R1-2:** an `exit_code` lower bound at int64 min, and one below it rejected.
  - **R1-4:** `config.hostres.endpoint` rejects `ftp://host/path` and `unix:relative`.
  - **R1-5:** a lint fixture proves that a switch with `default` still fails `exhaustive` when an enum value is missing.
  - **R1-6:** the registry entries equal the schema kinds, computed from the files.
  - **R1-9:** core may not call `time.LoadLocation`.
  - **R1-3:** a marshaled `hostres_lease_request` with `wait_timeout_s: nil` emits an explicit `null`. Restore `required: ["wait_timeout_s"]` as the expected schema state. The hostres side is being fixed in hostres step 3k; the re-pin follows.

Update the README and REPORT, and list the tests that fail until the implementation follows.

Acceptance:
- **AC-1:** only `acceptance/step1/` has changed.
- **AC-2:** a list of the tests that are expected to fail.
- **AC-3:** pushed on `f3-step1`. If the push is rejected, run `git pull --rebase` first.

## Update (orchestrator, after hostres 3k merged)
The hostres fix landed: main **`9b0b43db72c2b6e896b37ca4d0a9b3bd39f87d40`**. Move the acceptance pin (`hostresPin`) and its README and REPORT references to this commit.
