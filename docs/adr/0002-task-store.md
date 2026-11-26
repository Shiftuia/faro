# ADR-0002: own task store

- Status: proposed (step 01)
- Date: 2026-11-26
- Inputs: plan §3 and §7, decision log 2 and 7, research `2026-11-shuffler-reset-task-tracker.md`, `E-board.md`
- Related: [ADR-0001](0001-faro-architecture.md) (engine, events, stage runs), [PROJECT_SPEC](../PROJECT_SPEC.md) FR-1–FR-10, FR-66–FR-69, FR-85, FR-86

## Context
Since 1 Nov every assigned Hermes card has gone to shuffler, and Hermes' own dispatcher has not spawned a worker since 19 Oct. The board still interferes: it reclaims claims (shuffler writes raw SQL into `kanban.db` to stop it), routes repeated blocks to `triage` (97 times, exit only by raw SQL), leaks notify subscriptions (700 of 721 on done cards), stores comment authors as free text, and keeps control fields as YAML inside the card body. An external tracker cannot claim a task in the same transaction as faro's stage-run and lease rows, so it would always be a second store to sync. Dima needs no hand-moved board; HQ is the only human UI (decision log 2).

## Decision

### 1. faro owns its task store
Tasks, dependencies, comments, gates and the event log live in faro's SQLite DB, written only by the engine. There is no scheduler other than faro's, no LLM features in the store, and no UI outside HQ. Writes go through the CLI (Randy), the HTTP API (external systems, Discord adapter) and, later, HQ. Ideas and backlog notes stay in the vault; a faro `draft` is a real task being prepared, not an idea.

### 2. Task record (encoded in step 02 as `task-spec.v1` + DDL)
| field | rule |
|---|---|
| `id` | `f_` + 8 hex; `legacy_ref` holds an imported Hermes id (`t_…`), unique |
| `title`, `brief_md` | brief is prose for the agent only; no faro decision reads it |
| `acceptance[]` | `{id: AC-n, text}`; review answers each one |
| `work_type` | `{name, version, sha256}` pinned at intake (FR-12) |
| `repos[]` | `{repo_id, kind: primary\|extra}`; `repo_id` from the repo registry, never a path guess |
| `priority_class` | `p1 \| p2 \| p3`; FIFO inside a class; aging up to `p2` at most |
| `tier` | `S \| M \| L` |
| `role` | optional; must be compatible with the work type (ADR-0001 §8) |
| `pins` | optional `{cli, model, effort}`, validated against config at intake |
| `grants` | typed: `deploy: [repo_id]`; there are no prose grants |
| `exclusive` | bool (per primary repo) |
| `commit_policy` | `required \| optional`; `optional` allows outcome `no_change` |
| `notify` | optional typed target `{adapter, target}` |
| `deadline`, `callback` | `micro` only |
| `source`, `idempotency_key` | the actor and its key (§7) |
| `state`, `outcome`, `current_stage`, `enqueued_at` | engine-owned |

### 3. Task lifecycle
States: `draft`, `queued`, `running`, `held`, `blocked`, `partially_landed`, `done`, `failed`, `cancelled`. `running` means claimed by the scheduler and holding a task slot; waits for leases inside a running task are stage-run states (ADR-0001 §5). Leaving `running` frees the slot. Wait reasons for `queued` tasks are computed live, not states.

