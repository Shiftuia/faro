---
name: hostres-adapter
description: Use when changing or debugging adapters/hostres or anything that talks to hostres, including sessions and the sessions file, submit intents and reconcileIntent, the lease watcher, the event subscriber, history rollback triggers, the grant handoff and lease.json, launcher exit codes, resource profiles, the vendored hostres pin or the re-pin procedure.
---
# The hostres adapter

The rules are in `docs/SPEC.md` ("Adapters", INV-19 to INV-22) and ADR 0006, ADR 0008, ADR 0030 and ADR 0031. This skill is the working map. The port itself is the resource-broker skill.

## Shape
- `hostres.Manager` (`adapters/hostres/manager.go`) owns the sessions file, the session keeper and heartbeat, `Handle` for `start_job` and `stop_job`, the watcher and the event subscriber. `adapters/hostres/port.go` implements `broker.Broker` on the same durable facts.
- It reaches SQLite only through its `State` interface (`adapters/hostres/state.go`); `StateFor` builds one on the engine's `broker.Journal`. Everything inside `broker_ref` is written and read here alone (`adapters/hostres/model.go`).
- Files: `sessions.go` (file, keeper, admission and the reset's request cancellation), `intent.go` (`reconcileIntent`), `watch.go` (watcher), `events.go` (SSE subscriber and imports), `project.go` (inbound projections to `unknown`), `later.go` (a lease state of a later minor), `reference.go` (`lease.json` and session reference lifetime), `outage.go` (outage alerts).
- The status mapping and the end reason to port reason mapping are `observation` and `lossReason` in `model.go`, and nowhere else.

## Rules that are easy to break
- Commit the intent, with the whole normalized request, before the first `POST /v1/leases`; replay it unchanged with the same `request_id` (the `start_job` id) and `wait_timeout_s: null`; after the session ends, look up by request with that session's secret; resubmit in a newer session only after a confirmed `404 unknown_lease` in the current history. No retry or time bound anywhere.
- A changed profile table does not change a stored request: replay sends the stored bytes.
- Confirmed means: a status the contract's exported table gives that error code (or the success status) and a decoded body, asked in the current generation. A transport error, timeout, `5xx` or undecodable error body is "no answer": keep the run where it is, show `broker_unavailable`, raise `broker_unreachable` after `alert_after_s`.
- A tombstone needs its status: a submit, release or lookup answer counts only with a status `HTTPStatuses` lists for its code. The same holds for a definitive refusal: a mismatched pair, or a code this pin does not know, is retried.
- Through the port, a refused submit is `broker.ErrRefused` (the engine ends the starting run `spawn_error` and settles the kept intent, so its session may then be retired). A refused release of a recorded lease is a plain error: the lease still stands. A refused lookup by request (any code but `404 unknown_lease`) is `broker.ErrUnavailable` through the port, because the original submit may still be charged; `Handle` reports it `rejected`.
- `health` rejects another contract content major than the pin, so no session opens and no lease is read or submitted against it.
- A lease state this pin does not know is refused by the pinned decoder; `laterState` (`later.go`) reads such a view only if it is valid as a view of a known state otherwise, and it projects to `lost(unknown)`, unsettled (X-27).
- An imported event's `broker_ref` is `{kind, lease_id}`: the native kind appears nowhere else in Faro.
- Only the watcher long-polls a recorded lease. An event only triggers `GET /v1/leases/L`; never store an event payload as the view. For final usage of a `draining` lease, keep polling `since_rev` until terminal.
- `lease.json` has two writers. `accept` (`reference.go`), on every view the engine keeps from the watcher or `reconcileIntent`, **creates** the file when the run has a job and it does not name that lease in that session yet, whatever the view's state. Only the grant handoff (`ConfirmCapacity`, one writer transaction re-checking the run) **replaces** it, from a grant this process read in the current history from the current session, with the run re-checked after its outage alert is cleared (`awaitGrant` in `intent.go`).
- A crash between committing a view and `accept` creating the file (X-22) may leave no `lease.json`; a start that ends on a lost lease must accept that.
- The reset is done by the session keeper alone: withhold secrets and cancel admitted requests first, then reset through the journal, then drop all sessions and open a fresh one. A late reply, signal or event of an old generation must change nothing.
- Two `/v1/health` samples, two jobs. `fetch` (`project.go`) asks health just before every lease read and labels the view with that `instance_id`, so the label is never later than the broker that answered. On a lower `rev` than stored, the watcher (`watch.go`) takes a second sample after the reply and resets only when it differs from the previous accepted view’s label or, for an unlabeled view, the startup instance. A restart between a sample and its read can only cause a needless reset, never hide a rollback. Audit both samples when this branch changes (ADR 0001).

## Sessions and timing
- Tenant `faro`. The session request asks for TTL `session_ttl_s` (config default 300; the contract's `DefaultTTLSeconds` when a typed config leaves it 0), and `Run` refuses one outside `MinTTLSeconds` to `MaxTTLSeconds` before anything is sent. The config schema repeats those bounds because a JSON schema cannot import them: check it at a re-pin. Heartbeat every third of the TTL the reply grants, on the injected clock; resume with the stored pair. Consider a longer TTL only if measured self-deploys exceed 300 s.
- Old credentials stay after a session ends, for lookups and terminal reads.
- Events: the first cursor starts at the broker's head, so history from before Faro's first subscription notifies nothing; every frame advances the cursor. Only warnings and alerts about Faro's own leases or admission-relevant host conditions import (ADR 0031). `(host_id, event_id)` makes an import idempotent; the cursor `(instance_id, seq)` commits with it; `410 cursor_unknown` means a reset and a re-read from `since=0`. Lease-specific `enforcement_error` events carry no lease id at the pin, so the adapter attributes them by slice name.
- Faro has no fallback path: while the broker is down it waits and starts nothing.

## Launcher
- `Manager.Launch` (`launcher.go`) is the worker's only way in. It forgets the kept grant, reads the lease anew, hands the grant off (`lease.json`) and returns `<hostres> exec -- <payload>` with the grant's environment and slice, `<hostres>` being the absolute executable the adapter resolves in `New` (`hostres.executable`, else PATH); `serve` checks it at startup through `ResolveExecutable`. No grant to hand out is `broker.ErrUnavailable`. The worker never calls `Handle`, which stays for the step 7 suite (ADR 0018).
- Exit codes are the module's `ExitLeaseLost` (77, the broker denied the lease), `ExitUnavailable` (69) and `ExitUsage` (2, failure before exec). A payload can return the same numbers, so read lease and unit evidence (`exec.json`, exit evidence, `confirmed_at`).
- No `confirmed_at` rules out payload entry. When evidence attributes the exit to the broker, 69 and 2 are `spawn_error` and 77 is `capacity_lost`. A successful confirm can still be followed by an exec failure or a crash before the collector writes.

## Hostres requirements Faro relies on
Ids are those of the hostres spec at the pin (`v0.9.0`). A hostres change to any of them is a Faro change too.

| hostres | Faro depends on |
|---|---|
| hostres FR-6 | a restart that heartbeats with the stored session pair within the TTL keeps the session and every lease |
| hostres FR-10 | same-session replay of a submit with the same `request_id` returns the current view |
| hostres FR-15 to hostres FR-18 | release receipts, tombstones, session-end settlement through `draining`, one `lease_zombie` |
| hostres FR-19 to hostres FR-21 | no child leases; confirm needs a `granted` lease inside the verified slice; the launcher's exit codes |
| hostres FR-22 to hostres FR-24 | long poll by `since_rev`; `hold_overdue`; cancel by request |
| hostres FR-25 to hostres FR-27 | an ended session's secret still reads its leases; waits and usage on views; lookup by request, terminal views kept 180 days |
| hostres FR-35, hostres FR-36, hostres FR-39 | wait reasons in precedence order and wait time folded per reason. A wait-set change bumps `rev`. Confirm and lease transitions can also bump it. |
| hostres FR-60 to hostres FR-67 | restart and reboot recovery, `503 daemon_recovering` before phase A commits, one daemon per state dir, commit before reply |
| hostres FR-76 | the mode comes only from config: no automatic fallback from cgroups to slots |
| hostres FR-85 to hostres FR-91 | status, the event stream with `410 cursor_unknown`, terminal receipts, wait persistence, throttle warnings, metrics, `/v1/health` with contract version and `instance_id` |

Faro adds two rules of its own: another contract major than the pin is incompatible (health red, no new request), and Faro never assumes a broker mode.

## Pin
- `contracts/hostres/v1/` is vendored byte for byte at the commit in `contracts/hostres/PIN.json` (tag `v0.9.0`, contract content 2.0.1, wire 1.0); never edit it. Re-pin = copy the files, update `PIN.json` (commit, tag, sha256s) and the `go.mod` require in one commit, then run `make check`; `TestHostresCheckoutDrift` compares a local hostres checkout.
- Take error statuses (`HTTPStatuses`), the version header, wire version, exit codes and limits from `contractv1`, never from prose. `manager.go` asserts at compile time that Faro's largest wall budget fits `MaxHoldSeconds`.
- Outbound requests are validated against the pin; inbound data is decoded with the `contractv1` decoders and projected, unknown values becoming `unknown`.

## Tests
`acceptance/step7/` drives the manager against a fake broker transport that validates the pinned schemas and can hold requests and bodies open; Go's virtual clock (`testing/synctest`) drives retries and heartbeats. The pinned interleavings are in the acceptance-tests skill (`.agents/skills/acceptance-tests/references/step7.md`). `adapters/hostres/sessions_test.go` holds unit tests. `broker_port_test.go` runs the port methods under the engine's pass (shared lifecycle with the other brokers), and `inbound_projection_test.go` sends every pinned lease, wait and event example through the adapter.
