# Spec 0006k: Close minor defects K-3, K-4, K-5, K-7, K-8, K-9 (`f3-kfix`)

- **Phase / Step:** Ф3, between steps 6 and 7. Closes six entries of `docs/status.md` "Known defects".
- **References:** [docs/status.md](../docs/status.md) K-3, K-4, K-5, K-7, K-8, K-9; [docs/SPEC.md](../docs/SPEC.md); `contracts/config.v1.json`, `contracts/job.v1.json`, `contracts/hostres/v1/lease-request.schema.json`; `db/migrations/0001_init.sql` (`invocations.cost_usd`); D-122.
- **Kill metric / date:** `acceptance/kfix` and `make check` pass after `go clean -testcache` by 2026-12-05.

## Scope
The simplest fix for each defect (D-122). No schema or DDL change; only comment lines of generated code change (K-9). Not in scope: K-1 (fixed on `f3-step7`), K-2 (needs config apply wiring and a decision), K-6 (changes `stage-run.v1` and existing step-3 acceptance pins).

## Acceptance Criteria
- **AC-1 (K-3):** `config.Load` rejects a config whose `limits.wall_budget_s` `S`, `M` or `L` exceeds 604800, the `max_hold_s` maximum of the pinned hostres `lease-request` schema. A value of exactly 604800 loads. The error names the field.
- **AC-2 (K-4):** A `start_job` command built for an execute run whose task spec has a nil `acceptance` slice marshals `agent.task.acceptance` as `[]`, not `null`, and the result decodes as `faro/job.v1`'s spec where it applies. A non-empty slice is copied unchanged and does not alias the task's slice.
- **AC-3 (K-5, negative zero):** A typed `stage_run.ended` passed straight to `core/task` with an invocation `cost_usd` of `-0`, `-0.0` or `-0e3` records that invocation with `cost_usd` `"0"`. The run's outcome is the same as with `"0"`, and the stored record passes the `invocations` check on commit.
- **AC-4 (K-5, over-long):** A typed invocation whose `cost_usd` is longer than 32 characters counts as invalid invocation metadata. The run ends as `protocol_error`, and the other valid invocations and the transcript are kept. A `cost_usd` of exactly 32 characters is kept. Through `Engine.Submit` behaviour is unchanged: the strict decoder rejects any number literal over 32 bytes (`docs/ARCHITECTURE.md`, strict single-pass decode, D-105), so the whole report is still refused as `schema_invalid`, and a 32-character cost commits.
- **AC-5 (K-8):** `scripts/check.sh` runs `TestHostresCheckoutDrift` with `-v` after `go test ./...` and prints its `DRIFT` line when there is one. Drift still does not fail `make check`. The step order pinned by `TestCheckScriptRunsStepsInOrder` is unchanged.
- **AC-6 (K-7):** The key rule (1..64 valid UTF-8 runes, no byte `<= 0x20` or `0x7f`) is written once. `core/task`'s generated `validKey` is emitted from that single source, and contractgen's `validContractKey` calls the same function and adds only the `<`/`>` ban. `make contracts` leaves `core/task/research_constraints_gen.go` byte-identical.
- **AC-7 (K-9):** After a generator marker is stripped, its doc comment is refilled to 80 columns with no short first line, stays attached to its declaration (no blank line before it), and only comment lines change in `contract/types_gen.go`.
