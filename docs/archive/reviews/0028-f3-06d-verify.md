> Historical, not authoritative. Step-6 round-2 verification by Codex gpt-6.2-sol (sasha), 29.11: 5/6 closed; finding-4 typed-wrapper case carried to step 7 (D-122).

Round 2 of 2 on `f3-step6` at `a61f760`. Findings 1, 2, 3, and 6 are closed. Finding 4 still has a terminal-report loss case.

**Rank 1 · Major · Finding 4 not closed.** Take an otherwise valid `stage_run.ended` report and put a `*contract.EventPayloadStageRunEndedResult` in `Payload["result"]`, with `Body["document_md"]` containing `\xff`. The generated type has the same JSON shape as the tested map. The UTF-8 scan catches the bad byte, but the recovery branch only accepts `map[string]any`. `Submit` returns nil after recording an unlinked `schema_invalid` rejection. The run stays `running`, its command stays dispatched, and valid usage from the report is lost. The simplest fix is to copy the generated result value or pointer, clear the copy’s body before marshalling, and reuse the existing `invalid_output` path. Pin the typed wrapper in the existing regression. [UTF-8 check](engine/text.go:16) · [Submit](engine/submit.go:27)

| Item | Verdict |
|---|---|
| 1 | **Closed.** Engine writes share one turn. Each scheduler decision samples time after `BEGIN IMMEDIATE`, including the idle evaluation that reads the next deadline. [Engine](engine/engine.go:120) |
| 2 | **Closed.** A successful maintenance report with the wrong subtype leaves the attempt available for the genuine result. [Report matching](engine/submit.go:197) |
| 3 | **Closed.** In-memory SQLite checks against the generated queries confirmed that rejected reports are excluded from maintenance health and task timelines and retained in the audit log. [Read queries](db/queries/read_api.sql:34) |
| 5 | **Recorded as X-20.** The serialized-size failure is documented with its replay and scheduling consequences. [Exotic failures](docs/exotic-failures.md:26) |
| 6 | **Closed.** The claim samples time inside its reservation and uses that sample for both eligibility and `dispatched_at`. [Dispatch claim](engine/engine.go:63) |
| D-122 simplification | **Closed.** Both aggregates receive the same derived-ID cursor directly, `notify.For` uses that cursor’s `Next`, and `task.IDFunc` is gone. [Aggregate calls](engine/apply.go:178) |

**Tests:** No meaningful weakening. The transaction-visibility assertions remain, and the timestamp check now pins each decision separately. The implementation commit leaves `acceptance/` untouched. `git diff --check` passed. The three existing `make check` logs show passing runs. I did not rerun the Go suite in this read-only review.

I found no other merge-blocking issue or silent corruption. The round cap leaves the remaining finding with Dima.

**fix step needed**