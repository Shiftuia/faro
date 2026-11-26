# ADR-0002: own task store

- Status: proposed (step 04: review 0001 applied; step 05: review 0002 X-13)
- Date: 2026-11-26
- Inputs: plan §3 and §7, decision log 2 and 7, research `2026-11-shuffler-reset-task-tracker.md`, `E-board.md`, review 0001 (F-n)
- Related: [ADR-0001](0001-faro-architecture.md) (engine, events, stage runs), [PROJECT_SPEC](../PROJECT_SPEC.md) FR-1–FR-10, FR-66–FR-69, FR-85, FR-86

## Context
Since 1 Nov every assigned Hermes card has gone to shuffler, and Hermes' own dispatcher has not spawned a worker since 19 Oct. The board still interferes: it reclaims claims, routes repeated blocks to `triage` (exit only by raw SQL), leaks notify subscriptions, stores comment authors as free text and keeps control fields as YAML in the card body. An external tracker cannot claim a task in the same transaction as faro's stage-run and lease rows. Dima needs no hand-moved board; HQ is the only human UI (decision log 2).

## Decision

### 1. faro owns its task store
Tasks, dependencies, comments, gates and the event log live in faro's SQLite DB, written only by the engine. No other scheduler, no LLM feature in the store, no UI outside HQ. Writes go through the CLI (Randy), the HTTP API (external systems, Discord adapter) and later HQ. Ideas stay in the vault; a `draft` is a real task being prepared.

### 2. Task record (`task-spec.v1` + `tasks`)
| field | rule |
|---|---|
| `id`, `seq` | UUIDv7 identity; `seq` = writer seq of `task.submitted`, the small number humans use (`faro task show 42`) |
| `spec` | the validated `task-spec.v1` document, stored whole in `tasks.spec_json` and changed only by `task.edited` while draft (F-5) |
| `title`, `brief_md` | brief is prose for the agent only; no decision reads it |
| `acceptance[]` | `{n, text}`, shown as `AC-n`; review answers each n (integers, never a string to parse) |
| `work_type` | name or intake alias; intake pins `{name, version, sha256}` (FR-12) |
| `repos[]` | `{repo_id, kind: primary\|extra}`; ids from the registry |
| `priority_class`, `tier`, `role`, `release`, `parents`, `options.web`, `reject_if_paused` | Ф3 fields |
| `pins`, `grants`, `exclusive`, `commit_policy`, `notify`, `options.plan` (Ф4); `deliver`, `target_sha` (Ф5); `deadline`, `callback`, `micro` (Ф6) | later fields, added by `contracts/next/vocabulary.json` |
| `state`, `pending_intent`, `outcome`, `current_stage`, `enqueued_at`, `enqueue_seq` | engine-owned columns |

Typed columns exist only for what queries decide on (class, tier, role, state, enqueue_seq; Ф4 pins and exclusive). Per-type rules (repo counts, minimum acceptance, allowed options, required fields, aliases) live in the declaration's `intake` and `workspace` blocks and are checked after schema validation, so a new work type needs no intake schema change (F-21).

### 3. Task lifecycle
States: Ф3 `draft`, `queued`, `running`, `blocked`, `done`, `cancelled`; Ф4 adds `held` and `failed`. Every change is the derived event `task.state_changed {from, to, cause}` (F-4, F-17). `running` means claimed; waits inside it are stage-run waits (ADR-0001 §5). Wait reasons of `queued` tasks are computed live.

