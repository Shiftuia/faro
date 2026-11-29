# Spec 0007e acceptance criteria

Source [Step 7e brief](../plan/f3-07e-simplify.md). These criteria supersede the reset and rescan cases in [Spec 0007](0007-leases.md).

- **AC-1** A confirmed `410 cursor_unknown`, an instance change accompanied by a lower lease revision, or a reply contradicting a recorded lease or session triggers one history reset. The same durable transition increments `history_gen` and puts every run with a holding, queued lease, or submit intent on the `lease_lost` path. An instance change alone keeps same-history recovery in place.
- **AC-2** One `hostres_history_reset` alert records the reset. Faro opens a fresh session and sends subsequent lease requests with fresh session and request identities. Broker expiry reclaims abandoned sessions and holdings. Faro sends no further requests using their identities or credentials.
- **AC-3** Each affected run gets one normal infrastructure retry after any required unit settlement. A late reply from an abandoned attempt cannot grant the old start, change its stored lease or manifest, create another retry, or reset history again.
- **AC-4** A cancellation committed during the grant handoff prevents that handoff. The test permits a serialized handoff to finish first when the cancellation waits behind it.
- **AC-5** A delayed `hostres_unreachable` raise cannot reopen an outage cleared by a newer successful reply for that run.
