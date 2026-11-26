# Ф3 slice: vocabulary and implementation steps

Ф3 goal (plan §9): the walking skeleton runs 10 real research tasks on faro (stop/continue point 2). This page is the exact vocabulary Ф3 builds after the step-04 cuts, and the ordered steps that build it. Everything here is live in `contracts/`, `config/work-types/`, `db/migrations/0001_init.sql` and `db/queries/*.sql`; later phases are in the `next/` locations (F-32).

## Vocabulary

### Tables (16), `0001_init.sql`
`events`, `outbox`, `work_types`, `tasks` (with `spec_json`), `task_repos`, `task_deps`, `task_comments`, `workspaces`, `stage_runs`, `invocations`, `repo_leases` (vault lane), `gates`, `switches`, `timers`, `alerts`, `artifacts`.

### Events (33), `event.v1`
| origin | kinds |
|---|---|
| input: human/API (11) | `task.submitted`, `task.edited`, `task.released`, `task.parked`, `task.cancelled`, `dep.linked`, `dep.unlinked`, `comment.added`, `gate.answered`, `switch.set`, `switch.cleared` |
| input: scheduler decisions (3) | `task.claimed`, `stage_run.admitted`, `dep.failed` |
| input: worker and dispatch (6) | `stage_run.started`, `stage_run.succeeded`, `stage_run.failed`, `stage_run.stopped`, `command.completed`, `command.failed` |
| input: engine (4) | `timer.fired`, `config.applied`, `alert.raised`, `alert.cleared` |
| derived by core (9) | `task.state_changed`, `stage_run.created`, `stage_run.stop_requested`, `gate.opened`, `gate.reminded`, `gate.resolved`, `gate.cancelled`, `switch.expired`, `event.rejected` |

### Commands (5), `command.v1`
`start_job` (payload `job.v1`), `stop_job`, `remove_workspace`, `run_maintenance` (gc, backup), `send_notification` (Discord).

### Contracts (21 + OpenAPI)
`common`, `task-spec`, `task`, `stage-run`, `run-manifest`, `work-type`, `role-bridge`, `routing`, `config`, `event`, `command`, `job`, `gate`, `wait-reason`, `switch`, `repo-contract`, `result.research`, `result.report`, `delivery`, `api-read`, `api-write` (all `.v1.json`), plus `api.v1.yaml` (17 paths).

### Work-type declarations (2)
`research` (intake aliases `research.repo`, `research.multi`, `research.web`; workspace dir / ro-main / ro-main-set by repo count) and `report`. Both: `execute` → `deliver(vault)`.

### Enums
| enum | Ф3 values |
|---|---|
| stage kinds | `execute`, `deliver` |
| task states | `draft`, `queued`, `running`, `blocked`, `done`, `cancelled` |
| stage-run states | `waiting`, `starting`, `running`, `stopping`, `succeeded`, `failed`, `stopped` |
| failure classes | `limit`, `auth`, `transient`, `stalled`, `lost`, `spawn_error`, `lease_lost`, `budget_exhausted`, `invalid_output`, `protocol_error`, `permission_violation` |
| stop causes / reasons | `cancel`, `stall`, `budget`, `lease_lost` / `cancel` |
| routing keys | `done`, `blocked`, `delivered`, `rejected` |
| outcome codes | `delivered`, `cancelled` |
| gate kinds → options | `decision` → agent options, `cancel`; `failure` → `cancel`, `retry`, `extend_budget`; `dependency_failed` → `wait`, `cancel`, `continue_without` |
| gate effects | `resume` (same stage), `cancel`, `park` |
| switches | `pause`, `agent_slots` (scope `global`) |
| wait reasons | `dependency`, `paused`, `priority`, `agent_slots`, `no_eligible_account`, `hostres_unavailable`, `hostres_queued`, `retry_backoff`, `repo_integration_lease` |
| alert kinds | `hostres_unreachable`, `hostres_contract`, `hostres_session_lost`, `hostres_event`, `maintenance_failed`, `notification_failed`, `switch_expired`, `liveness_query_failed`, `cli_untested_version`, `engine_lag`, `outbox_stuck`, `disk_low` |
| cli / permissions / workspaces / profiles | `claude` / `ro`, `web` / `worktree` (vault lane), `ro-main`, `ro-main-set`, `dir` / `agent`, `light` |
| artifacts / invocations / timers | `cli_stdout`, `cli_stderr`, `prompt`, `result`, `document`, `manifest` / `initial`, `repair`, `resume` / `gate_deadline`, `retry_backoff`, `switch_expiry`, `maintenance`, `workspace_gc` |

