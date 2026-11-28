# Ф3 H2 acceptance specification

The tests pin ADR-0006 at the contract, pure core, and SQLite boundaries. They apply the real migration to isolated SQLite databases and execute the named SQL directly. Store codecs, API handlers, and worker recovery belong to later steps.

| Case | Acceptance criterion |
|---|---|
| H2-AC-1 | Persist fixed-width UTC timestamps, including projections from whole-second wire events. Preserve nanosecond ordering in all nine named queries. |
| H2-AC-2 | Store nullable costs as exact text and return individual costs for summation in Go. Return task running time even when there are no invocations. |
| H2-AC-3 | Generate the two declared resource profiles and emit strict agent and delivery jobs using the configured temp root. Return an assembly error and emit no start command when the agent role is missing from the config. |
| H2-AC-4 | Requeue on startup without losing attempts. Dispatch, claim, and count only pending work, preserving per-run ordering and stop and claim fences. |
| H2-AC-5 | Anchor cadence to command completion, allow deferred notifications, and keep one open scheduled command per maintenance kind. |
| H2-AC-6 | Exclude unknown and terminal leases from polling. Keep draining leases of ended runs and use the matching partial index. |
| H2-AC-7 | Fence cursor advancement and reset. Keep the rescan obligation durable and clear it only in the matching generation. |
| H2-AC-8 | Persist intent before the first lease is recorded. Write the aggregate's lease view before started and preserve terminal views under R-9c. |
| H2-AC-9 | Replay by one actor/key lookup with the original request and optional rejection. Document the HTTP mapping. |
| H2-AC-10 | Check schema-to-SQL text boundaries, safe declaration versions, and the step-3 agent-constraint and gate carry-overs. Allow a length keyword to be dropped from the wire schema only for fields backed by a `BoundRef` in the research agent constraint table. |
