# Ф3 slice: vocabulary and implementation steps

Ф3 goal (plan §9): the walking skeleton runs **10 real research tasks** on faro, watched through the **read-only HQ tasks panel** (stop/continue point 2). Step 06 cut everything that exit gate does not need (G-16); this page is the exact Ф3 vocabulary and the ordered steps, each sized to **one** agent run (G-17) and, since step 07, gated on the hostres Ф2 step that delivers what it needs (V-15, V-16). Everything listed is live in `contracts/`, `config/work-types/`, `db/migrations/0001_init.sql` and `db/queries/`; nothing of a later phase exists in the repo except as "Later" prose.

## Vocabulary
| what | Ф3 | count |
|---|---|---|
| tables | `events`, `outbox`, `work_types`, `tasks`, `stage_runs`, `invocations`, `gates`, `switches`, `alerts`, `hostres_cursor` | 10 |
| input events | API: `task.submitted`, `task.cancelled`, `gate.answered`, `switch.set` · decisions: `task.claimed`, `stage_run.admitted` (plus `gate.answered`/`switch.set` by `system` at a deadline) · worker and dispatch: `stage_run.started`, `stage_run.ended`, `stage_run.lease_observed`, `command.finished` · engine: `config.applied`, `alert.raised`, `alert.cleared`, `hostres.event_imported` | 14 |
| derived events | `task.state_changed`, `stage_run.created`, `gate.opened`, `gate.closed`, `event.rejected` | 5 |
| commands | `start_job` (payload `job.v1`), `stop_job`, `run_maintenance` (gc, backup; `not_before`), `send_notification` (Discord) | 4 |
| contracts | `common`, `task-spec`, `stage-run`, `run-manifest`, `work-type`, `config`, `event`, `command`, `job`, `gate`, `repo-contract`, `result.research`, `delivery`, `api-read`, `api-write` (`.v1.json`) + `api.v1.yaml`; hostres.v1 vendored at `a7876d2` (21 files) | 15 |
| API operations | `GET /v1/tasks`, `POST /v1/tasks`, `GET /v1/tasks/{id}`, `POST /v1/tasks/{id}/cancel`, `GET /v1/stage-runs/{id}`, `GET /v1/queue`, `POST /v1/gates/{id}/answer`, `GET /v1/events`, `POST /v1/switches`, `GET /v1/insights/{name}`, `GET /v1/health` | 11 |
| queries | `queue.sql` (snapshot, dispatch, G-1/G-10/G-13 writes), `read_api.sql` | 35 |
| declarations | `research` (aliases `research.repo`, `research.multi`, `research.web`): execute → deliver(vault) | 1 |

| enum | Ф3 values |
|---|---|
| task states | `queued`, `running`, `blocked`, `done`, `cancelled` |
| stage kinds / run states | `execute`, `deliver` / `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed`, `stopped` |
| failure classes | `limit`, `auth`, `transient`, `stalled`, `lost`, `spawn_error`, `lease_lost`, `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` |
| stop causes | `cancel`, `lease_lost` |
| gates → options | `decision` → agent options, `cancel`; `failure` → `cancel`, `retry`, `extend_budget` (effects `resume`, `cancel`) |
| switches | `pause` (0/1), `agent_slots` (global) |
| live wait reasons | `paused`, `priority`, `agent_slots`, `account_busy`, `retry_backoff`, `repo_lease`, `hostres_unavailable`, `hostres_queued` |
| alert kinds | `hostres_unreachable`, `hostres_contract`, `hostres_session_lost`, `maintenance_failed`, `notification_failed`, `liveness_query_failed`, `cli_untested_version`, `engine_lag`, `outbox_stuck`, `disk_low` |
| cli / permissions / workspaces / profiles | `claude` / `ro`, `web` / `dir`, `ro-main`, `ro-main-set`, `worktree` (vault lane) / `agent`, `light` |
| hostres projections | lease states, end reasons, wait reasons (incl. `grant_preparing`) and `wait_ms_by_reason` keys of the pin, each `+ unknown`; gpu `none`, `exclusive` |

**Cut from Ф3 in step 06** (designed by their phase; ADRs §Later): `contracts/next/`, migrations 0002–0004, `db/queries/next/`, `config/work-types/next/`, the validator's phase patching; the `timers` table and `timer.fired`; `workspaces`, `remove_workspace`, `task_comments`, `report`; drafts and edits, dependencies and `dependency_failed`, gate reminders, `artifacts` and `repo_leases` tables (columns on `stage_runs` instead), `task_repos`, `routing`/`role-bridge`/`switch`/`wait-reason`/`task` files (folded), the release-receipt projection, `/v1/routing`, `/v1/gates`, the SSE stream, comments, deps and edit endpoints.

