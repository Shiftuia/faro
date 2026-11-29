# Step 7e: a hostres history rollback means every lease is lost (D-113 design change)

Reviews 0030 and 0031 kept finding the same class of bug: recovery deciding from stale or unconfirmed reads after a hostres DB restore. Two patch rounds did not converge. Dima's decision (2026-11-29) is to remove the scenario instead of reconciling it.

## New rule (add as the next D-number in docs/decisions.md; update SPEC R-4/R-9, FR-93 and ARCHITECTURE "Crash-final history reset")
- **Trigger.** A hostres history rollback is detected when any of these is observed:
  - `410 cursor_unknown`;
  - a changed `instance_id` together with a lower `rev`;
  - any lease or session reply that contradicts the stored projection's history.
- **Action.** One transaction does `history_gen + 1`, and every stage run holding or awaiting a lease, or carrying a submit intent, becomes `lease_lost` and is requeued through the normal retry path, counted as an infrastructure failure, not as the task's fault.
- **Sessions.** All recorded sessions are abandoned: Faro opens a fresh session and never reuses or replays the old ones. Old lease IDs and request_ids are never looked up, replayed, or released again; the broker's own expiry reclaims them.
- **Alert.** One alert, `hostres_history_reset`.
- **What is removed.** The cross-history rescan, replay and reconciliation of intents across a reset, along with every "fence by history" check that only existed for that purpose. Keep the same-history paths: normal restarts of Faro or hostres without a rollback still recover leases as today.
- **Serialization.** Serialize all state changes of a single run (the handoff/cancel/manifest write, and the outage raise/clear) through one per-run owner, so that the "cancel commits after the final read" and "stale outage raise" interleavings from review 0031 cannot happen.

## Part 1: acceptance tests (author: Codex, a different family from the code author)
- Rewrite or delete the step-7 tests that pin the cross-reset reconciliation. Leave out review 0031 findings 1–3 and X-21/X-23 entirely: there is no restore-time reconciliation.
- Add tests for:
  - each rollback trigger causes `lease_lost` for every affected run, `history_gen + 1`, a fresh session, no request to old lease or session IDs, and a single alert;
  - requeue happens exactly once;
  - a stale reply arriving after the reset changes nothing;
  - cancel racing handoff never returns `granted` for a cancelled run;
  - a stale outage raise cannot overwrite a newer clear.
- Same-history restart tests stay green and unchanged.

## Part 2: code (author: Sonnet)
- Make Part 1 green without editing `acceptance/`. Delete the dead code. The net line count should go down.
- Mark X-21 and X-23 in `docs/exotic-failures.md` as "removed by D-1xx".

## Rules
- No regex. Never run other agent CLIs.
- Run `GOFLAGS=-count=1 TMPDIR=/home/shiftuia/.hermes/cache/scratch make check` until it is green.
