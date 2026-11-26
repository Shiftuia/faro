# Acceptance scenarios

Step-by-step cases that the acceptance runs turn into tests. They come from the cross-model review `docs/reviews/0002-cross-model-review.md` (X-n): **G-1–G-3 are the release gate** of its verdict and must pass on the integrated path (Ф3 step 8, `phase-3-slice.md`); L-n cover X-3, D-n cover X-8 (Ф4). Semantics: [ADR-0001](adr/0001-faro-architecture.md) §3, §5, §9, §15 and [ADR-0004](adr/0004-agent-runs.md) §1; hostres's side: hostres `docs/acceptance-scenarios.md` S-2, S-5.

Fakes (NFR-8): fake clock, fake systemd (units by name, `ActiveState`, `ExecMainStatus`, `Result`), fake hostres (Ф2 broker in-process, or its Go client against a fake), fake CLI that counts its executions, a disposable bare git remote, and fault points that kill the faro process (and optionally the unit) at a named step. "Restart" = a new faro process on the same DB and run root. Unless a step says otherwise: one research task T, stage run R (`execute`, then `deliver`), hostres session S (`ttl_s=300`), start_job command C with stored request `request_id = C`.

## G-1 · An uncertain start resolves to exactly one execution or an explicit gate (X-1; FR-99, NFR-11)
**G-1a · a fast unit exits entirely while faro is down.**
1. Dispatch claims C (attempt 1). Prepare submits the stored request; lease L is `granted`. `StartTransientUnit faro-R<hex>.service` succeeds. Fault: faro is killed before `stage_run.started` commits.
2. The unit confirms L, the fake CLI runs once, `worker exec` writes `result.json` and `exit.json`, the unit exits.
3. Restart. **Expect:** `DispatchableCommands` returns C (`dispatched`); dispatch claims attempt 2 before any IO.
4. Recover: unit inactive; run dir has `exit.json` and a valid `result.json`. **Expect:** `stage_run.started {recovered: true, process: null}` then `stage_run.succeeded`, both with `causation_attempt = 2`; L released once (`released`); no `StartTransientUnit` call in attempt 2; the fake CLI execution count is **1**.

**G-1b · the unit is still running at restart.** As G-1a, but the CLI is still running at step 3. **Expect:** Recover attaches: `stage_run.started {recovered: true, process: {…}}`; the terminal result arrives once the unit is inactive; execution count 1.

**G-1c · granted, never started.** Fault: faro dies after the grant and before `StartTransientUnit`. **Expect:** after restart, Recover replays the request (same L, no `confirmed_at`), finds no unit and no `exec.json`, and starts the unit under the same name; execution count 1.

**G-1d · the payload began and vanished.** The unit is killed with faro down after `exec.json` was written, leaving no `exit.json`. **Expect:** `stage_run.started(recovered)` then `stage_run.failed(lost)`; the ladder creates attempt 2 only after that event (agent stage: resume the session); never two live units for T.

**G-1e · explicit gate.** R is the `deliver` run, `intent.json` exists, the push reply was lost, and the remote is unreachable during the probe. **Expect:** `stage_run.failed(unreconciled)` → `gate.opened(failure)`; no second push; no automatic retry.

**G-1f · a superseded attempt reports late.** Attempt 1 of C is still alive in a test harness when attempt 2 is claimed; attempt 1 then submits `stage_run.started`. **Expect:** `event.rejected(stale_attempt)`; R is unchanged.

## G-2 · A cancel while queued leaves no runnable work (X-2; FR-100)
Setup: the fake hostres has class `work` paused. R is admitted, C is `dispatched`, Prepare has submitted the stored request, and L is `queued` (`class_paused`).
1. The operator cancels T. **Expect, in that one transaction:** `task.cancelled`, `stage_run.stop_requested(cancel)`, a `stop_job` row; C stays `dispatched` (it is in flight).
2. **Expect:** `DispatchableCommands` returns the `stop_job` at once, not after C.
3. The stop handler aborts Prepare, replays the stored request (L `queued`), releases it `abandoned`. **Expect:** L `cancelled(client_cancel)`; `StopUnit` finds no unit; `stage_run.stopped(cancel)`; T `cancelled`; C closed `cancelled` with `cancelled_by_event` = that event.
4. hostres resumes class `work`. **Expect:** no grant for L; a delayed copy of the original submit replays the `cancelled` view (no new lease); `DispatchableCommands` is empty; no unit ever exists for R.

