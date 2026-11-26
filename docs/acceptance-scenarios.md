# Acceptance scenarios

Step-by-step cases that the acceptance runs turn into tests. G-1–G-3 come from review 0002 (X-n) and are **the release gate** (Ф3 step 13, `phase-3-slice.md`); L-n cover lease loss (X-3, G-10); R-n cover review 0003. Semantics: [ADR-0001](adr/0001-faro-architecture.md) §3, §5, §9, §13 and [ADR-0004](adr/0004-agent-runs.md) §1; hostres's side: hostres `docs/acceptance-scenarios.md`.

Fakes (NFR-8): fake clock, fake systemd (units by name, `ActiveState`, `ExecMainStatus`, `Result`), fake hostres (its Go client against a fake, with the 06 semantics: ended sessions read but never change state, `410` tombstones, terminal views with waits and usage, `410 cursor_unknown`), fake CLI that counts its executions, a disposable bare git remote, and fault points that kill the faro process (and optionally the unit) at a named step. "Restart" = a new faro process on the same DB and run root. Unless a step says otherwise: one research task T, stage run R (`execute`, then `deliver`), hostres session S (`ttl_s=300`), start_job command C with stored request `request_id = C`.

## G-1 · An uncertain start resolves to exactly one execution or an explicit gate (X-1; FR-99)
- **G-1a · a fast unit exits while faro is down.** C attempt 1: L `granted`, `lease.json` has L, unit started. Fault before `stage_run.started` commits; the CLI runs once and the unit exits. Restart: C attempt 2 is claimed before any IO; Recover finds `exit.json` and `result.json`. **Expect:** `stage_run.started {recovered, process: null}` then `stage_run.ended(succeeded)`, both attempt 2; no `StartTransientUnit`; CLI count **1**; C `done`.
- **G-1b · the unit is still running at restart.** **Expect:** attach (`started {recovered, process}`); the terminal event once the unit is inactive; count 1.
- **G-1c · granted, never started.** Fault after the grant and before `StartTransientUnit`. **Expect:** Recover reads L from `lease.json`, sees no `confirmed_at`, no unit, no `exec.json`, and starts the unit under the same name; count 1.
- **G-1d · the payload began and vanished.** **Expect:** `started(recovered)` then `ended(failed: lost)`; attempt 2 is created in that transaction; never two live units for T.
- **G-1e · explicit gate.** The deliver run's push reply was lost and the remote is unreachable during the probe. **Expect:** `ended(failed: unreconciled)` → `gate.opened(failure)`; no second push.
- **G-1f · a superseded attempt reports late.** **Expect:** `event.rejected(stale_attempt)`; R unchanged.
- **G-1g · restart while already running (G-1).** R is `running` (`started_at` set), C `dispatched`; faro restarts. **Expect:** C attempt 2 receives `run_started_at`, Recover sends **no** `stage_run.started` and attaches; no `UNIQUE` violation; one terminal event.

## G-2 · A cancel while queued leaves no runnable work (X-2; FR-100)
Setup: fake hostres has `pause_work = 1`; R admitted, C `dispatched`, L `queued` (`class_paused`), `lease.json` holds L.
1. Cancel T. **Expect, in one transaction:** `task.cancelled`, R `stopping(cancel)`, a `stop_job` row; C stays `dispatched`.
2. **Expect:** `DispatchableCommands` returns the `stop_job` at once.
3. The stop handler finds the run dir and `started_at` null, so it sends `stage_run.started {recovered, process: null}` (G-1); it releases L `abandoned` → `cancelled(client_cancel)`; `StopUnit` finds no unit; `stage_run.ended(stopped)`. **Expect:** T `cancelled`; in that transaction C and the stop_job close (`cancelled` and `done`); `temp_dir`, run dir and lease ref are recorded.
4. hostres resumes `work`. **Expect:** no grant for L; `DispatchableCommands` empty; no unit ever exists for R.
- **G-2b · the submit never landed.** `lease.json` has only `{S, C}` and S is current. The stop replays the request, gets L granted at once, releases it → `released`; a racing Prepare starts the unit. **Expect:** `hostres exec` exits 77, CLI count 0, `ended(stopped)` once the unit is inactive.
- **G-2c · faro dies after step 1.** **Expect:** after restart the `stop_job` runs and C is never dispatched again.
- **G-2d · granted and confirmed.** The release answers `draining`; the handler stops the unit. **Expect:** `ended(stopped)` (or `succeeded` if a valid result was written within grace) after the unit is inactive; the watcher later records L's terminal view with usage.
- **G-2e · faro down 400 s before `stage_run.started` (G-2).** As step 1, then faro dies for 400 s; S expires (L `cancelled(session_expired)`). Restart: heartbeat → `session_ended`; S moves to `retiring`, S2 is opened. **Expect:** the stop reads L's terminal view with S's secret, never replays C in S2 (no lease is created in S2); `ended(stopped)`; S is dropped from the sessions file only after L's terminal view is stored. Variant: `lease.json` has no lease id → no unit exists (invariant), no replay, `ended(stopped)`, lease `null`.

