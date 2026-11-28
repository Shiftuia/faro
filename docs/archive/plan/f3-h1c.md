> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3–§6 and docs/status.md.

# Ф3 hardening H1c: simplify submit reconciliation (documents only; last design round, D-122)

Review 0016, the H1b verification and D-122 lead here. A lost hostres reply needs no owner transfer or coordinator. hostres already provides the primitive: a repeated `POST /v1/leases` with the same `request_id` returns the same lease (FR-10), and `GET /v1/sessions/{sid}/lease?request_id=K` answers in any state, even after the session ended (FR-27).

Rewrite ADR-0006 §1.2–§1.3 and the D-120/D-121 text as follows:
1. **The submit intent is the hostres `request_id`** (UUIDv7). It is persisted in SQLite before the first send.
2. **One function, `reconcileIntent`,** handles a lost or ambiguous reply. It resends the same request or looks it up by `request_id`, with capped backoff, **without a bound**. The run stays in its current state until hostres answers.
   - There is no `failed(unreconciled)` caused by the bound, and no transfer of ownership.
   - If hostres stays unreachable, the read API shows an `hostres_unreachable` wait, and an alert fires after a fixed time.
   - Stop and cancel still interrupt the run, and they reconcile the same intent with the same function before release.
3. **Restart:** every persisted intent without a reconciled lease goes through the same `reconcileIntent`.
4. **The session reference** is held until `reconcileIntent` returns a terminal state or a confirmed 404 in the current history generation.
5. **Delete** the leases-coordinator ownership transfer, `owner` fields, `unresolved_intents[]` and the `hostres_intent_unreconciled` contracts. Remove any H2 acceptance case that exists only for them, and say so in status Next.
6. **Apply D-122(1) to the rest of ADR-0006.** Where an existing primitive covers a rule, replace the rule with the primitive and list what you removed. Do not add new mechanisms.

Change only `docs/` and `plan/`. Commit and push `f3-hardening`.
