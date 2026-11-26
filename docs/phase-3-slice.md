# Ф3 slice: vocabulary and implementation steps

Ф3 goal (plan §9): the walking skeleton runs **10 real research tasks** on faro, watched through the **read-only HQ tasks panel** (stop/continue point 2). Step 06 cut everything that exit gate does not need (G-16); this page is the exact Ф3 vocabulary and the ordered steps, each sized to **one** agent run (G-17). Everything listed is live in `contracts/`, `config/work-types/`, `db/migrations/0001_init.sql` and `db/queries/`; nothing of a later phase exists in the repo except as "Later" prose.

## Vocabulary
| what | Ф3 | count |
|---|---|---|
| tables | `events`, `outbox`, `work_types`, `tasks`, `stage_runs`, `invocations`, `gates`, `switches`, `alerts`, `hostres_cursor` | 10 |
| input events | API: `task.submitted`, `task.cancelled`, `gate.answered`, `switch.set` · decisions: `task.claimed`, `stage_run.admitted` (plus `gate.answered`/`switch.set` by `system` at a deadline) · worker and dispatch: `stage_run.started`, `stage_run.ended`, `stage_run.lease_observed`, `command.finished` · engine: `config.applied`, `alert.raised`, `alert.cleared`, `hostres.event_imported` | 14 |
| derived events | `task.state_changed`, `stage_run.created`, `gate.opened`, `gate.closed`, `event.rejected` | 5 |
| commands | `start_job` (payload `job.v1`), `stop_job`, `run_maintenance` (gc, backup; `not_before`), `send_notification` (Discord) | 4 |
| contracts | `common`, `task-spec`, `stage-run`, `run-manifest`, `work-type`, `config`, `event`, `command`, `job`, `gate`, `repo-contract`, `result.research`, `delivery`, `api-read`, `api-write` (`.v1.json`) + `api.v1.yaml`; hostres.v1 vendored at `9a66d09` (21 files) | 15 |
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
- **Before step 1:** hostres Ф2 step 1 (Go module + `contractv1` codegen + contract test, hostres ADR §16). faro step 1 maps the vendored `$id`s to that package.
- **Before step 7:** hostres Ф2 broker and Go client with confirm, cancel by request, terminal views and `410 cursor_unknown` (hostres §16 steps 2–3) on the host.

## Steps (13 faro implementation runs)
Each run starts with its spec-lite `specs/NNNN-*.md` and gets acceptance tests from a separate run. A step owns the config, loaders and write queries it is the first to need.

