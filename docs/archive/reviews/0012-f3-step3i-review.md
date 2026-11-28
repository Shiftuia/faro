> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/exotic-failures.md.

<!-- Pre-merge review of fix 3i by Codex gpt-6.2-astra (primary), 27.11. -->

I would hold the merge. A malformed transcript can erase valid invocation accounting, and a terminal report with a relative transcript path can still produce a `CloseRun` transaction that SQLite refuses to commit.

### New majors introduced by 3i

| D-107 tag | Finding |
|---|---|
| `exotic` · silent accounting loss | Change only the transcript offsets in the checked-in successful report to `2, 1`. Core correctly settles the run as `protocol_error`, but also deletes its valid invocation, including 12,000 input tokens, 3,400 output tokens, and $0.91. FR-72 computes usage exclusively from invocation rows. The failure gate reports a protocol error, while the usage totals silently lose the charge. Preserve independently valid invocations when discarding a bad transcript. [Terminal handler](core/task/ended.go:242) · [Usage query](db/queries/read_api.sql:43) |
| `exotic` · silent reference loss | A delivered body with `ref="notes/a\u0000b.md"` and a valid commit passes the new body validator. Core marks the task delivered and emits `delivery_ref:null` in both outcomes. The join fits the character limit and both components are present. Reject the embedded NUL on the `invalid_output` path before recording success. [Body validation](core/task/validate.go:785) · [Outcome construction](core/task/ended.go:319) |
| `exotic` · incorrect automatic resume | In the newly supported fixed-default decision policy, keep `default="cancel"` and change that option’s generated effect to `resume`. The generator accepts it. Core sets a deadline by option ID, accepts the system answer at the deadline, then requeues the task by effect. This violates the stopping-only timeout rule. Validate that a timed default has the `cancel` effect and can be answered without a human-supplied value. [Generator](internal/contractgen/main.go:1216) · [Deadline](core/task/ended.go:482) · [Answer effect](core/task/apply.go:333) |

### Disposition of all prior findings

Paired IDs refer to the same behavior in the two reviews.

