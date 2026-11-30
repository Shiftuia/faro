# 0020 A `/v1` read answer has its own size budget

## Context
A faro message is at most 1 MiB (INV-4). A read answer gathers many messages: an events page at its row limit, or a task detail with several results, passes 1 MiB, and the read client refused such a valid answer.

## Decision
- A `/v1` read answer is at most 64 MiB (`decode.MaxReadAnswerBytes`), one constant for the server and the client.
- Only `decode.DecodeReadAnswer` takes that budget, and only for the read answer schemas. Every other entry point keeps 1 MiB and can only lower it.
- An events page ends before its limit where the next event would not fit; the reader goes on from `last_seq`.
- The server answers `internal` instead of sending any other document over the budget.
- The read client follows no redirect: one command is one GET to the configured server.

## Consequences
A short events page does not mean the log ended; an empty one does. A task detail or queue over the budget cannot be read until it is paged, which is a later decision. A client holds up to one budget in memory.

## Status
Active
