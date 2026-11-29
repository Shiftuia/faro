# Spec 0006k acceptance (`f3-kfix`)

Pins AC-1..AC-5 of `specs/0006k-minor-defects.md` (known defects K-3, K-4, K-5, K-8). Fixtures use temporary SQLite databases, temp dirs and injected clocks; nothing here runs `make check`.

| AC | Defect | Tests |
|---|---|---|
| AC-1 | K-3 | `TestWallBudgetControlLoads`, `TestWallBudgetAtMaximumLoads` (604800 loads for S, M, L), `TestWallBudgetAboveMaximumRejected` (604801, 1209600 and 2^31 rejected for each of S, M, L; the error names `wall_budget_s`) |
| AC-2 | K-4 | `TestStartJobNilAcceptanceIsEmptyArray` (nil and empty slice marshal as `[]`, job decodes as `faro/job.v1`, task spec untouched), `TestStartJobAcceptanceCopiedWithoutAliasing` (copy unchanged, no aliasing either way) |
| AC-3 | K-5 | `TestNegativeZeroCostRecordedAsZero` (`-0`, `-0.0`, `-0e3`: recorded `"0"`, run record identical to the `"0"` run, rows pass the `invocations` CHECKs), `TestCostCanonicalisationOnlyTouchesNegativeZero` (canonical and null costs untouched, only the `-0` row changes, genuinely negative costs stay invalid) |
| AC-4 | K-5 | `TestOverLongCostIsProtocolError` (typed core: 33 chars and longer give `protocol_error`, valid rows and transcript kept, 32 chars kept), `TestSubmitOverLongCost` (`Engine.Submit`: 33 chars still refused as `schema_invalid` by the strict decode, nothing committed, run stays `running`; 32 chars kept) |
| AC-5 | K-8 | `TestCheckScriptPrintsHostresDrift` (string scan of `scripts/check.sh`) |
