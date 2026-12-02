# 0002 Faro owns its task store

## Context
A tracker such as Hermes Kanban has its own claim lifecycle: it reclaims claims, parks repeated blocks in a triage column and cannot claim inside Faro's transaction.

## Decision
Faro keeps tasks, runs, gates and events in its own SQLite store, with typed task and run state machines, live wait reasons and typed gates. An external tracker can only be an intake or reporting adapter (ADR 0030).

## Why not the alternative
A tracker cannot claim in the same transaction as Faro's run and outbox, so its state and Faro's diverge. beads, Plane, Vikunja, GitHub Issues and vault cards split state the same way.