| from | input | guard | to | derived / commands |
|---|---|---|---|---|
| — | `task.submitted` | spec and intake rules valid | `draft` or `queued` (`release`) | `enqueue_seq` = input seq when queued |
| `draft` | `task.edited` | — | `draft` | — |
| `draft` | `task.released` | — | `queued` | `enqueue_seq` |
| `queued` | `task.parked` | — | `draft` | — |
| `queued` | `task.claimed` (decision) | parents done, no pause, agent slot free if the stage is an agent stage | `running` | `stage_run.created` at `current_stage` (entry for a new task) |
| `queued` | `dep.failed` (decision) | a parent is `cancelled` (Ф4: `failed`) and no gate is open; evaluated on every `Schedule` pass (F-10) | `blocked` | `gate.opened(dependency_failed)` |
| `running` | `stage_run.succeeded` | edge → stage | `running` | `stage_run.created`; refused for an agent stage on a (task, repo) with a landed integration → `event.rejected(landed_is_final)` + `failure` gate (F-7) |
| `running` | `stage_run.succeeded` | edge → end | `done` / `failed` | outcome |
| `running` | `stage_run.succeeded` | edge → gate | `blocked` | `gate.opened` |
| `running` | `stage_run.failed` | ladder retries | `running` | `stage_run.created` (attempt + 1) or a `retry_backoff` timer |
| `running` | `stage_run.failed` | ladder exhausted or breaker | `blocked` | `gate.opened(failure)` |
| `running` | `task.cancelled` | current run interruptible | `running` | `stage_run.stop_requested(cancel)` → `stop_job`; on `stopped`: `cancelled` |
| `running` | `task.cancelled` | current run not interruptible (deliver; Ф4 integrate, deploy, verify) | `running` | `pending_intent = cancel`; applied when the run ends: a valid result is routed first, then `cancelled` with any landed SHAs in the outcome (F-8, F-9) |
| `running` | `task.held` (Ф4) | as cancel | `held` | stop with checkpoint, or pending intent |
| `held` | `task.released` (Ф4) | — | `queued` | next attempt resumes the session |
| `draft`, `queued`, `held` | `task.cancelled` | — | `cancelled` | — |
| `blocked` | `gate.answered`, or `timer.fired` with `apply_default` | option effect **resume** | `queued` | `gate.resolved`; `current_stage` = the option's target: `same_stage` (the stage whose run opened the gate) or `declared` (the edge's `then`) |
| `blocked` | as above | effect **accept** (Ф4) | `done` | outcome from the option (`landed`, `partially_landed`) |
| `blocked` | as above | effect **fail** (Ф4) | `failed` | outcome from the option (`rejected`, `not_applied`) |
| `blocked` | as above, or `task.cancelled` | effect **cancel** | `cancelled` | `gate.resolved` or `gate.cancelled` |
| `blocked` | as above | effect **park** | `draft` | a human relinks or edits |
| `done`, `failed`, `cancelled` | anything but `comment.added` | — | — | `event.rejected(invalid_transition)` |

- `queued` tasks and `waiting` agent runs compete for agent slots in one order: effective class (aging, never into p1), then `enqueue_seq` (FR-22, F-16, F-29). A slot is an active agent stage run, not a running task.
- Landed is final for agents: the loader rejects a graph path from `landed` to an agent stage, and core refuses it at runtime (FR-61, F-7).
- No hidden routing: no `triage`, no auto-reclaim; every repeated failure ends in a typed gate.

### 4. Gates
A gate is `{kind, question, options[], default_option, deadline, timeout_policy, allowed_actors, context}`. The semantics of each option (effect, resume target, outcome) are defined once in `gate.v1` `x-faro-gate-kinds` and generated into the Go table and this list (F-19).

| kind | phase | opened when | options → effect (default first) | actors | default on timeout |
|---|---|---|---|---|---|
| `decision` | Ф3 | agent result `blocked` with a question | agent options → resume same stage with the answer; cancel | dima, randy | only if the declaration allows and the default is cancel |
| `failure` | Ф3 | ladder exhausted or breaker; deliver rejected; `auth` in Ф3 | cancel; retry → same stage; extend_budget → same stage; Ф4: retry_other_candidate | dima, randy | yes (cancel) |
| `dependency_failed` | Ф3 | a parent failed or was cancelled | wait → park; cancel; continue_without → same stage, parent unlinked | dima, randy | yes (wait) |
| `approval` | Ф4 | `adr` result done | reject → fail(`rejected`); approve → declared | dima | yes (reject; never approve, FR-67) |
| `red_outside_diff` | Ф4 | checks red outside the diff | wait_for_main, allow_rerun (reason), fix_task (needs `fix_task_id`, F-31), cancel | dima, randy | no |
| `loop_exhausted` | Ф4 | a loop limit is reached | cancel; retry_once; accept → declared (review loop only, reason) | dima, randy | yes (cancel) |
| `deploy_failed` | Ф4 | deploy failed or verify mismatched | rollback → declared (`rollback` stage); retry; accept_landed → accept(`landed`) | dima, randy | no |
| `host_action` | Ф5 | host.change landed | not_applied → fail(`not_applied`); applied → declared | dima | yes (not_applied) |
| `partial_land` | Ф6 | dev.multi partial push | continue; accept_partial → accept(`partially_landed`) | dima, randy | no |

Gate states: `open` → `resolved` (answer, or `apply_default` at the deadline) | `cancelled` (task cancelled); `remind` re-arms the deadline (`gate.reminded`). One open gate per task. Notifications go through `notify.For(gate.opened)`.

### 5. Dependencies
`task_deps(parent, child)` is a DAG; a cycle is rejected (FR-4). A child stays `queued` with wait reason `dependency` until every parent is `done`. `dep.failed` is level-triggered: every `Schedule` pass proposes it for each queued child with a failed or cancelled parent and no open gate, so a child that was draft or held when its parent failed is caught later (F-10). Links change only while the child is `draft` or `queued` (Ф4: `held`). `fix_task` links its task as a parent and resumes when it is done (F-31).