| from | event | guard | to | engine commands |
|---|---|---|---|---|
| — | `task.submitted` | spec valid, `release=false` | `draft` | — |
| — | `task.submitted` | spec valid, `release=true` | `queued` | — |
| `draft` | `task.edited` | spec valid | `draft` | — |
| `draft` | `task.released` | — | `queued` | — |
| `draft` | `task.cancelled` | — | `cancelled` | — |
| `queued` | `task.claimed` | `core/queue` found no wait reason | `running` | create first or current stage run |
| `queued` | `task.parked` | — | `draft` | — |
| `queued` | `task.held` | — | `held` | — |
| `queued` | `dep.failed` (parent `failed`/`cancelled`) | — | `blocked` | open gate `dependency_failed` |
| `queued` | `task.cancelled` | — | `cancelled` | — |
| `queued` | `timer.fired` (deadline) | task has a `deadline` (`micro`) | `failed` | outcome `deadline_exceeded`, callback |
| `running` | `stage_run.failed` with the retry ladder exhausted, or `timer.fired` (deadline) | the work type declares no gates (`micro`) | `failed` | stop current run, typed outcome, callback |
| `running` | `stage_run.succeeded` / retry decision | graph has a next stage | `running` | create next stage run |
| `running` | `stage_run.succeeded` | graph reaches a success terminal | `done` | release slots, workspace GC timer |
| `running` | `gate.opened` | the work type declares gates | `blocked` | release slot, notify |
| `running` | `integration.partial` (`dev.multi`) | ≥1 repo landed, ≥1 not | `partially_landed` | open gate `partial_land` |
| `running` | `task.held` | — | `held` | stop current run (`hold`), checkpoint |
| `running` | `task.cancelled` | — | `cancelled` | stop current run (`cancel`), keep landed SHAs in outcome |
| `held` | `task.released` | — | `queued` | — |
| `held` | `task.cancelled` | — | `cancelled` | — |
| `blocked` | `gate.resolved` | option = continue or retry | `queued` | resume at the stage the option names |
| `blocked` | `gate.resolved` | option = accept | `done` | outcome from the option |
| `blocked` | `gate.resolved` | option = fail | `failed` | — |
| `blocked` | `gate.resolved` / `task.cancelled` | option = cancel | `cancelled` | — |
| `partially_landed` | `gate.resolved` | option = continue | `queued` | integrate the remaining repos |
| `partially_landed` | `gate.resolved` | option = accept_partial | `done` | outcome `partially_landed` |
| `partially_landed` | `task.cancelled` | — | `cancelled` | landed repos kept in outcome |
| `done`, `failed`, `cancelled` | any except `comment.added` | — | rejected | `event.rejected` |

- Terminal states are `done`, `failed` and `cancelled`; `outcome` holds the typed detail (`landed`, `deployed`, `delivered`, `answered`, `applied`, `no_change`, `partially_landed`, or a failure reason). Archiving is a view filter by `closed_at`, not a state.
- Landed is final for agents: once a repo has a pushed SHA, no transition leads that repo back to an agent stage (FR-61). Graph declarations are checked for this at load.
- A `held` task whose last stage run is still `stopping` may be released. The scheduler then waits (`previous_run_stopping`) before it starts the next attempt.
- No hidden routing: there is no `triage`, no failure breaker and no auto-reclaim. Every repeated failure ends in a typed gate.

### 4. Gates (human in the loop)
A gate is `{kind, question, options[], default_option, deadline?, timeout_policy, opened_by_event}`. The options per kind are a closed set (`exhaustive`).

| gate state | exits |
|---|---|
| `open` | answered by an allowed actor → `resolved`; deadline passed and `timeout_policy = apply_default` → `resolved` (actor `system`); deadline passed and `timeout_policy = remind` → `open` (reminder event, deadline extended); task cancelled → `cancelled` |
| `resolved` | terminal |
| `cancelled` | terminal |

| kind | opened when | options (default first) |
|---|---|---|
| `approval` | an approval stage (e.g. `adr`) | reject, approve |
| `decision` | agent result `blocked` with a typed question | the agent's options; default from the agent, `apply_default` only if the work type allows it |
| `dependency_failed` | parent failed or cancelled | wait, cancel, continue_without |
| `red_outside_diff` | checks red outside the diff | wait_for_main, allow_rerun (audited), fix_task, cancel |
| `loop_exhausted` | review or red-fix loops at their limit | cancel, retry_once, accept (review only, with reason) |
| `failure` | retry ladder exhausted, `invalid_output`, `protocol_error`, `permission_violation`, `budget_exhausted`, `overrun` | cancel, retry, retry_other_candidate, extend_budget |
| `deploy_failed` | deploy or revision proof failed | rollback, retry, accept_landed |
| `host_action` | `host.change` manual apply | not_applied, applied |
| `partial_land` | `dev.multi` partial push | continue, accept_partial |

