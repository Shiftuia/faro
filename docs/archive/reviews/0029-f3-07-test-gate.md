> Historical, not authoritative. Step-7 cross-family test gate by Claude Sonnet, 29.11.

Read-only gate review of the step 7 tests at a6dd8ca. Verdict: fix step needed. The full ranked review (13 findings, each with a fix) is in the message just before this result.
Static review only: go test needed approval, so nothing was run and the README's HEAD results are unverified.
Top: (1) tests make leases end runs with no unit-inactivity check and add a second recovery driver; (2) the subscriber "rescan" case can fail a correct implementation.
False passes: live rotation replay, submit session_ended/4xx, one-shot watcher, EOF-only SSE, rescan ignoring errors, heartbeat errors.
D-113: the BEGIN authorizer fires on the first transaction only; cancel boundaries are unprobed.
Spec gap: AdvanceHostresCursor never updates instance_id after a hostres daemon restart.
Stub API takes *engine.Engine and *sql.DB, against the leases dependency table.
Nothing modified, committed or pushed, as the brief requires. The brief has no AC ids, so Q1-Q5 are its five asks.