Variants:
- **G-2b · the submit never landed.** The replay in step 3 creates L, which is granted at once; the release ends it `released`. Prepare, racing, starts the unit. **Expect:** `hostres exec` is denied (exit 77), the CLI execution count is 0, and the run ends `stopped(cancel)` once the unit is inactive.
- **G-2c · faro dies after step 1.** **Expect:** after restart, `DispatchableCommands` returns the `stop_job` and never C again (C's run has a stop_job); the outcome is as in steps 3–4.
- **G-2d · granted and confirmed.** The release answers `draining`; the handler stops the unit. **Expect:** `stopped(cancel)` (or `succeeded` if a valid result was written within grace) after the unit is inactive; L becomes `released` when the slice empties.

## G-3 · An acknowledged vault push is recovered with its original SHA (X-7; FR-102)
Setup: a disposable bare `second-brain` remote at tip T0; deliver run D holds the `second-brain` repo lease; the job's `note_path` is P.
1. The worker builds the note bytes (blob B), commits C on T0, writes `intent.json {ref: refs/heads/main, expected_old: T0, commit: C, path: P, blob: B}`, and pushes. The remote accepts: main = C.
2. Fault: the unit and faro are killed before `result.json`. While faro is down, another client pushes C2 on top of C.
3. Restart; C is claimed as attempt 2; Recover finds `intent.json`. **Expect:** a fetch, then `merge-base --is-ancestor C origin/main` is true, and no push.
4. **Expect:** `stage_run.started(recovered)` then `stage_run.succeeded` with `delivery.v1 {status: delivered, ref: P, commit: C, blob: B, recovered: true}`; T `done(delivered)` with C in the outcome; the remote has exactly one commit that adds P.

Variants:
- **G-3b · no intent was written.** The kill came before step 1's `intent.json`. **Expect:** P is absent on `origin/main`; the push runs once; `recovered: false`.
- **G-3c · a new attempt, same note.** A later stage run (new run dir) delivers T again and finds P holding blob B. **Expect:** `delivered` with the commit that added P (original SHA), `recovered: true`, no push.
- **G-3d · the path holds another blob.** **Expect:** `rejected(path_exists)` → `failure` gate.
- **G-3e · main moved before the push.** The porcelain line shows a non-fast-forward. **Expect:** fetch, a new commit on the new tip, a new `intent.json`, and at most 3 tries in the stage, then `rejected(push_raced)`.

## L · Lease loss and watchdog expiry (X-3; FR-37, FR-101)
**L-1 · faro is down longer than the session TTL.** The unit of R runs and has confirmed L. Faro stops for 400 s; S expires; L becomes `draining(session_expired)`.
1. Restart: the heartbeat answers `session_ended`. The leases component keeps the old secret, reads L (`draining`) and submits `stage_run.lease_observed`.
2. **Expect, in that one transaction:** `stage_run.stop_requested(lease_lost)` and one `stop_job`.
3. The stop handler calls `StopUnit`; the CLI exits within `stop_grace_s`. **Expect:** `stage_run.failed(lease_lost)` only after the unit is inactive; then the ladder's next attempt (a new stage run, a new start_job id, a new request in the new session); at no instant are two units of T active.

**L-2 · faro dies after SIGTERM.** Fault after `StopUnit` was sent in L-1 step 3. **Expect:** after restart the `stop_job` runs again as attempt 2; `StopUnit` is a no-op on the stopping unit; exactly one terminal event.

**L-3 · a valid result arrives during grace.** In L-1 step 3, `worker exec` writes a valid `result.json` before it exits. **Expect:** `stage_run.succeeded`, not `failed(lease_lost)`; the task routes the result.

**L-4 · a watchdog fires while faro is down.** The CLI emits nothing for `stall_s` while faro is stopped. **Expect:** `worker exec` ends the CLI and writes `exit.json {watchdog: stall}`; after restart Collect reports `failed(stalled)`; no engine timer was involved.

**L-5 · the grant went stale before the spawn (hostres S-2a).** Faro pauses between the grant and `StartTransientUnit` for longer than the TTL. **Expect:** `hostres exec` exits 77; there is no `exec.json`; `failed(lease_lost)`; the CLI execution count is 0.

## D · Deploy retry and a newer deploy (X-8; FR-63, FR-103; Ф4)
Setup: target repo `svc` runs P. Task TA landed A; its deploy run holds the `svc` repo lease.

**D-1 · the worker dies after activation.**
1. The deploy probes live = P, writes `intent.json {op_id, predecessor: P, to: A}`, and runs the entrypoint, which activates A. Fault: the worker dies before `result.json`.
2. Recover reads the intent and probes live = A. **Expect:** `deploy.v1 {status: ok, previous_revision: P, recovered: true}`; the entrypoint ran **once**; verify follows.
- **D-1b.** The fault came before activation (live = P). **Expect:** the entrypoint runs again (idempotent per revision), then `ok`.
- **D-1c.** The probe cannot answer. **Expect:** `failed(probe_failed)` → `deploy_failed`; no entrypoint call.

**D-2 · a newer deploy, then a stale rollback.**
1. TA's verify mismatches → TA `blocked` on `deploy_failed`. The `svc` lease is free.
2. Task TB lands B and deploys it: live = B.
3. The operator answers TA's gate with `rollback`. The rollback job carries `expected_live: A`, target P. **Expect:** the probe shows B; `deploy.v1 {status: failed, failure: superseded}` → `deploy_failed`; the rollback entrypoint is never called; live stays B.

**D-3 · serial per target.** While TA's deploy holds the `svc` lease, TB's integrate and deploy wait with `repo_integration_lease` and are admitted only after TA's run ends.