Approval gates fail closed: their default is never `approve`, and timeout never approves (FR-67). Who may answer: `dima` for `approval` and `host_action`, `dima` or `randy` for the rest. A gate's notification goes to its target through `notify`.

### 5. Dependencies
`task_deps(parent, child)` forms a DAG; a link that would create a cycle is rejected (FR-4). A child stays `queued` with wait reason `dependency` until every parent is `done`. A parent `failed` or `cancelled` moves the child to `blocked` (FR-5). Links are edited only while the child is `draft`, `queued` or `held`.

### 6. Comments with a typed author
`task_comments(id, task, actor_kind, actor_id, kind, body, created_at)`, with `actor_kind ∈ {dima, randy, agent, system, external}` and `kind ∈ {note, steer, answer}`. `steer` is accepted only from `dima` or `randy` and is delivered once to the running agent; delivery is an event (FR-7). Comments never change state; gate answers go through the gate API, not through comment text.

### 7. Intake and idempotency
| channel | actor | path |
|---|---|---|
| CLI `faro task create/edit/release/hold/release/cancel/comment/link` | `randy` or `dima` (local user mapping) | HTTP API on the unix socket |
| HTTP `POST /v1/tasks` | per-client token → actor | the same handler |
| Discord adapter (Ф5) | mapped Discord user → `dima` or `randy` | HTTP API |
| external systems (`micro`, Ф6) | token → `external:<system>` | HTTP API, `micro` schema of the caller |

Intake validates against `task-spec.v1` and rejects unknown fields (FR-1). `idempotency_key` is unique per `source`. A repeat with the same payload sha256 returns the existing id; a different payload returns `409` (FR-3). Every command and result inside faro is also idempotent by its own id (ADR-0001 §3).

### 8. HQ read API (`/v1`, versioned)
| endpoint | returns |
|---|---|
| `GET /v1/tasks?state=&repo=&work_type=` | task summaries |
| `GET /v1/tasks/{id}` | task, stage timeline, gates, comments, artifacts |
| `GET /v1/queue` | queued tasks and waiting stage runs with live wait reasons |
| `GET /v1/running` | running stage runs: stage, since, cli/model/account, lease |
| `GET /v1/gates?state=open` | open gates with question, options, default, deadline |
| `GET /v1/events?after=<id>` and `GET /v1/events/stream` (SSE, `Last-Event-ID`) | the event log |
| `GET /v1/routing` | accounts, pools, snapshot ages, cooldowns, switches |
| `GET /v1/insights/{name}` | saved queries: failure rate, waits, cost (FR-73) |
| `GET /v1/health` | FR-80 |

Each response carries `schema: faro.api.v1.<name>`. Within `v1`, changes are additive only; a breaking change is `/v2` served next to `/v1` until HQ moves. HQ TypeScript types are generated from the same schemas. The API is read-only for HQ in v1 (Q4, decided); the gate-answer write endpoint `POST /v1/gates/{id}/answer` is fixed now for the CLI and the Discord adapter, and HQ uses it later. Schemas: `contracts/api-read.v1.json`, `api-write.v1.json`, `api.v1.yaml`.

### 9. Migration from Hermes Kanban
- faro holds its own tasks from day one. v1 runs no work while faro is built (Q1, decided); a repo's v1 cards stay parked on Hermes Kanban until that repo moves.
- When a repo moves to faro (Ф5), the importer reads `kanban.db` with `mode=ro` and maps that repo's open cards to `task-spec.v1`. The strict front-matter becomes typed fields; comments keep their author as `actor_kind=external, id=hermes:<author>`; links become deps when both ends are imported. A card without front-matter, or with a prose grant, becomes a `draft` with `needs_rewrite`. Heartbeats and runs are not imported.
- After the last repo moves, `kanban.db` is frozen: a read-only archive file kept in backup. Nothing writes it.

