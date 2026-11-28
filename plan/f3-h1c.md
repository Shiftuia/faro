# Ф3 hardening H1c: one owner for every unresolved submit intent (documents only)

The H1b verification found a new major. When the worker's reconciliation reaches its bound, the run closes as `failed(unreconciled)` and leaves only `{S,C}`. After that, nobody owns the intent while faro stays up, and a lease that hostres granted can stay charged indefinitely.

**Rule.** Every submit intent has exactly one live owner from creation until its lease is reconciled, that is, terminal or confirmed absent in the current history generation.
- **The worker attempt** owns it while the run is live.
- **The leases coordinator** takes ownership when the run ends unreconciled, and keeps retrying reconciliation with backoff while faro stays up. If it finds L granted or held, it releases L.
- **The restart scan** hands the intents to the same coordinator.
- **Visibility.** Ownership is visible in the read API and in an alert after a bounded time, so nothing is silently stranded.

This closes the case by construction (D-113): no intent exists without an owner. Update ADR-0006 and add a decision. Change only `docs/`. Commit and push `f3-hardening`.
