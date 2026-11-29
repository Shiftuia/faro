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
- `lease.json` has two writers. `accept` (`leases/reference.go`), on every view the engine keeps from the watcher or `reconcileIntent`, **creates** the first reference when the run has a job and the file does not name that lease in that session yet, whatever the view's state (queued, granted, draining or terminal). Only the grant handoff (`HandOffHostresGrant`, one engine writer transaction re-checking the run) **replaces** a reference to the same lease, from a grant this process read in the current history from the current session, with the run re-checked after its outage alert is cleared (`leases/intent.go`, `awaitGrant`).
- A crash between committing a view and `accept` creating the file (X-22) may leave no `lease.json`. When that view was terminal or draining, the start ends `terminal` with no unit, so the worker must treat the file as possibly absent there; a granted start always has it, because the handoff writes it.
- The reset is done by the session keeper alone: withhold secrets and cancel admitted requests first, then `ResetHostresHistory` in one transaction, then drop all sessions and open a fresh one. A late reply, signal or event of an old generation must change nothing (abandoned inputs are fenced at the writer reservation).
- Two `/v1/health` samples, two jobs. `fetch` (`leases/project.go`) asks health just before every lease read and labels the view it stores with that `instance_id`, so the label is never later than the broker that answered. On a reply with a lower `rev` than stored, the watcher (`leases/watch.go`) takes a second sample after the reply and resets only when it differs from the stored view's label (or, for a view without one, the cursor's instance at startup); from the same instance a lower `rev` is a stale answer to ignore. A broker restart between a sample and its read can only cause a needless reset, never hide a rollback (K-13). Audit both samples whenever this branch changes (ADR 0010).
- `rescan_needed` and its two queries stay only because `acceptance/h2` pins them; the reset sets and clears it in the same transaction.
- `hostres_unreachable` and `hostres_contract` alerts have the stage-run id as subject; `hostres_history_reset` has `<host_id>:<history_gen>`. Clearing `hostres_contract` and `hostres_history_reset` belongs to step 13.

## Hostres requirements Faro relies on
Ids are those of the hostres spec at the pin (`v0.6.0`). A hostres change to any of them is a Faro change too.

| hostres | Faro depends on |
|---|---|
| hostres FR-6 | a restart that heartbeats with the stored session pair within the TTL keeps the session and every lease |
| hostres FR-10 | same-session replay of a submit with the same `request_id` returns the current view |
| hostres FR-15 to hostres FR-18 | release receipts, tombstones, session-end settlement through `draining`, one `lease_zombie` |
| hostres FR-19 to hostres FR-21 | no child leases; confirm needs a `granted` lease inside the verified slice; `hostres exec` exit codes 69, 77 and 2 |
| hostres FR-22 to hostres FR-24 | long poll by `since_rev`; `hold_overdue`; cancel by request |
| hostres FR-25 to hostres FR-27 | an ended session's secret still reads its leases; waits and usage on views; lookup by request, terminal views kept 180 days |
| hostres FR-35, hostres FR-36, hostres FR-39 | wait reasons in precedence order; `rev` grows only on a wait-set change; wait time folded per reason |
| hostres FR-60 to hostres FR-67 | restart and reboot recovery, `503 daemon_recovering` before phase A commits, one daemon per state dir, commit before reply |
| hostres FR-76 | the mode comes only from config: no automatic fallback from cgroups to slots |
| hostres FR-85 to hostres FR-91 | status, the event stream with `410 cursor_unknown`, terminal receipts, wait persistence, throttle warnings, metrics, `/v1/health` with contract version and `instance_id` |

Faro adds two rules of its own: a broker whose contract major differs from the pin is a contract mismatch (`/health` red), and Faro never assumes a broker mode.

## Pin
- `contracts/hostres/v1/` is vendored byte for byte at the commit in `contracts/hostres/PIN.json` (tag `v0.6.0`); never edit it. Re-pin = copy the files, update `PIN.json` (commit, tag, sha256s) and the `go.mod` require in one commit, then run `make check`; `TestHostresCheckoutDrift` compares a local hostres checkout.
- Outbound requests are validated against the pin; inbound data is decoded with the hostres `contractv1` decoders and projected, unknown values becoming `unknown`.

## Tests
`acceptance/step7/` drives `leases.Manager` against a fake broker transport that validates the pinned schemas and can hold requests and bodies open; Go's virtual clock (`testing/synctest`) drives retries and heartbeats. The pinned interleavings are in the acceptance-tests skill (`.agents/skills/acceptance-tests/references/step7.md`). `leases/*_test.go` holds unit tests.
