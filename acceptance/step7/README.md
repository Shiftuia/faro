# Step 7 acceptance

| Case | Acceptance criterion |
|---|---|
| AC-1 | A typed worker result containing invalid UTF-8 ends its own run as `failed/invalid_output`, preserves independent invocation usage, and leaves the caller's result intact. |
| AC-2 | Open and resume the Faro session, heartbeat at the returned TTL/3, retry a transient heartbeat failure with the same credentials, and rotate the private file on session end. In the same history, active submissions, persisted intents, and draining leases retain their session secrets. A corrupt file fails closed. |
| AC-3 | Persist the whole-need request identity before the first submit. Replay in the current session, including after restart. After rotation or a submit tombstone, look up the same key under the ended session. Only confirmed absence in the current history permits rebinding a live start. A definitive 4xx returns a rejection. An ambiguous release keeps the stop pending. |
| AC-4 | Watch newly granted and already-open leases through termination. Order fetched projections by revision within one history and apply lease-loss effects once. An SSE transition triggers a GET even with a long poll outstanding (L-8). |
| AC-5 | Apply the rollback and ownership criteria in [Spec 0007e](../../specs/0007e-history-reset.md) and the startup and reset boundaries in [Spec 0007f](../../specs/0007f-reset-boundaries.md). |
| AC-6 | Resume SSE from the committed event's `(instance_id, seq)`. Import warning and alert identities once with their notification. Advance info events and fence stale subscribers. Process complete frames on an open connection. |

## Fixture and read/apply boundaries

The tests migrate a temporary SQLite database in WAL mode, admit research tasks through the engine, claim outbox commands, and observe durable effects through a second connection. Go's virtual clock drives retries and heartbeats. The fake HTTP transport can hold requests and response bodies open and validates the pinned hostres schemas, with one deliberate later-minor enum extension.

| Boundary | Interleaving and observable result |
|---|---|
| Session rotation and command recovery | Hold an old file descriptor and an outstanding submit across replacement. Check the old bytes, mode 0600 on the replacement, and retention of the old secret through FR-27 lookup and restart. Abort the intent update and verify that it precedes the first submit. Use engine startup and dispatch to recover the original request identity after a lost reply. |
| Handoff and cancellation | Cancel before handling starts, during submit or lookup, and after the handoff has read an eligible grant. A committed cancel prevents a grant. When cancel is queued behind the same owner, the handoff can finish first. Read `lease.json` at a successful handoff to verify the grant and cgroup slice. |
| Lease observation | Commit a newer revision or replace the lease ID during a poll. Check the resulting projection and stop commands. Watch a transition-triggered GET and a long poll race to return the same view. |
| History rollback | Drive cursor loss, instance change with a lower lease revision, or a confirmed missing lease or session. Observe generation and lease-loss state from a second connection while the writer commits. Keep an old submit body in flight across the reset, then check that it cannot change the projection or produce a handoff. Dispatch the stops, report unit settlement, and verify a single retry per run, fresh broker identities, and one reset alert. |
| Startup and reset boundaries | The `testdata/pre-7e` fixture is the version 1 migration from before step 7e. A startup against it cannot requeue a dispatched command. Hold authenticated submit, lookup, and release requests at transport admission through a reset commit. Deliver an old reset signal, lease reply, and SSE warning at the SQLite writer boundary. Persist a lease across SSE cursor rebind and Faro restart, then answer with a lower revision from the restored broker. Send contradictory lease replies with a different session or request ID. |
| Outage and recovery | Fail watcher GETs past the alert threshold, then recover while the run is queued. Pause an outage raise and let a successful reply race it. Recovery clears the alert and restores the queued wait. |
| Cursor and import | Change the instance or sequence after subscribing, abort a notification insert or cursor update, and replay. Across a normal broker restart, consume an event written by the new instance before EOF and reconnect with its committed cursor pair. |

`leases.Manager` receives the engine through `leases.State` and uses the fake broker transport. The fixture dispatches `Handle` with claimed command attempts and submits worker lifecycle events through the engine. A worker reports `stage_run.ended` after unit inactivity and settlement.
