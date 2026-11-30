# 0007 Only confirmed, current hostres answers decide

## Context
Review 0030 found grants handed off from views Faro had only stored, releases sent for leases read in an older history, and intents cleared on refusals that proved nothing.

## Decision
A hostres reply is confirmed when it carries the status the contract gives it and a decoded body, and it counts only in the history generation it was asked in. A decision is taken from such an answer and applied only if it still holds. An unreadable reply, a missing secret, a recorded alert or a merely stored view decides nothing. A refusal can end a command as `rejected` but proves neither absence nor an ending; a rejected intent stays until its run has ended. A grant is handed off only after this process read it in the current history from the current session; the final check and the `lease.json` write share one engine writer transaction. One in-process owner serializes `lease.json` writes, the hostres alerts and the history reset.

## Consequences
After a restart a handoff can wait one 30 s long poll. Failed reads of a recorded lease count toward that run's `hostres_unreachable`.

## Status
Active