### 6. Comments with a typed author
`task_comments(id, task, actor_kind, actor_id, kind, body)`; `kind ∈ {note, answer}` in Ф3, plus `steer` in Ф4 (only from dima or randy; delivered by stop and resume, at most 3 per stage run, ADR-0004 §8). Comments never change state; gate answers go through the gate API.

### 7. Intake and idempotency
| channel | actor | path |
|---|---|---|
| CLI `faro task create/edit/release/park/cancel/comment/link`, `faro gate answer` | `randy` or `dima` (local user mapping) | HTTP API on the unix socket |
| HTTP `POST /v1/tasks` | per-client token → actor | same handler |
| Discord adapter (Ф5) | mapped user → `dima` or `randy` | HTTP API |
| external systems (`micro`, Ф6) | token → `external:<system>` | HTTP API |

Intake validates `task-spec.v1` (unknown fields rejected, FR-1), resolves aliases (`research.repo|multi|web` → `research` with a fixed repo count and implied options, F-6), then applies the declaration's intake rules. `idempotency_key` is unique per source; a replay is compared with `tasks.submit_sha256`, the hash of the original submission, which a draft edit never changes: the same hash returns the existing task, another returns `409` (FR-3, X-13). Every other write carries its own key, unique per actor.

### 8. HQ read API (`/v1`, versioned)
| endpoint | returns |
|---|---|
| `GET /v1/tasks`, `GET /v1/tasks/{id}` | summaries; task with stage timeline (run and wait time), stage runs with usage, gates, comments, artifacts, live waits, totals |
| `GET /v1/stage-runs/{id}` | one stage run with invocations, transcript pointer (path only) and lease receipt |
| `GET /v1/queue`, `GET /v1/running` | queued tasks and waiting/starting runs with live reasons; active runs with usage so far |
| `GET /v1/gates`, `POST /v1/gates/{id}/answer` | gates; the answer endpoint (CLI and Discord now, HQ later, Q4) |
| `GET /v1/events?since=<seq>`, `/v1/events/stream` (SSE, `Last-Event-ID` = seq) | the event log |
| `GET /v1/routing` | per account × pool and account × model (ADR-0001 §7) |
| `GET /v1/insights/{cost\|time\|failure_rate}` | saved queries (Ф4 adds `quota_by_pool`) |
| `GET /v1/health` | ADR-0001 §14 |

Each response carries `schema: faro.api.v1.<name>`; within v1 changes are additive. Raw CLI logs and transcripts are never served.

### 9. Migration from Hermes Kanban (Ф5)
faro holds its own tasks from day one; v1 runs no work while faro is built (Q1). When a repo moves, the importer reads `kanban.db` with `mode=ro` and maps that repo's open cards to `task-spec.v1`; comments keep their author as `external:hermes:<author>`; links become deps. A card without front-matter, or with a prose grant, becomes a `draft` with `needs_rewrite` and `legacy_ref` (Ф5 columns). After the last repo moves, `kanban.db` is a frozen read-only archive in backup.

### 10. `kanban.db` consumers to port (Ф5)
Found by `grep -r kanban.db` (read-only) on 2026-11-26: hq `scripts/kanban-snapshot.py` (delete) and the tasks section with its settings, fixtures and tests (port to `/v1`); automation `kanban-watchdog`, `kanban_worker_watchdog`, `hq-tasks-snapshot` (port to `/v1/gates`/`/v1/health` or delete), backup `pre_hooks/hermes-state.sh`, `restore_check.py`, docs (keep for the archive, add faro's DB), `disk_usage.py` (add the faro path), `hermes-config-audit.py` check 5 (drop after the freeze), README and tests; agent-skills `kanban-plan-tracking`, `shuffler-card-routing`, four skills that mention it (rewrite around `faro task`); `~/.hermes/scripts/board_watch.py` (port), two one-off card scripts (delete). 18 code or skill sites in total; v1 `board.py` retires with v1.

## Alternatives
- Keep Hermes Kanban behind an adapter: upstream semantics underneath, raw SQL writes, no same-transaction claim.
- beads: the best agent claim model, but Dolt plus a fast-moving third-party state machine; we copy its ready/claim idea.
- Backlog.md, Plane, Vikunja, Kanboard, Taiga, GitHub Issues, vault cards: no atomic claim, or a human board UI Dima does not want, or a network dependency in the scheduling path.

## Consequences
- Claim, stage run and lease rows commit in one transaction; one source of truth for task state.
- faro must provide CLI verbs, backup and an HQ read model itself; FTS search arrives with the Hermes import (Ф5).
- HQ, automation watchdogs, backup and Randy's skills need porting in Ф5 (§10).