| # | spec-lite | needs | builds | done when |
|---|---|---|---|---|
| 1 | `0001-module-contracts` | hostres Ф2 step 1 | Go module and lint (`exhaustive`, `go-arch-lint`, no `regexp` anywhere, core import bans); `make contracts`: go-jsonschema types for the 15 schemas with hostres `$id`s mapped to `contractv1`, wire copy of `result.research`; Go tests that replace `validate_contracts.py` (schemas, examples, regex scan, DDL markers, pin both ways) | every example round-trips; CI green; validator deleted |
| 2 | `0002-spikes` | — (parallel to 1) | claude fixtures: `stream-json` + `--json-schema`, `--resume` + `--json-schema`, a run without valid output, `--input-format stream-json`; the rate-limit and `rate_limit_event` shapes **harvested from v1 logs** (`~/dev/shuffler/data/logs`, 2,568 files, read only), never provoked; read-only check of user-unit sandbox properties | fixtures committed; ADR-0003/0004 record outcome or fallback |
| 3 | `0003-core-task` | 1 | `core/task` (task and run lifecycle, ladder with `retry_after`, gates from `x-faro-gate-kinds`, pending intent, `lease_observed` by rev, `stage_run.ended` closing commands), `core/graph`, the work-type loader (graph rules over decoded declarations) | table tests per transition; R-1, R-2, L-3, L-6 at core level |
| 4 | `0004-core-queue-ops` | 3 | `core/queue` `Schedule` (claim, admit with route and repo lease, gate default and switch expiry at deadlines, wait split), `core/ops` (switches, alerts, maintenance rows with `not_before`), `notify.For`, derived ids with one shared cursor | property tests FR-23, FR-27; byte-equal replay with shuffled maps; R-8 |
| 5 | `0005-store-config` | 4 | goose `0001`, sqlc for the snapshot and every write query the engine needs, the config TOML loader (FR-75) and `config.applied` snapshot | migration up/down; each owner's columns written only by its queries; config fixtures accept/reject |
| 6 | `0006-engine-intake` | 5 | engine loop (one input per transaction, `NextDeadline` wake-up), outbox with attempt claims and `stale_attempt`, `CloseRunCommands`, intake with aliases and `submit_sha256`, the 4 write endpoints with unix-peer and token auth | kill -9 tests of engine transactions; FR-1–FR-3, FR-105, FR-107 |
| 7 | `0007-leases` | 6, hostres broker | `leases`: sessions file `{current, retiring[]}`, submit/replay of the stored request, cancel by request that never replays in a newer session, lease watcher (`OpenLeases`, `SettleLease`), event subscriber with the `(instance_id, seq)` cursor and resync | G-2e, L-6, L-7, R-4, R-5 on a fake hostres; one `realproc` run against the real broker |
| 8 | `0008-worker` | 7 | `job.v1` worker with a fake payload: deterministic paths, `lease.json`, `hostres exec` units, Recover/Attach/Stop/Collect, stop handler reporting `started` first, exit-code table, temp dirs and workspaces `dir`, `ro-main`, `ro-main-set`, run dir files and manifest | G-1a–g, G-2a–e, L-1–L-5, R-3, R-7 on fakes; FR-99–FR-101, FR-108, FR-109 |
| 9 | `0009-claude-runner` | 2, 8 | claude adapter (structured output or fallback, repair turn, classification from fixtures, invocations), watchdogs in `faro worker exec`, transcript pointer, role loading (agent-skills `role.yaml` + `[roles.<id>]` + prompt assembly), permissions (allowlist, sandbox or fallback, post-run checks) | fake-CLI suite over the step-2 fixtures plus one `realproc` run per workspace kind; FR-19–FR-21, FR-28–FR-30, FR-36–FR-39, FR-58, FR-95–FR-98 |
| 10 | `0010-vault` | 8 | vault lane under the repo lease: path from job inputs and `notes_dir`, front-matter, intent, probe, `push --porcelain`, `push_raced` | G-3a–e on a disposable remote; FR-65, FR-102 |
| 11 | `0011-read-api-cli` | 6 | the 7 read operations (task list and detail with timeline, stage run, queue, events, insights, health skeleton) and CLI verbs `faro task create/cancel/show/list`, `faro gate answer`, `faro switch set` | API fixtures validate against `api-read.v1`; FR-26, FR-71–FR-74 |
| 12 | `0012-ops` | 7, 11 | `/health` complete, JSON logs, health checker alerts, Discord `send_notification`, GC and backup with restore check, user unit and config install notes | FR-68, FR-80–FR-84, FR-90; R-5 end to end |
| 13 | `0013-killmatrix` | 9, 10, 12 | the end-to-end kill matrix on the integrated path with fault points before and after grant, spawn, kill, push and result commit | the release gate G-1–G-3 plus L and R cases pass integrated; NFR-11 |

**Honest total.** 13 faro implementation runs and 13 acceptance runs, plus the hostres prerequisites, the HQ read-only tasks panel (1 run in the HQ repo, after step 11) and the 10 real research tasks (after step 13; the Ф3 exit). Steps 1 and 2 can run in parallel, as can 9 and 10, and 11 with 7–10. The step-05 plan said 8 runs; review 0003 measured that plan at 11–13 with its old scope. The cuts removed whole subsystems (timers, deps, drafts, comments, workspaces rows, report, phase patching); what they buy is that each of the 13 steps now fits one run with its tests, where four of the old 8 needed 1.5–2.5 runs each. Without the cuts the same split would need about 16. Plan §9 said 5–6 runs before observability, session capture and the recovery contracts were added.
