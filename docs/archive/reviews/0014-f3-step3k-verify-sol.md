> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3 and docs/exotic-failures.md.

<!-- Final verification of fix 3k by Codex gpt-6.2-sol (primary), 27.11. -->

Reviewed `7bd6fe2..1512d93`. The four counterexamples in review 0013 are fixed as reported. Two broader checks still fail: core rejects an ordinary decision result that satisfies the agent-facing contract, and a corrupt `resumed_from` link can silently admit a retry on the wrong account.

### Review 0013 disposition

| Finding | Status | Verification |
|---|---|---|
| Signed-zero accounting loss | **Fixed** · `exotic` | Decode canonicalizes `-0` and `-0.000e+2` to `0`. The typed validator also accepts signed zero, and the acceptance case checks the complete invocation and its usage. [Decoder](contract/decode/decode.go:472) |
| Oversized delivery reference | **Fixed** · `exotic` | A 471-character path preserves the full 512-character `path@sha` in both outcomes. A 472-character path takes `invalid_output` before success is recorded, including when the commit is null. [Acceptance](acceptance/step3/review0010_persistence_test.go:216) |
| Wrong-account retry with missing attempts | **Fixed** · `exotic` | Every `Apply` checks for a contiguous `1..N` sequence per stage before dispatch. That catches both missing middle attempts and a historical gap on a cancellation input. [Aggregate validation](core/task/validate.go:15) |
| Undocumented fixed `cancel` default | **Fixed for the shipped policy** · `realistic` | The wire contract describes the conditional exception, and acceptance exercises cancellation at the deadline. The supported fixed-policy variant still has a mismatch. [Wire contract](contracts/wire/result.research.v1.json:6) |

### General rules and new findings

- **Rule 1 fails · `realistic` major.** In the shipped timeout fixture, change the offered option ID from `go` to `continue research`, leaving `default_option: "cancel"` and auto-default enabled. Both JSON Schemas accept the result, and the wire description calls the ID opaque. Core rejects the space and opens an `invalid_output` failure gate instead of the requested decision gate. [Wire option ID](contracts/wire/result.research.v1.json:14) · [Core key check](core/task/ended.go:487)
- **Rules 2 and 3 hold within their stated bounds.** The delivery limit covers every valid non-null path and 40-character SHA. The aggregate check covers numeric gaps anywhere in a stage’s creation-ordered history. [Delivery schema](contracts/delivery.v1.json:12) · [Aggregate validation](core/task/validate.go:22)

### Exotic findings for the register

- **`exotic` · silent wrong-account admission.** Keep attempts `1..4` intact. Attempt 1 ran on A. Attempt 3 ran on B and hit a limit, creating retry 4. If retry 4’s stored `resumed_from` points to attempt 1, SQLite accepts the link and the contiguous sequence passes. At the deadline, core trusts the older row’s route and emits `start_job` for the admission on A. [Retry creation](core/task/ended.go:682) · [Admission guard](core/task/apply.go:458)
- **Rule 4 fails generally · `exotic`.** The generator skips its parity check in the supported `agent_default: false` mode. The regenerated wire still says an offered `go` can be the default, while core takes the fixed table’s `cancel` and can apply it at the deadline. [Generator](internal/contractgen/main.go:457) · [Fixed-policy branch](core/task/ended.go:453)

### Acceptance and carryovers

No required assertion was weakened. The old oversized-delivery expectation was superseded by D-110. The existing **`exotic`** oracle gap remains: the oracle allows either conflicting invocation row to survive, although D-109 requires both to be discarded. The prior **`realistic`** `NextDeadline` issue also remains in the store and engine scope. An in-memory run of the query returned `NULL` for a retry one nanosecond after a whole-second `now`. [Invocation oracle](acceptance/step3/oracle_test.go:868) · [Deadline query](db/queries/queue.sql:33)

Graph tools were unavailable, so I traced source directly and ran read-only schema and SQLite probes. `git diff --check` exited 0. The three passing `make check` runs are the independently verified runs supplied in the brief.

fix step needed