| 0010 | 0011 | Status | D-107 tag | Evidence or remaining counterexample |
|---|---|---|---|---|
| R5-1 | R5-1 | **Partial** | `realistic` original, `exotic` residual | Missing fields, unknown nested enums, and inconsistent research questions now fail on input and reload. A direct typed caller can still supply `document_md` containing byte `0xff`. The validator accepts any Go string there, the run advances, and Go JSON serialization replaces the byte with U+FFFD. [Research validator](core/task/validate.go:687) |
| R5-2 | — | **Fixed** | `realistic` | A waiting vault delivery requires the `second-brain` lease and a null route before core issues `start_job`. [Admission guard](core/task/apply.go:412) |
| R5-3 | R5-3 | **Partial** | `realistic` original, `exotic` residual | Null predecessor routes and dangling `resumed_from` IDs fail closed. Remove the failed predecessor row from a transient retry’s loaded history, leaving execute attempt 2 with its `retry_after` and null `resumed_from`. At the deadline, `rIdx == 0` makes the retry unrestricted and account B is admitted. The retry still carries evidence that a predecessor is required. [Pin lookup](core/task/apply.go:474) |
| R5-4 | R5-5 | **Fixed** | `realistic` | Both event orders compare lease and session. A resolved null ref also closes the first-observation window. [Started guard](core/task/apply.go:519) · [Observation guard](core/task/ended.go:830) |
| R5-5 | — | **Fixed** | `realistic` | A blocked result offering only `continue` with default `cancel` takes `invalid_output`. Membership is checked against the agent’s own options. [Default check](core/task/validate.go:762) |
| R5-6 | — | **Partial** | `exotic` original, `realistic` residual | Duplicates and reversed offsets now settle. Change only `transcript.path` in the valid terminal fixture to `transcript.jsonl`, a plausible mix-up with the relative stdout/stderr paths in the same report. The wire schema accepts the string, the metadata guard accepts it, and core returns success with `CloseRun`. I confirmed SQLite rejects the row on `substr(transcript_path, 1, 1) = '/'`. [Metadata guard](core/task/validate.go:647) · [Store constraint](db/migrations/0001_init.sql:154) |
| R5-7 | R5-2 | **Fixed** | `exotic` | A NUL in decision question text takes `invalid_output` before gate creation. The broader persistence rule still has an intake gap. A submitted title `"\u0000Proceed"` passes core and fails SQLite’s title-length check, which I also confirmed in memory. [Question guard](core/task/ended.go:376) · [Task constraint](db/migrations/0001_init.sql:82) |
| R5-8 | — | **Fixed** | `realistic` | Resume records the answer’s writer seq and timestamp and preserves task creation identity. The test puts an equal-priority task between the original enqueue and resume. [Resume transition](core/task/apply.go:333) |
| R5-9 | — | **Fixed in core** | `exotic` | Wire and typed retry comparisons reject a tenth fractional digit and preserve a one-nanosecond difference. A separate `realistic`, pre-existing store issue remains. With `now=10:00:00Z` and the sole retry at `10:00:00.000000001Z` on the same date, the actual `NextDeadline` query returned `NULL` in memory because it compares text. [Wire bound](contract/decode/formats.go:61) · [Wake-up query](db/queries/queue.sql:38) |
| R5-10 | R5-7 | **Fixed for the reported mode** | `realistic` | Regenerating with `agent_default:false`, a fixed stopping `cancel`, and no agent options produces exactly the table’s options and default. The incorrect-effect variant is the separate new major above. [Fixed-policy branch](core/task/ended.go:420) |
| R5-11 | — | **Fixed** | `exotic` | Supported typed `[]string` and `[]map[string]any` bodies are copied, including the nested maps. The alias test now preserves those Go representations. [Copy implementation](core/task/types.go:329) |
| R5-12 | R5-8 | **Fixed for Unicode length** | `exotic` | Both outcomes preserve the exact multibyte join through 512 characters. The new embedded-NUL loss is reported separately above. [Boundary test](acceptance/step3/review0010_persistence_test.go:210) |
| R5-13 | — | **Fixed** | `exotic` | Schema ingestion checks decoded member names before map insertion. The raw fixtures cover both a duplicate option member and an escaped spelling of `$id`. [Generator ingestion](internal/contractgen/main.go:223) |
| — | R5-4 | **Partial** | `realistic` | A contract-valid blocked report can reach a system timeout in the regenerated fixed-policy build. With the checked-in policy and `decision_auto_default=true`, `options=[go], default=go` remains untimed, and `default=cancel` is invalid. This is the amendment’s explicit policy choice. The shipped flag alone still cannot produce the timeout described in 0011. [Checked-in policy](contracts/gate.v1.json:92) · [Regeneration test](acceptance/step3/review0010_policy_test.go:49) |
| — | R5-6 | **Fixed** | `realistic` | The loader rejects the consistently renamed `"ex ec"` graph and checks entry, stage IDs, and edge endpoints against the shared key rule. [Graph validation](core/graph/graph.go:37) |

### Acceptance amendment

**I found no required assertion removed by the acceptance commit. A wrong implementation can still pass.** The implementation commit did replace an old unit-test deadline assertion whose fixture used an unoffered `cancel` default. The regenerated-policy acceptance test retains a positive deadline case, including rejection before the deadline and cancellation at it. Its scope is the regenerated policy. [Changed unit test](core/task/task_test.go:237) · [Timeout assertions](acceptance/step3/review0010_policy_test.go:112)

The clearest false pass is already in the branch. The reversed-offset fixture supplies **two valid invocations**, but one malformed transcript makes the oracle skip comparison of **both** metadata fields. The implementation discards both invocations and passes. Separate the invocation and transcript assertions, and exercise the relative-path fixture against the migration. Those cases distinguish a persistable protocol failure, preserved accounting, and a transaction that cannot commit. [Fixture](acceptance/step3/review0010_persistence_test.go:148) · [Oracle](acceptance/step3/oracle_test.go:852)

I reviewed `origin/main..94c7354` from source because the graph tools were unavailable. `git diff --check` passed, the worktree was clean, and the SQLite probes used an in-memory database. The three passing `make check` runs are the independently verified runs supplied in the brief.

fix step needed