## Prerequisites in hostres (not counted below)
hostres ADR-0001 §16 delivers Ф2 in five steps; scenario S-16 lists what each must pass. faro gates on them per step (V-15, P-1):

| hostres Ф2 step | delivers | faro steps gated on it |
|---|---|---|
| H1 | Go module, `contractv1` codegen, contract test | 1 |
| H3 | slots-mode API (sessions, leases, tombstones, **lookup by request**, events and cursor), reclaim phase A, **Go client** | 7 (fake hostres and slots-daemon tests) |
| H4 | cgroup mode, **confirm with slice verification**, phase B, **`hostres exec`** | 8 (`hostres exec` units) |
| H5 | CLI `run` and admin, `realproc`, **install on the host** | 10 and 14, the only steps with real-host checks |

faro's step numbers 1, 7 and 8 match hostres S-16; its "steps 8–13 on the host" are the real-host checks of steps 10 and 14 here.

## Steps (14 faro implementation runs)
Each run starts with its spec-lite `specs/NNNN-*.md` and gets acceptance tests from a separate run. A step owns the config, loaders and write queries it is the first to need. **Ownership (V-16, P-2):** a complete scenario belongs to the step that delivers its last piece (column "owns"); an earlier step claims only its component boundary ("at core level", "on a fake"); step 14 reruns all of them integrated.

