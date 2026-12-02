# 0008 Broker history rollback settles the old reservations

## Context
Reconciling leases across a restored broker database (rescans, cross-history lookups, history-only releases) kept producing new races, and a restored broker can answer old ids with stale state.

## Decision
On a confirmed rollback the adapter withholds old credentials and cancels admitted sends; one writer transaction advances `history_gen`, settles every old reservation as lost, ends intent-only starts `capacity_lost` and raises `broker_history_reset` (INV-21). A recorded cancel still wins.

## Why not the alternative
Reconciling old leases across histories reopened a race with every patch. Settling everything as lost costs at most one ladder retry per affected run.
