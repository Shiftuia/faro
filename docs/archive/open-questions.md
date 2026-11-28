> Historical, not authoritative. Current: docs/decisions.md and docs/SPEC.md §1.

# Open questions for Dima

Status: step 07 (the last design step). Only decisions that remain. Each has a default that the ADRs, contracts and DDL already apply, so another answer is a small amendment.

| # | question | default (applied) | alternative and cost |
|---|---|---|---|
| Q9 | **Scope of "no `regexp` import".** The lint can check only faro's own packages; dependencies (the JSON Schema validator, maybe the SQLite driver and `go-systemd`) may import `regexp` internally. | The lint covers every package of the faro module, tests included; third-party code is not checked. No schema uses `pattern`, so no regex is ever evaluated. Same answer as hostres open question 2. | Also forbid dependencies that import `regexp` (`go list -deps` in CI): we would write our own schema checks and D-Bus calls (several hundred lines). |
| Q10 | **A hostres lease is lost while its run is running** (faro down longer than the 300 s TTL, or an operator revoke). | Stop the run (`lease_lost`) and resume it under a new lease; the work since the last checkpoint is lost, but the host never runs unaccounted work. | Let the run finish and accept its result: no lost work, but the unit runs outside any granted lease until it ends. |
| Q11 | **Ф3 scope:** Discord notifications for gates and alerts, and the wall budget (FR-38). | Both in Ф3 (about half a run): the 10 real tasks need someone to see gates without polling, and a looping agent is caught by no other watchdog. | Both in Ф4: gates seen only through the CLI and HQ; a runaway agent ends only by stall or by hand. |
| Q12 | **Ф4: outcome after a verified rollback.** | `done(rolled_back)`: the code landed, so dependent children proceed. | `failed(rolled_back)`: honest for deploy statistics, but children are blocked. |
| Q13 | **Quota-aware routing in Ф3.** Ф3 runs one claude account with Opus only. | No pools in Ф3; a `limit` waits until the reset time (`retry_after`). Pools, readings and cooldowns arrive in Ф4 with codex. | Pools in Ф3: two tables, a usage collector and `/v1/routing`; needed only if Ф3 should also use Fable. |
| Q15 | **Cuts beyond the brief's list (step 06).** Also cut to Ф4: drafts and edits, dependencies and the `dependency_failed` gate, gate reminders, the SSE stream, `/v1/routing`, `/v1/gates`; and folded into columns: `artifacts`, `repo_leases`, `task_repos`. | Cut: the 10 exit tasks are independent, queued at once, and watched by a polling HQ panel. | Keep drafts and deps in Ф3: two tables, five event kinds, a gate kind and about half a run. |
| Q16 | **Faro Ф3 is 14 runs, not 8** (step 07: 13 → 14, the old step 9 split into runner/capture and permissions/real-process; V-15, V-16). Each step is one run with its tests and its hostres gate (phase-3-slice.md). | 14 implementation runs plus 14 acceptance runs; steps 7 and 8 are the largest and are split only if one overruns (then 15–16); 1/2 and 11/12 run in parallel. | Split 7 (leases: sessions and resolve vs. watcher and history reset) and 8 now: 16 runs planned, fewer overrun surprises. Merging back to 8–10 risks the 1.5–2.5× overrun review 0003 measured. |
| Q18 | **A recorded cancel beats a result that arrives in grace (V-11).** A research result that lands during the stop grace after a cancel is stored on the stage run but not delivered. | The task ends `cancelled`; the result stays readable in `GET /v1/stage-runs/{id}`. A cancel means "stop this task", even if the agent just finished. | A result in grace still advances the task (deliver runs): no finished work is lost, but a cancel no longer means "nothing more happens", and the cancel–result race decides the outcome. |
| Q17 | **Wait attribution granularity (decision 5).** A decision's wait split is computed from durable rows only (G-14): `paused`, `retry_backoff`, and the rest as `contention` (slots, priority, account, repo lease); hostres keeps its own per-reason split. | Three buckets in Ф3. | Per-reason contention: a persisted fold per waiter, updated in every transaction that changes its primary reason (a column per waiter and a write per pass). |

No place was found that still needs a regex. Ids are `format: uuid`, order and fences are integers, AC ids are integers, and hex SHAs, UTC `Z`, absolute paths and env var names are checked by decoding or byte loops.

## Decided
- **Step 05 defaults (Dima accepted all five on 26.11).**
  - Deterministic ids are derived from the input id (UUIDv7 with random bits from `sha256(input id ‖ k)`), not recorded allocations.
  - Watchdogs run inside `faro worker exec`; the stop causes `stall` and `budget` are gone.
  - Worker intents live in the run dir (`intent.json`, now also `lease.json`), not in engine events.
  - Self-deploy (Ф4) stops the daemon for the window instead of an online quiesce (was Q14).
  - Deliver stages run as `hostres exec` units under a `light` lease, so every payload is fenced.
- **Step 02 (Randy, 26.11; Dima confirmed Q1, Q4 and the HQ panel).** Q1: v1 runs no work while faro is built. Q2: accounts are ordered by weekly headroom, then config order (Ф4). Q3: a gate default applies by itself only if it stops. Q4: gate answers come from the CLI and Discord; HQ answers later. Q5: Ф4 ships claude and codex; agy follows its fixtures. Q6: self-deploy waits for zero active runs. Q7: intake is accepted and queued while paused; `reject_if_paused` is the opt-out. Q8: role facts live in the `[roles.<id>]` bridge. Minimal HQ tasks panel in Ф3.
- **Step 04 (brief decisions 1–8):** UUIDv7 ids with integer seq; no regex; per-model quota pools (`applies_to`, Ф4); observability first-class; agent session capture in Ф3; hostres alignment with no yield and no borrow.
- **Step 06 (brief, binding):** cut first (G-16, G-17), then fix; Ф4–Ф6 only as prose; no `timers`; `workspaces`, `remove_workspace`, `task_comments`, `report` deferred; the manifest embeds `stage-run.v1`.
- **hostres defaults accepted:** faro session TTL 300 s; hostres alerts reach faro through `/v1/events` from Ф3; queue order inside a class is FIFO by lease seq.