| # | spec-lite | needs (faro / hostres) | builds | done when (component boundary) | owns |
|---|---|---|---|---|---|
| 1 | `0001-module-contracts` | — / H1 | Go module and lint (`exhaustive`, `go-arch-lint`, no `regexp` anywhere, core import bans); `make contracts`: go-jsonschema types for the 15 schemas with hostres `$id`s mapped to `contractv1`, wire copy of `result.research`; Go tests that replace `validate_contracts.py` (schemas, examples, regex scan, DDL markers, pin both ways) | every example round-trips; CI green; validator deleted | — |
| 2 | `0002-spikes` | — (parallel to 1) | claude fixtures: `stream-json` + `--json-schema`, `--resume` + `--json-schema`, a run without valid output, `--input-format stream-json`; the rate-limit and `rate_limit_event` shapes **harvested from v1 logs** (`~/dev/shuffler/data/logs`, 2,568 files, read only), never provoked; read-only check of user-unit sandbox properties | fixtures committed; ADR-0003/0004 record outcome or fallback | — |
| 3 | `0003-core-task` | 1 | `core/task` (task and run lifecycle, a recorded cancel first at `ended` (V-11), ladder with `retry_after`, gates from `x-faro-gate-kinds`, pending intent, `lease_observed` by `(history_gen, rev)`, `stage_run.ended` closing commands), `core/graph`, the work-type loader | table tests per transition; at core level: R-1, R-2, L-3, L-3b, L-6, R-9 (settle rule) | — |
| 4 | `0004-core-queue-ops` | 3 | `core/queue` `Schedule` (claim, admit with route and repo lease, gate default and a switch expiry naming its row (V-7), wait split from the kept `retry_after`), `core/ops` (switches, alerts, maintenance rows with `not_before`), `notify.For`, derived ids with one shared cursor | property tests FR-23, FR-27; byte-equal replay with shuffled maps; at core level: R-8, R-10, R-11 | — |
| 5 | `0005-store-config-roles` | 4 | goose `0001`, sqlc for the snapshot and every write query the engine needs, the config TOML loader (FR-75) and `config.applied` snapshot; **role manifests**: resolve the agent-skills commit that `config.applied` records, load `role.yaml` at it plus `[roles.<id>]`, validate ceiling, model and compatible work types (FR-19; moved from step 9, V-15) | migration up/down; each owner's columns written only by its queries; the V-5/V-6/V-10 SQL probes as Go tests; config and role fixtures accept/reject | — |
| 6 | `0006-engine-intake` | 5 | engine loop (one input per transaction, Schedule to a fixed point with one `now`, then `NextDeadline(now)`, V-6), outbox with attempt claims that re-check run state and stops (V-10), `stale_attempt`, `CloseRunCommands`, intake with aliases, `submit_sha256` and the role check, the 4 write endpoints with unix-peer and token auth | kill -9 tests of engine transactions; FR-1–FR-3, FR-19, FR-105, FR-107 | G-1f, G-2f, R-2, R-6, R-8, R-10, R-11 |
| 7 | `0007-leases` | 6 / H3 | `leases`: sessions file `{current, retiring[]}` kept until every durable submit intent is resolved (V-4), submit/replay of the stored request, **resolve** (replay or lookup by request) and cancel by request that never replays in a newer session, lease watcher (`OpenLeases`, `SettleLease`, events as triggers, V-2), history reset and re-read (V-5), event subscriber with the `(instance_id, seq)` cursor | on a fake hostres and the H3 slots daemon: the resolve step of G-2e, the cursor part of R-4 | L-8, R-9 |
| 8 | `0008-worker` | 7 / H4 | `job.v1` worker with a fake payload: deterministic paths, `lease.json`, `hostres exec` units, Recover/Attach/Stop/Collect, the stop handler resolving the lease before `started` (V-3), Recover's lookup path (V-4), exit-code table, temp dirs and workspaces `dir`, `ro-main`, `ro-main-set`, run dir files and manifest | on fakes; FR-99–FR-101, FR-108, FR-109 | G-1a–d, G-1g, G-1h, G-2 (steps 1–4), G-2b–e, L-1, L-2, L-3, L-3b, L-5, L-6, L-7, R-3 |
| 9 | `0009-claude-runner` | 2, 8 | runner and capture: claude adapter (argv, stream decode, structured output or fallback, repair turn, classification from fixtures, invocations), watchdogs in `faro worker exec`, transcript pointer, prompt assembly from step 5's roles | fake-CLI suite over the step-2 fixtures; FR-21, FR-28–FR-30, FR-36–FR-39, FR-95–FR-98 | L-4 |
| 10 | `0010-permissions-realproc` | 9 / H5 | permissions (allowlist, sandbox properties or the fallback with `sandbox: degraded`, docker shim, post-run checks); `realproc` runs on the host: one per workspace kind, and the leases run against the installed broker (moved from step 7) | FR-20, FR-58; every `realproc` run green | — |
| 11 | `0011-vault` | 8 | vault lane under the repo lease: research from the job (V-9), intent in `delivery_dir` with the first path kept (V-14), path from job inputs and `notes_dir`, front-matter, probe, `push --porcelain`, `push_raced` | on a disposable remote; FR-65, FR-102 | G-1e, G-3a–g |
| 12 | `0012-read-api-cli` | 6 | the 7 read operations (task list and detail with timeline, stage run, queue, events, insights, health skeleton) and CLI verbs `faro task create/cancel/show/list`, `faro gate answer`, `faro switch set` | API fixtures validate against `api-read.v1`; FR-26, FR-71–FR-74 | R-1 |
| 13 | `0013-ops` | 7, 12 | `/health` complete, JSON logs, health checker alerts, Discord `send_notification`, GC (with the delivery-dir rule) and backup with restore check, user unit and config install notes | FR-68, FR-80–FR-84, FR-90 | R-4, R-5, R-7 |
| 14 | `0014-killmatrix` | 10, 11, 13 / H5 | the integrated rerun of **every** scenario on the host, with fault points before and after grant, spawn, kill, push and result commit | the release gate G-1–G-3 plus all L and R cases pass integrated; NFR-11 | P-2 |

P-1 is checked at the start of every step against the table above.

**Honest total: 14 faro implementation runs and 14 acceptance runs**, plus the HQ read-only tasks panel (1 run in the HQ repo, after step 12) and the 10 real research tasks (after step 14; the Ф3 exit). The hostres prerequisites H1, H3, H4 and H5 are not counted. The step-06 count of 13 grows by one because its step 9 was two runs: runner and capture (9) and permissions plus every real-process check (10). Role loading moves from step 9 to step 5. Steps 7 and 8 are the largest: step 07 added lookup, retiring-secret and history-reset work to 7, and lease resolution to 8. If either needs 1.5 runs, as review 0003 measured for the old plan, the total is 15–16. Parallel: 2 with 1; 11 and 12 with 9–10; 13 after 12. Critical path: 1 → 3 → 4 → 5 → 6 → 7 → 8 → 9 → 10 → 14 (10 runs) plus the waits for H3, H4 and H5. The step-05 plan said 8 runs, and plan §9 said 5–6 runs before observability, session capture and the recovery contracts were added.
