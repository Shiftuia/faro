> Historical, not authoritative. Current: docs/ARCHITECTURE.md §3–§6 and docs/status.md.

# Ф3 hardening H1b: close design review 0016 (documents only)

Input: `docs/reviews/0016-f3-h1-design-review.md`. Same scope as H1: documents only. Answer D-113 by construction, not by "remember to check".

1. **The worker attempt owns reconciliation of its own submit** (realistic blocker). When hostres committed a grant and its reply was lost, the live attempt itself reconciles by querying the lease by its submit intent until one of three things happens: it resumes, it hands off to stop, or it records a recoverable failure. Nothing waits for a stop or a restart to discover the grant.
2. **Session retirement.** `stage_run.ended` alone never releases the session reference. Release requires a reconciled lease state, terminal or confirmed absent, in the current history generation. The restart scan includes terminal runs whose lease is still unreconciled.
3. **Lease finality from typed evidence.** "Confirmed 404" and "unknown future state" are distinct values in the event that carries the observation. Add a typed field, and say whether the contract changes. `lease_terminal` is a projection derived only from that typed evidence, never set by hand.
4. **One request identity across all write endpoints.** Every write endpoint uses the same actor+key lookup before it picks a replay response. Specify the API mapping when a key collides across endpoints. The review reproduced `switch.set` K followed by `task.submitted` K.
5. **Read-side live wait.** Attach the live hostres sample only when its lease and generation match the row. Otherwise omit the live detail (step 12).
6. **Default (c).** Keep the startup failure when a pinned account is disabled and it is the only enabled candidate for its CLI, per the loader rule. Otherwise the retry waits with its pin, and the read API shows a specific wait reason that names the disabled pinned account, not a bare `account_busy`.
7. **Disposition** of G-2b (late external job: step 8) and R-11 (stale input rejected at the step-4 core boundary), as the review proposes.

Change only `docs/`. Commit and push `f3-hardening`.
