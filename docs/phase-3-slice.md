# Ф3 slice: vocabulary and implementation steps

Ф3 goal (plan §9): the walking skeleton runs 10 real research tasks on faro (stop/continue point 2). This page is the exact vocabulary Ф3 builds after the step-04 cuts, and the ordered steps that build it. Everything here is live in `contracts/`, `config/work-types/`, `db/migrations/0001_init.sql` and `db/queries/*.sql`; later phases are in the `next/` locations (F-32).

## Vocabulary

### Tables (16), `0001_init.sql`
`events`, `outbox`, `work_types`, `tasks` (with `spec_json`), `task_repos`, `task_deps`, `task_comments`, `workspaces`, `stage_runs`, `invocations`, `repo_leases` (vault lane), `gates`, `switches`, `timers`, `alerts`, `artifacts`.

### Events (34), `event.v1`
| origin | kinds |
|---|---|
| input: human/API (11) | `task.submitted`, `task.edited`, `task.released`, `task.parked`, `task.cancelled`, `dep.linked`, `dep.unlinked`, `comment.added`, `gate.answered`, `switch.set`, `switch.cleared` |
| input: scheduler decisions (3) | `task.claimed`, `stage_run.admitted`, `dep.failed` |
| input: worker, leases and dispatch (7) | `stage_run.started`, `stage_run.succeeded`, `stage_run.failed`, `stage_run.stopped`, `stage_run.lease_observed`, `command.completed`, `command.failed` |
| input: engine (4) | `timer.fired`, `config.applied`, `alert.raised`, `alert.cleared` |
| derived by core (9) | `task.state_changed`, `stage_run.created`, `stage_run.stop_requested`, `gate.opened`, `gate.reminded`, `gate.resolved`, `gate.cancelled`, `switch.expired`, `event.rejected` |

### Commands (5), `command.v1`
`start_job` (payload `job.v1`), `stop_job`, `remove_workspace`, `run_maintenance` (gc, backup), `send_notification` (Discord).

### Contracts (21 + OpenAPI + vendored hostres.v1)
`common`, `task-spec`, `task`, `stage-run`, `run-manifest`, `work-type`, `role-bridge`, `routing`, `config`, `event`, `command`, `job`, `gate`, `wait-reason`, `switch`, `repo-contract`, `result.research`, `result.report`, `delivery`, `api-read`, `api-write` (all `.v1.json`), plus `api.v1.yaml` (17 paths). hostres.v1 is vendored, not mirrored: `contracts/hostres/v1/` (23 files) at the commit in `PIN.json`.

### Work-type declarations (2)
`research` (intake aliases `research.repo`, `research.multi`, `research.web`; workspace dir / ro-main / ro-main-set by repo count) and `report`. Both: `execute` → `deliver(vault)`.

### Enums
| enum | Ф3 values |
|---|---|
| stage kinds | `execute`, `deliver` |
| task states | `draft`, `queued`, `running`, `blocked`, `done`, `cancelled` |
| stage-run states | `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed`, `stopped` |
| failure classes | `limit`, `auth`, `transient`, `stalled`, `lost`, `spawn_error`, `lease_lost`, `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation`, `unreconciled` |
| stop causes / reasons | `cancel`, `lease_lost` (watchdogs end as failure classes inside the unit) / `cancel` |
| routing keys | `done`, `blocked`, `delivered`, `rejected` |
| outcome codes | `delivered`, `cancelled` |
| gate kinds → options | `decision` → agent options, `cancel`; `failure` → `cancel`, `retry`, `extend_budget`; `dependency_failed` → `wait`, `cancel`, `continue_without` |
| gate effects | `resume` (same stage), `cancel`, `park` |
| switches | `pause`, `agent_slots` (scope `global`) |
| wait reasons | `dependency`, `paused`, `priority`, `agent_slots`, `no_eligible_account`, `hostres_unavailable`, `hostres_queued`, `retry_backoff`, `repo_integration_lease` |
| alert kinds | `hostres_unreachable`, `hostres_contract`, `hostres_session_lost`, `hostres_event`, `maintenance_failed`, `notification_failed`, `switch_expired`, `liveness_query_failed`, `cli_untested_version`, `engine_lag`, `outbox_stuck`, `disk_low` |
| cli / permissions / workspaces / profiles | `claude` / `ro`, `web` / `worktree` (vault lane), `ro-main`, `ro-main-set`, `dir` / `agent`, `light` |
| reject reasons | `schema_invalid`, `invalid_transition`, `unknown_entity`, `not_allowed_actor`, `gate_closed`, `unknown_option`, `stale_run`, `dependency_cycle`, `paused`, `stale_attempt` |
| hostres projections | lease states and end reasons, wait reasons and `wait_ms_by_reason` keys of the pin, each `+ unknown`; gpu `none`, `exclusive` |
| artifacts / invocations / timers | `cli_stdout`, `cli_stderr`, `prompt`, `result`, `document`, `manifest` / `initial`, `repair`, `resume` / `gate_deadline`, `retry_backoff`, `switch_expiry`, `maintenance`, `workspace_gc` |

