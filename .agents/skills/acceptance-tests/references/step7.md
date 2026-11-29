# Step 7: the hostres adapter

The tests migrate a temporary WAL database, admit research tasks through the engine, claim outbox commands and observe durable effects through a second connection. Go's virtual clock drives retries and heartbeats. The fake broker transport can hold requests and response bodies open and validates the pinned hostres schemas, with one deliberate later-minor enum extension. `hostres.Manager` gets the engine through `hostres.StateFor`; the fixture dispatches `Handle` with claimed command attempts and submits worker lifecycle events through the engine; a worker reports `stage_run.ended` after unit inactivity and settlement.

| Case | Acceptance criterion |
|---|---|
| AC-1 | A typed worker result with invalid UTF-8 ends its own run `failed/invalid_output`, keeps independent invocation usage and leaves the caller's result intact. |
| AC-2 | Open and resume the Faro session, heartbeat at the returned TTL/3, retry a transient heartbeat failure with the same credentials, and rotate the private file on session end. In one history, active submissions, persisted intents and draining leases keep their session secrets. A corrupt file fails closed. |
| AC-3 | Persist the whole-need request identity before the first submit; replay in the current session, also after restart; after rotation or a submit tombstone, look the key up under the ended session; only confirmed absence in the current history permits rebinding a live start; a definitive 4xx returns a rejection; an ambiguous release keeps the stop pending. |
| AC-4 | Watch newly granted and already-open leases to termination; order fetched views by revision within one history and apply lease-loss effects once; an SSE transition triggers a GET even with a long poll outstanding (L-8). |
| AC-5 | The rollback and boundary criteria below (R-9). |
| AC-6 | Resume SSE from the committed event's `(instance_id, seq)`; import warning and alert identities once with their notification; advance on info events and fence stale subscribers; process complete frames on an open connection. |

## Rollback (7e)
1. A confirmed `410 cursor_unknown`, an instance change with a lower lease revision, or a reply contradicting a recorded lease or session triggers one reset. The same transition increments `history_gen` and puts every run with a holding, a queued lease or a submit intent on the `capacity_lost` path. An instance change alone keeps same-history recovery.
2. One `broker_history_reset` alert records it. Faro opens a fresh session and sends later requests with fresh session and request identities; broker expiry reclaims abandoned sessions and holdings; Faro sends nothing more with their identities or credentials.
3. Each affected run gets one normal retry after any required unit settlement. A late reply of an abandoned attempt cannot grant the old start, change its stored lease or manifest, create another retry, or reset again.
4. A cancel committed during the grant handoff prevents it; a serialized handoff may finish first when the cancel waits behind it.
5. A delayed `broker_unreachable` raise cannot reopen an outage cleared by a newer successful reply for that run.

## Reset boundaries (7f)
1. Before the first deployment, startup requires a database created with the embedded schema: the fingerprint saved at creation is checked at startup, and a missing or different one refuses startup before recovery writes.
2. A reset cancels request admission for the abandoned history by the time it commits; a command paused at transport admission with old credentials cannot send afterwards.
3. On a lower lease revision, compare the responding instance with the instance stored with the view; an SSE cursor that already moved to the restored instance, followed by a Faro restart, still leaves the older view subject to the rollback path.
4. A reset signal reaching the writer after its generation was abandoned cannot reset again or touch newer intents; an abandoned lease view or SSE event reaching the writer cannot update the projection or cursor, append an observation or import, or enqueue a stop or notification.
5. A decoded reply for a recorded lease with a different session or request id triggers the rollback path for every affected run.

## Boundaries the fixture drives
| Boundary | Interleaving and observable result |
|---|---|
| Session rotation and command recovery | Hold an old file descriptor and an outstanding submit across replacement; check the old bytes, mode 0600 on the replacement, and retention of the old secret through lookup by request and restart. Abort the intent update and verify it precedes the first submit. Recover the original request identity after a lost reply through engine startup and dispatch. |
| Handoff and cancellation | Cancel before handling starts, during submit or lookup, and after the handoff has read an eligible grant. A committed cancel prevents a grant; `lease.json` at a successful handoff names the grant and slice. |
| Lease observation | Commit a newer revision or replace the lease id during a poll; a transition-triggered GET and a long poll race to return the same view. |
| History rollback | Drive cursor loss, an instance change with a lower revision, or a confirmed missing lease or session; observe generation and lease-loss state from a second connection while the writer commits; keep an old submit body in flight across the reset and check it cannot change the projection or hand off; dispatch the stops, report settlement, and verify one retry per run, fresh broker identities and one reset alert. |
| Startup and reset boundaries | The `acceptance/step7/testdata/pre-7e` fixture is the version 1 migration from before step 7e: a startup against it cannot requeue a dispatched command. Hold authenticated submit, lookup and release requests at transport admission through a reset commit. Deliver an old reset signal, lease reply and SSE warning at the writer boundary. Persist a lease across a cursor rebind and a Faro restart, then answer with a lower revision from the restored broker. Send contradictory replies with another session or request id. |
| Outage and recovery | Fail watcher GETs past the alert threshold, then recover while the run is queued; pause an outage raise and let a successful reply race it; recovery clears the alert and restores the queued wait. |
| Cursor and import | Change the instance or seq after subscribing, abort a notification insert or cursor update, and replay; across a normal broker restart, consume an event of the new instance before EOF and reconnect with its committed cursor pair. |
