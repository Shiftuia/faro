# 0007 Only confirmed, current broker answers decide

## Context
Review 0030 found grants handed off from views Faro had only stored, releases sent for leases read in an older history, and intents cleared on refusals that proved nothing.

## Decision
Apply only decoded answers whose HTTP status matches the contract, requested in the current history generation and still valid at application. A definitive submit refusal maps to `ErrRefused`. An unresolved lookup stays pending. Grant handoff is rechecked in the writer transaction that writes `lease.json`.

## Consequences
After a restart a handoff can wait one 30 s long poll. Failed reads of a recorded lease count toward that run’s `broker_unreachable`.

## Status
Active
