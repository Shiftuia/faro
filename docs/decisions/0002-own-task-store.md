# 0002 Faro owns its task store

## Context
Hermes Kanban reclaims claims, routes repeated blocks to a `triage` column that only raw SQL leaves, leaks subscriptions and cannot claim inside Faro's transaction.

## Decision
Faro keeps tasks, runs, gates and events in its own SQLite store. Hermes Kanban (`~/.hermes/kanban.db`) and shuffler v1 stay read-only; Kanban becomes an archive imported read-only in Ф5. HQ is the only UI, with no hand-moved board. Prose, status text and cost figures never drive a decision.

## Consequences
Task and run lifecycles are separate typed state machines with live wait reasons and typed gates, no `triage` and no auto-reclaim. Rejected: a Kanban adapter, beads (Dolt plus an external state machine), Plane, Vikunja, GitHub Issues and vault cards.

## Status
Active
