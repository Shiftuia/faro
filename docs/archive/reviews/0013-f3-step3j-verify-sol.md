> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/exotic-failures.md.

<!-- Verification of fix 3j by Codex gpt-6.2-sol (primary), 27.11. -->

Reviewed `fe7cc9f..d5066b7`. The original reversed-offset, embedded-NUL, and unsafe timeout cases are covered by the fixes. The broader 3j requirements still have gaps that can silently lose usage, lose a delivery reference, or admit a retry on the wrong account.

### Merge findings under D-107

- **Exotic · silent accounting loss.** Change only `cost_usd` in the valid invocation fixture to JSON `-0`. The schema accepts it as zero, and the migration stores the row with all 12,000 input and 3,400 output tokens. The new validator rejects every leading minus sign, so core drops the valid row and settles as `protocol_error`. The failure gate surfaces the protocol error while the usage totals silently omit the invocation. [Cost validator](core/task/validate.go:689) · [Usage query](db/queries/read_api.sql:43)
- **Exotic · silent delivery reference loss.** A valid 472-character path and 40-character commit produce a 513-character `path@sha`. Core marks the task delivered and writes `delivery_ref:null` to both outcomes. The delivery schema permits paths up to 512 characters, and the existing acceptance fixture explicitly expects the null outcome above the join limit. This conflicts with the 3j requirement to preserve the reference when both components are present. [Delivery validation](core/task/validate.go:963) · [Outcome construction](core/task/ended.go:318) · [Acceptance fixture](acceptance/step3/review0010_persistence_test.go:216)
- **Exotic · silent wrong-account admission.** The retry guard checks the previous slice row and omits the attempt number. Take two transient failures on account A, with the second opening a failure gate. A human retry starts attempt 3 on B, and a transient failure creates backoff attempt 4. Reload with attempts 2 and 3 missing. Attempt 1 qualifies as the predecessor, so core can issue `start_job` on A for a retry pinned to B. [Retry guard](core/task/apply.go:477) · [Retry policy](docs/adr/0001-faro-architecture.md:81)
- **Realistic · major contract mismatch.** With `decision_auto_default` enabled, core accepts the fixed `cancel` default only outside the agent’s offered options. The generated agent-facing contract still says the default must be one of those options. An agent following that rule can open an untimed gate or submit an invalid result. The new acceptance case supplies the core-only exception directly. [Agent-facing contract](contracts/wire/result.research.v1.json:6) · [Decision guard](core/task/ended.go:419) · [Timeout fixture](acceptance/step3/review0010_policy_test.go:158)

### Review 0012 disposition

Paired IDs are 0010 / 0011.

| Item | Status | Evidence |
|---|---|---|
| M1 · accounting loss | **Partial** | Reversed offsets preserve valid invocations. A valid invocation with `cost_usd:-0` still loses its usage. |
| M2 · delivery reference | **Partial** | Embedded NUL takes `invalid_output`. The over-limit join still produces a successful delivery with a null reference. |
| M3 · timed default | **Fixed** | Generation rejects a resume effect or a required answer value for timed defaults. Core independently checks that the system answer stops the task. |
| R5-1 / R5-1 | **Fixed** | Typed invalid UTF-8 in research Markdown takes `invalid_output` on intake and fails closed on reload. |
| R5-2 / — | **Fixed** | Vault admission requires the `second-brain` lease and a null route. |
| R5-3 / R5-3 | **Partial** | The reported attempt-2 case fails closed. A gap with an older qualifying row can still admit the wrong route. |
| R5-4 / R5-5 | **Fixed** | Both hostres event orders compare lease and session. A resolved null reference closes the first-observation window. |
| R5-5 / — | **Fixed under 3j policy** | Unoffered defaults are rejected, with the explicit enabled-policy exception for the generated stopping default. |
| R5-6 / — | **Fixed** | A relative transcript path is dropped, valid invocations survive, and the test commits the terminal projection against the real migration. |
| R5-7 / R5-2 | **Fixed** | The question and submitted-title NUL counterexamples both fail at the boundary. |
| R5-8 / — | **Fixed** | Resume uses the answer’s writer sequence and timestamp for queue entry. |
| R5-9 / — | **Fixed in core, partial in store** | Core preserves nanosecond precision. The pre-existing `NextDeadline` query still returns `NULL` for a retry one nanosecond after a whole-second `now`. The store step owns that query. [NextDeadline](db/queries/queue.sql:33) · [Step ownership](docs/phase-3-slice.md:53) |
| R5-10 / R5-7 | **Fixed** | The regenerated fixed policy supplies its own options and default. Its stopping timeout is exercised at the deadline. |
| R5-11 / — | **Fixed** | Supported typed slices and nested maps are deep-copied. |
| R5-12 / R5-8 | **Fixed for the reported Unicode bound** | Both outcomes preserve the exact join through 512 characters. The next-character case is the M2 residual. |
| R5-13 / — | **Fixed** | Duplicate decoded schema member names, including escaped spellings, fail during ingestion. |
| — / R5-4 | **Partial** | Core can time out under the enabled setting. The agent-facing contract still excludes the input needed to get there. |
| — / R5-6 | **Fixed** | The loader rejects invalid keys in the entry, stage IDs, and edge endpoints. |

### Acceptance

The diff preserves the previously applicable assertions. Moving the unoffered-`cancel` rejection to the disabled-policy case reflects the explicit 3j change. The original oracle false pass is **fixed**. Transcript and invocation data are checked independently, and the relative-path fixture exercises SQLite. One false pass remains in the new oracle. For conflicting rows with the same invocation number, it accepts either row even though D-109 requires discarding the ambiguity. The existing over-limit delivery assertion also enforces the opposite of the new 3j requirement. [Metadata oracle](acceptance/step3/oracle_test.go:853) · [D-109](docs/decisions.md:9)

Graph tools were unavailable, so I traced the source directly. `git diff --check` exited 0, the worktree was clean, and the schema and in-memory SQLite probes confirmed the bounds, signed-zero storage, and deadline counterexamples. The three `make check` passes are from the brief.

fix step needed