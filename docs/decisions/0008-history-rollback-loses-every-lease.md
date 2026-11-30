# 0008 A hostres history rollback loses every lease

## Context
Reconciling leases across a restored hostres database (rescans, cross-history lookups, history-only releases) kept producing new races in reviews 0030 and 0031, and a restored broker can answer old ids with stale state.

## Decision
On `410 cursor_unknown`, a lower lease `rev` from a different broker instance, or a lease or session reply that contradicts the record, one transaction raises `history_gen`, observes every open lease `unknown`, ends every intent-only `starting` run `failed(lease_lost)`, and raises one `hostres_history_reset` alert; affected runs retry subject to the normal ladder and a recorded cancel, which still wins. All sessions are abandoned and a fresh one opens; old session, lease and request ids are never looked up, replayed or released again, and broker expiry reclaims them. Before the reset commits it cancels every admitted request that carries an old secret. Each stored view names the broker `instance_id` read from `/v1/health` just before the view was read. A lower `rev` is a rollback only when a second health sample, taken after that reply, names another instance than the stored view.

## Consequences
A rollback costs at most one ladder retry per affected run instead of a recovery protocol. An instance change alone keeps same-history recovery. A broker restart between a sample and the read it brackets can reset the history needlessly, never miss a rollback (K-13 in `docs/status.md`). A restore that keeps the cursor's event but drops a session answers 401 and stalls loudly (X-25).

## Status
Active