### Not in Ф3
Hold, drain, steer, checkpoints, checks, review, integrate, deploy, verify, quota pools and readings, cooldowns and auth blocks, task pins and grants, codex and agy, FTS search, Hermes import, micro, dev.multi, remote workers. Ф3 routing: one claude account, `usage_source: null`, no pools; `limit` waits on a `retry_backoff` timer until the reset time; `auth` opens a `failure` gate.

## Steps (8 faro implementation runs, a planning estimate; X-20)
Each run starts with its spec-lite `specs/NNNN-*.md` and gets acceptance tests from a separate run. Requirement ranges list only Ф3 requirements.

| # | spec-lite topic | prerequisite | builds | done when |
|---|---|---|---|---|
| 1 | `0001-spikes`: CLI flags, codegen, unit sandbox | — | recorded claude fixtures: `stream-json` + `--json-schema`, `--resume` + `--json-schema`, a run without valid output, a rate-limited run, `--input-format stream-json` (F-24, F-35); go-jsonschema on `common`, `event`, `job`, `task-spec` round-tripping every example, with the vendored hostres `$id`s mapped to `contractv1` (F-27); read-only check of user-unit sandbox properties (F-34) | fixtures committed; ADR-0003/0004 record the outcome or the fallback |
| 2 | `0002-skeleton-contracts-store`: module, codegen, store | 1 | Go module and lint (`exhaustive`, `go-arch-lint`, no `regexp` anywhere, core import bans); `make contracts`; goose with `0001`; sqlc; Go tests replacing `validate_contracts.py`, the hostres pin both ways included (§10) | CI green; validator retired |
| 3 | `0003-core`: pure core | 2 | `core/task` (lifecycle, ladder, gates from `x-faro-gate-kinds`, pending intent, `lease_observed`), `core/graph`, `core/queue`, `core/ops`, `notify.For(input, derived)`; derived ids (X-17) | table tests per transition; property tests FR-23, FR-27; byte-equal replay of a production-shaped transition |
| 4 | `0004-engine-outbox-intake`: write path | 3 | engine loop, outbox with attempt claims and `stale_attempt`, stop_job not serialised behind start_job, timer scanner, intake with aliases and `submit_sha256`, write API | kill -9 tests **of engine transactions only** (an input, its derived events and outbox rows commit together or not at all); FR-1–FR-6, FR-8 |
| 5 | `0005-worker-lifecycle`: acquire, start, attach, stop, recover | **hostres Ф2 broker and Go client** (confirm, cancel by request) on the host; 4 | `job.v1` worker with a fake payload: hostres session (resume by heartbeat, new-session reconcile), stored request and replay, `hostres exec` units, Recover/Attach/Stop/Collect, cancel by request, `lease_observed`, receipts and drain settle, temp dirs (X-18) | G-1a–d, G-1f, G-2 and L-1–L-5 on fakes plus one `realproc` run against the real broker; FR-40, FR-41, FR-99–FR-101, FR-104 |
| 6 | `0006-claude-runner`: CLI execution and capture | 5 | claude adapter (structured output or fallback, repair turn, classification, invocations as the only usage), watchdogs in `faro worker exec`, transcript pointer, manifest, permissions (allowlist, sandbox or fallback, post-run checks), workspaces `dir`, `ro-main`, **`ro-main-set`** | a fake-CLI suite plus one `realproc` run per workspace kind; FR-28–FR-30, FR-36–FR-39, FR-58, FR-95–FR-98 |
| 7 | `0007-vault-read-api-cli`: deliver and read | 6 | vault lane under the repo lease (note path, front-matter, intent, probe, `push --porcelain`, `push_raced`), `/v1` reads, CLI verbs `faro task …`, `faro gate answer` | intake to a pushed vault note on a disposable remote; G-3 on fakes; FR-65, FR-71, FR-73, FR-74, FR-94, FR-102 |
| 8 | `0008-ops-killmatrix`: run it for real | 7 | `/health`, JSON logs, alerts, hostres `/v1/events` subscriber (key and cursor, X-14), Discord, GC, backup and restore check, switch API, user unit and config; **the end-to-end kill matrix** on a disposable git remote with fault points before and after grant, spawn, kill, push and result commit | the release gate G-1–G-3 passes on the integrated path; FR-75–FR-84, FR-90–FR-93; NFR-11 |

Tracked separately, not counted in the 8: the acceptance-test runs (one per step), the adjacent HQ read-only tasks panel (HQ repo, after step 7), and the 10 real research tasks (after step 8; the Ф3 exit). Plan §9 said 5–6 runs; the count grew with observability (decision 5), session capture (decision 6), and the recovery contracts of review 0002.