### Not in Ф3
Hold, drain, steer, checkpoints, checks, review, integrate, deploy, verify, quota pools and readings, cooldowns and auth blocks, task pins and grants, codex and agy, FTS search, Hermes import, micro, dev.multi, remote workers. Ф3 routing: one claude account, `usage_source: null`, no pools; `limit` waits on a `retry_backoff` timer until the reset time; `auth` opens a `failure` gate.

## Steps (one agent run each; each starts with its spec-lite `specs/NNNN-*.md` and gets acceptance tests from a separate run)
| # | spec-lite topic | builds | done when |
|---|---|---|---|
| 1 | `0001-spikes`: CLI flags, codegen, unit sandbox | recorded claude fixtures: `stream-json` + `--json-schema`, `--resume` + `--json-schema`, a run without valid output, a rate-limited run, `--input-format stream-json` (F-24, F-35); go-jsonschema on `common`, `event`, `job`, `task-spec` round-tripping every example (F-27); read-only check of user-unit sandbox properties (F-34) | fixtures committed; ADR-0003/0004 record the outcome or the fallback |
| 2 | `0002-skeleton-contracts-store`: module, codegen, store | Go module and lint (`exhaustive`, `go-arch-lint`, no `regexp` anywhere, core import bans); `make contracts` (Go types, wire copies, HQ TS); goose with `0001`; sqlc; Go tests replacing `validate_contracts.py` (enum = CHECK per phase, examples round-trip, no `pattern`) | CI green; validator retired |
| 3 | `0003-core`: pure core | `core/task` (lifecycle, ladder, gates from `x-faro-gate-kinds`, pending intent), `core/graph`, `core/queue` (claim, admit, level-triggered dep_failed, agent slots, aging, wait attribution), `core/ops` (switches, alerts), `notify.For`; `IDSource` | table tests per transition; property tests FR-23, FR-27; byte-equal replay |
| 4 | `0004-engine-outbox-intake`: write path | engine loop (input routing, derived events, Schedule loop), outbox dispatch serial per run, cancel of pending start_job, dedupe by (causation, kind, attempt), timer scanner, intake with aliases and intake rules, write API | kill -9 replay test (NFR-11); FR-1–FR-8 |
| 5 | `0005-worker-claude-hostres`: one real agent run | `job.v1` worker: Prepare (`ro-main`/`dir`, run dir, prompt), hostres session client (resume by heartbeat, acquire, release, receipt), `faro worker exec` unit, claude adapter (structured output or fallback, repair turn, classification, usage per invocation, partial usage), watchdogs, Collect (`lost`, transcript pointer, manifest), permissions (allowlist, sandbox or fallback, post-run checks) | a fake-CLI suite plus one `realproc` run; FR-28–FR-30, FR-36–FR-41, FR-95–FR-98 |
| 6 | `0006-vault-read-api-cli`: deliver and read | vault lane under the `second-brain` repo lease (front-matter, `push --porcelain`, `push_raced` retries), `/v1` reads (tasks, timeline, stage runs, queue, running, gates, events and SSE, routing, insights), CLI verbs `faro task …`, `faro gate answer` | a research task goes from intake to a pushed vault note on fakes; FR-65, FR-71, FR-73, FR-74, FR-94 |
| 7 | `0007-ops-observability`: run it for real | `/health`, JSON logs, alerts (health checker, hostres `/v1/events` subscriber), Discord notifications, GC with the retention split, online backup and restore check, switch API (pause, agent slots), user unit and config | FR-75–FR-84, FR-90–FR-93; then the 10 real research tasks |

The HQ read-only tasks panel is an adjacent HQ-repo step after step 6. Steps 1–7 are one more run than plan §9's 5–6, because observability (decision 5) and session capture (decision 6) are Ф3 work now.
