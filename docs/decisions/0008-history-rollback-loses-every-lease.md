# 0008 Broker history rollback settles the old reservations

## Context
Reconciling leases across a restored hostres database (rescans, cross-history lookups, history-only releases) kept producing new races in reviews 0030 and 0031, and a restored broker can answer old ids with stale state.

## Decision
On a confirmed rollback (watcher and session triggers in `docs/SPEC.md`), the adapter withholds old credentials and cancels admitted sends. The writer advances `history_gen`, settles old reservations as lost, ends intent-only starts as `capacity_lost` and raises `broker_history_reset` in one transaction. The adapter abandons every old session and opens a fresh one. Broker expiry reclaims old reservations. A recorded cancel still wins.

## Consequences
A rollback costs at most one ladder retry per affected run. An instance change alone keeps same-history recovery. The lower-revision check compares the post-read health instance with the previous view’s label or the startup instance if the view has no label (K-13). A restore that keeps the cursor’s event but drops a session answers 401 and stalls (X-25).

## Status
Active
