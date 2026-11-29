# Minor defects K-3 to K-9

Fixtures use temporary SQLite databases, temp dirs and injected clocks; nothing here runs `make check`. No schema or DDL change; only comment lines of generated code change (K-9).

| AC | Defect | Criterion and tests |
|---|---|---|
| AC-1 | K-3 | `config.Load` rejects `limits.wall_budget_s` `S`, `M` or `L` above 604800 (the pinned `max_hold_s` maximum) and names the field; exactly 604800 loads. `TestWallBudgetControlLoads`, `TestWallBudgetAtMaximumLoads`, `TestWallBudgetAboveMaximumRejected` (604801, 1209600 and 2^31 for each tier). |
| AC-2 | K-4 | A `start_job` for a spec with a nil `acceptance` slice marshals `agent.task.acceptance` as `[]` and decodes as `faro/job.v1`; a non-empty slice is copied without aliasing. `TestStartJobNilAcceptanceIsEmptyArray`, `TestStartJobAcceptanceCopiedWithoutAliasing`. |
| AC-3 | K-5 | A typed invocation `cost_usd` of `-0`, `-0.0` or `-0e3` is recorded as `"0"` with the same outcome as `"0"`, and the row passes the `invocations` checks; canonical and null costs are untouched and negative costs stay invalid. `TestNegativeZeroCostRecordedAsZero`, `TestCostCanonicalisationOnlyTouchesNegativeZero`. |
| AC-4 | K-5 | A typed `cost_usd` longer than 32 characters is invalid invocation metadata: the run ends `protocol_error`, other valid invocations and the transcript are kept; 32 characters are kept. Through `Engine.Submit` the strict decoder still refuses a longer number literal as `schema_invalid`, committing nothing. `TestOverLongCostIsProtocolError`, `TestSubmitOverLongCost`. |
| AC-5 | K-8 | `scripts/check.sh` runs `TestHostresCheckoutDrift` with `-v` and `-run` after `go test ./...`, prints its `DRIFT` line, and neither fails nor skips silently on drift (string scan). `TestCheckScriptPrintsHostresDrift`. |
| AC-6 | K-7 | The key rule (1..64 valid UTF-8 runes, no byte `<= 0x20` or `0x7f`) is written once; `core/task`'s generated `validKey` comes from it and `validContractKey` adds only the `<`/`>` ban. `TestKeyRuleHasOneHandwrittenSource` (exactly one `b <= 0x20 || b == 0x7f` test in non-generated files of `internal/contractgen` and `core/task`), `TestGeneratedValidKeyMatchesSource`, `TestContractKeyIsSharedRulePlusAngleBan`. |
| AC-7 | K-9 | A doc comment of `contract/types_gen.go` stripped of a generator marker is refilled to 80 columns with no short first line and stays attached to its declaration. `TestGeneratedDocCommentsRewrapped` (no `//` line over 83 columns unless one word: 83 is go-jsonschema's own wrap of untouched comments). |