## G-3 · An acknowledged vault push is recovered with its original SHA (X-7; FR-102)
Setup: a disposable bare `second-brain` remote at tip T0; deliver run D holds the `second-brain` repo lease; the job carries `task_seq`, `title`, `created`.
1. The worker builds path P from the job and `notes_dir`, the note bytes (blob B), commits C on T0, writes `intent.json {ref, expected_old: T0, commit: C, path: P, blob: B}`, pushes; main = C.
2. Fault before `result.json`; meanwhile another client pushes C2 on top of C.
3. Restart; attempt 2; Recover finds `intent.json`. **Expect:** fetch, `merge-base --is-ancestor C origin/main` true, no push.
4. **Expect:** `ended(succeeded)` with `delivery.v1 {delivered, ref: P, commit: C, blob: B, recovered: true}`; T `done(delivered)`; one commit adds P.
- **G-3b · no intent was written.** **Expect:** the push runs once; `recovered: false`.
- **G-3c · a new attempt the next day.** A later stage run delivers T again after UTC midnight. **Expect:** the same P and B (the date is `created`, not the clock, G-14); `delivered` with the original commit, no push.
- **G-3d · the path holds another blob.** **Expect:** `rejected(path_exists)` → `failure` gate.
- **G-3e · main moved before the push.** **Expect:** fetch, a new commit and intent, at most 3 tries, then `rejected(push_raced)`.

## L · Lease loss and final usage (X-3, G-10; FR-101, FR-93)
- **L-1 · faro down longer than the TTL while R runs.** L becomes `draining(session_expired)`. Restart: `session_ended`; the watcher reads L with S's secret → `lease_observed(draining)`. **Expect:** `stopping(lease_lost)` + one `stop_job`; `ended(failed: lease_lost)` only after the unit is inactive; attempt 2 in that transaction, its request in S2; never two units of T.
- **L-2 · faro dies after SIGTERM.** **Expect:** the `stop_job` runs again as attempt 2; `StopUnit` is a no-op; one terminal event.
- **L-3 · a result in grace wins (G-1).** **Expect:** `ended(succeeded)`; in that transaction the open `stop_job` closes `cancelled`; it is never dispatched again and nothing logs `stale_run`.
- **L-4 · a watchdog fires while faro is down.** **Expect:** `exit.json {watchdog: stall}`; after restart `ended(failed: stalled)`; no engine timer.
- **L-5 · the grant went stale before the spawn.** **Expect:** `hostres exec` exits 77; no `exec.json`; `failed(lease_lost)`; CLI count 0.
- **L-6 · the slice empties while Collect runs (G-10).** R is `stopping`; the watcher submits `lease_observed(expired, rev 9)` before `stage_run.ended`. **Expect:** accepted in `stopping`, projection stored; `ended` does not overwrite it; a replay of rev 9 is deduped; a lower rev is ignored; the run shows `usage` and `waited_ms` from the terminal view.
- **L-7 · revoke.** An operator revokes L while R runs. **Expect:** `stopping(lease_lost)`; the release answers its tombstone; the terminal view (usage, waits) is stored.

## R · Review 0003 cases
- **R-1 · cancel during retry backoff (G-5).** R `ended(failed: limit)` with `resets_at` in 5 h. **Expect:** attempt 2 is `waiting` with `retry_after`, visible in `/v1/queue` with `retry_backoff`; `task.cancelled` stops it at once (`stopped(cancel)`, no command) and T is `cancelled`; nothing is admitted at `retry_after`.
- **R-2 · cancel of a waiting deliver (G-5).** The deliver run waits for the repo lease. **Expect:** cancel ends it at once; no `pending_intent`; no push ever happens.
- **R-3 · exit 69 (G-6).** hostres is unreachable for 10 s right after `StartTransientUnit`. **Expect:** unit `ExecMainStatus=69`, no `exec.json` → `ended(failed: spawn_error)`, L released `abandoned`, the next attempt per the ladder; never `lost`.
- **R-4 · hostres restored from backup (G-13).** The cursor is `(I2, 50000)`; hostres is restored to seq 1000. **Expect:** `410 cursor_unknown`; cursor reset; re-read from `since=0`; already imported events are dropped by their key; new warnings are notified once; `/health` stays green.
- **R-5 · one-shot warnings (G-13).** Three `lease_wait_long` events arrive. **Expect:** three `hostres.event_imported`, three notifications, no `alerts` row, `/health` green with `hostres_warnings_24h = 3`.
- **R-6 · unknown input kind (G-9).** An input of kind `integration.landed` arrives. **Expect:** `event.rejected {rejected_kind: "integration.landed", schema_invalid}`.
- **R-7 · temp dir before `job.json` (G-9).** Fault after the temp dir and its owner file, before `job.json`. **Expect:** attempt 2 reuses the same dir; after R ends, GC removes it.
- **R-8 · gate default at the deadline.** A `failure` gate passes its deadline with faro down. **Expect:** after restart the first Schedule pass submits `gate.answered(cancel)` by `system`; T `cancelled`; no timer row exists.

## Later
Deploy retry, newer deploy and serial-per-target cases (D-1–D-3 of step 05) move to Ф4 with the G-7 rules (ADR-0001 §Later).
