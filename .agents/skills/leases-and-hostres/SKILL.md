---
name: leases-and-hostres
description: Use when changing or debugging the leases package or anything that talks to hostres, including sessions and the sessions file, submit intents and reconcileIntent, the lease watcher and settle rule, the event subscriber and cursor, history resets, the hostres alerts, the grant handoff, or the vendored hostres pin.
---
# Leases and the hostres client

The rules are in `docs/SPEC.md` ("Hostres sessions, submit reconciliation and history reset", INV-18 to INV-22) and ADR 0006, ADR 0007 and ADR 0008. This skill is the working map.

## Shape
- `leases.Manager` (`leases/manager.go`) owns the sessions file, the session keeper and heartbeat, `Handle` for `start_job` and `stop_job`, the watcher and the event subscriber. It reaches SQLite only through the `leases.State` port (`leases/state.go`), which `*engine.Engine` satisfies (`engine/hostres.go`); the port's rows (`HostresCursor`, `HostresRun`, `HostresIntentChange`) are hand-written in `contract/hostres_state.go`, because neither package may import the other.
- Files: `leases/sessions.go` (file, keeper, admission and the reset's request cancellation), `leases/intent.go` (`reconcileIntent`), `leases/watch.go` (watcher), `leases/events.go` (SSE subscriber and imports), `leases/project.go` (inbound projections to `unknown`), `leases/reference.go` (session reference lifetime).
- Every engine write the port offers is fenced: it compares the facts the caller observed (history generation, previous intent, previous instance and seq) inside one `BEGIN IMMEDIATE` transaction and changes nothing when they moved (ADR 0010).

## Rules that are easy to break
- Commit the intent before the first `POST /v1/leases`; replay with the same `request_id` (the `start_job` id) and `wait_timeout_s: null`; after the session ends, look up by request with that session's secret; resubmit in a newer session only after a confirmed `404 unknown_lease` in the current history. No retry or time bound anywhere.
- Confirmed means: the contract's status for that reply and a decoded body, asked in the current generation. A transport error, timeout, `5xx` or undecodable error body is "no answer": keep the run where it is, show `hostres_unavailable`, raise `hostres_unreachable` after `alert_after_s`.
- A tombstone needs its status: a submit tombstone only on `410`, a release tombstone only on a decoded `410`, an ended lookup's absence only on a decoded `404`.
- Only the watcher polls a recorded lease. A hostres event only triggers `GET /v1/leases/L`; never store an event payload as the view.
- `lease.json` is written only by the grant handoff (`HandOffHostresGrant`, one engine writer transaction re-checking the run), from a view read in this process in the current history and session.
- The reset is done by the session keeper alone: withhold secrets and cancel admitted requests first, then `ResetHostresHistory` in one transaction, then drop all sessions and open a fresh one. A late reply, signal or event of an old generation must change nothing (abandoned inputs are fenced at the writer reservation).
- A lower `rev` is a rollback only when the answering broker's `/v1/health` `instance_id`, asked just before the read, differs from the instance stored with the view; from the same instance it is a stale answer to ignore. Ask health first so the instance is never later than the reply.
- `rescan_needed` and its two queries stay only because `acceptance/h2` pins them; the reset sets and clears it in the same transaction.
- `hostres_unreachable` and `hostres_contract` alerts have the stage-run id as subject; `hostres_history_reset` has `<host_id>:<history_gen>`. Clearing `hostres_contract` and `hostres_history_reset` belongs to step 13.

## Pin
- `contracts/hostres/v1/` is vendored byte for byte at the commit in `contracts/hostres/PIN.json` (tag `v0.6.0`); never edit it. Re-pin = copy the files, update `PIN.json` (commit, tag, sha256s) and the `go.mod` require in one commit, then run `make check`; `TestHostresCheckoutDrift` compares a local hostres checkout.
- Outbound requests are validated against the pin; inbound data is decoded with the hostres `contractv1` decoders and projected, unknown values becoming `unknown`.

## Tests
`acceptance/step7/` drives `leases.Manager` against a fake broker transport that validates the pinned schemas and can hold requests and bodies open; Go's virtual clock (`testing/synctest`) drives retries and heartbeats. The pinned interleavings are in the acceptance-tests skill (`.agents/skills/acceptance-tests/references/step7.md`). `leases/*_test.go` holds unit tests.
