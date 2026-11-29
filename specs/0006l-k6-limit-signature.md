# Spec 0006l: Clear the limit signature on reclassification (K-6, `f3-k6`)

- **Phase / Step:** Ф3, between steps 6 and 7. Closes `docs/status.md` K-6.
- **References:** [docs/SPEC.md](../docs/SPEC.md) FR-39; `contracts/stage-run.v1.json` (`failure_signature`); `core/task/ended.go`; `acceptance/step3/review0007_test.go`, `review0008_test.go`; D-122.
- **Kill metric / date:** `acceptance/step3`, the new K-6 cases and `make check` pass after `go clean -testcache` by 2026-12-05.

## Scope
A `limit` failure without a future `resets_at` is reclassified as `protocol_error` (Rule 1, R3-5, R4-4). The worker's signature describes its limit error, not a protocol error, so it is dropped, exactly as on the existing metadata `protocol_error` path, which already passes no signature. A `protocol_error` always opens a failure gate at once, so FR-39's repeat check never reads it. No schema shape or DDL change: `failure_signature` is already nullable in `stage-run.v1` and optional in the gate context; only its description says when it is null.

## Acceptance Criteria
- **AC-1:** A `limit` failure with no `resets_at`, or with `resets_at` at or before the report's `ts`, ends the run as `failed/protocol_error` with `failure_signature` null, and opens a failure gate whose context has `failure_class: protocol_error` and no `failure_signature`.
- **AC-2:** A `limit` failure with `resets_at` after `ts` keeps `failure_class: limit` and the worker's signature on the run (unchanged behaviour), and retries.
- **AC-3:** A failure reported directly as `protocol_error`, or as any other class, keeps the worker's signature on the run and its gate (unchanged behaviour).
- **AC-4:** `contracts/stage-run.v1.json` describes `failure_signature` as null when the run did not fail, when the failure was reclassified, or when its metadata was invalid.