### 10. `kanban.db` consumers to port
Found by `grep -r kanban.db` (read-only) in `~/dev/services/hq`, `~/dev/automation`, `~/dev/agent-skills`, `~/.hermes/scripts` on 2026-11-26.

| consumer | use | action |
|---|---|---|
| hq `scripts/kanban-snapshot.py` | copies the board DB for HQ | delete; HQ reads `/v1` |
| hq `backend/hq/sections/tasks/__init__.py` (+ `settings.py` `HQ_TASKS_DB`, `docker-compose.yml`, `.env.example`) | HQ tasks section | port to `/v1/tasks`, `/v1/queue`, `/v1/gates` |
| hq `web/e2e/serve.py`, `backend/tests/sections/test_tasks*.py`, `test_agents.py` | fixtures | port to API fixtures |
| automation `host/kanban-watchdog/kanban_watchdog.py` | watchdog + digest | port to `/v1/gates`, `/v1/health`; or delete if notify alerts cover it |
| automation `host/kanban_worker_watchdog/watchdog.py` | stuck-worker watchdog | delete (faro watchdog + `/v1/health`) |
| automation `host/hq-tasks-snapshot/refresh_snapshot.py` | refreshes HQ snapshot | delete |
| automation `host/backup/v2/{pre_hooks/hermes-state.sh, restore_check.py, RESTORE.md, ARCHITECTURE.md}` | backup + restore check | keep for the archive; add faro DB backup |
| automation `host/disk-usage/disk_usage.py` | lists the path | add faro DB path |
| automation `host/hermes-config-audit.py` (check 5) | audits provider overrides | drop check 5 after the freeze |
| automation `README.md`, tests (`test_kanban_*`, `test_hq_tasks_snapshot_refresh.py`, `test_backup*`) | docs and tests | update with the code above |
| agent-skills `shared/autonomous-ai-agents/kanban-plan-tracking/` (SKILL, references, `templates/create-task-chain.sh`) | Randy's board workflow | rewrite around `faro task` |
| agent-skills `randy/autonomous-ai-agents/shuffler-card-routing/references/operations.md` | triage SQL ritual | rewrite for faro |
| agent-skills `shared/productivity/kanban-project-planning`, `hermes-provider-routing-and-spend`, `hermes-provider-config-hygiene`, `self-hosted-backup-and-disaster-recovery` | mentions | update text |
| `~/.hermes/scripts/board_watch.py` | Randy's 2-hourly report | port to `/v1` |
| `~/.hermes/scripts/gj_one_gate_trigger.sh`, `resume-t_7b3bcc3e.sh` | one-off card scripts | delete |

automation `docs/migration/2026-11-fresh-install/*` are historical records and stay as they are. v1 `board.py` retires with v1. The plan estimated about 15 consumers. The grep finds 18 code or skill sites: hq 2, automation 7, agent-skills 6, `~/.hermes/scripts` 3. Their tests and docs come on top.

## Alternatives
- Keep Hermes Kanban behind an adapter: upstream semantics change underneath us, raw SQL writes stay, and there is no typed field or same-transaction claim.
- beads: the best agent claim model, but Dolt plus a fast-moving third-party state machine. We copy its `ready`/claim idea.
- Backlog.md: files and git, no atomic claim.
- Plane, Vikunja, Kanboard, Taiga: their value is a human board UI Dima does not want; typed fields are paid or missing.
- GitHub Issues: a network and rate-limit dependency in the scheduling path; no atomic claim.
- Vault cards: break the vault's agent-agnostic rule and flood its history.

## Consequences
- Claim, stage run and lease rows commit in one transaction; there is one source of truth for task state.
- faro must provide what Hermes gave for free: CLI verbs, search, backup, and an HQ read model. FTS5 over title, brief and comments is in scope.
- HQ, automation watchdogs, backup and Randy's skills need porting work in Ф5 (§10).
- Typed intake rejects the 19 headerless cards and the 6 prose grants on import, so they come in as `needs_rewrite` drafts.
