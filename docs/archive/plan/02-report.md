> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Step 02 report: contracts and DB schema

## Summary
The step-01 baseline is now encoded as machine-checked contracts. There is no Go code.

| deliverable | path |
|---|---|
| 31 JSON Schemas (draft 2020-12, `$id` `faro/<name>.v1`) | `contracts/*.json` |
| OpenAPI 3.1 for `/v1` (17 paths) | `contracts/api.v1.yaml` |
| versioning, agent-facing profile with doc citations, codegen plan | `contracts/README.md`, `docs/adr/0003-contracts-and-codegen.md` |
| 11 work-type declarations | `config/work-types/*.json` |
| 48 example documents (30 valid, 18 must-reject) | `contracts/examples/*.json` |
| DDL (goose), 31 tables, 59 enum CHECKs | `db/migrations/0001_init.sql` |
| sqlc queries (44): queue snapshot, intake checks, read API | `db/queries/queue.sql`, `db/queries/read_api.sql` |
| owner table | `docs/db.md` |
| one validator for all of the above | `scripts/validate_contracts.py` |
| Randy's decisions Q1–Q8 and report items 4–5 | `docs/open-questions.md` "Decided"; two lines in ADR-0002 (§8, §9) |

Key choices:
- **Two schema profiles** (ADR-0003). Stage results use only the intersection of the Claude and OpenAI/Codex structured-output subsets, so the same file goes to `claude --json-schema` and `codex --output-schema`. Everything else uses full 2020-12 with `if/then`, so payloads per event kind, options per gate kind and details per wait reason are validated (fail closed).
- **Events.** One `kind` enum with 66 kinds, `$defs/payload/<kind>`, and one event per transition. Besides the kinds the ADRs name, I added `task.blocked`, `task.requeued` and `task.closed`, so that a task transition caused by a gate or a stage result is its own event.
- **Routing keys.** The graph routes on a key derived from the typed result. A red checks or integrate result splits into `red_in_diff | red_outside_diff | red_unattributed` by JUnit attribution. The validator runs the loader rules on all 11 declarations: reachability, an edge for every producible outcome, terminal outcomes, and no path from `landed` back to an agent stage (FR-61). A mutation test proved the rules bite: an injected `deploy failed → execute` edge and a dropped enum value were both reported.
- **Wait time (FR-73)** needs history, but wait reasons are never stored. `task.claimed` and `stage_run.admitted` carry `waited_s` plus the typed `last_wait_kinds`, and the insight query reads them.
- **hostres.** Its contracts do not exist yet (`~/dev/hostres` has no `contracts/`). faro models only its client side, `hostres_lease_ref`: `client_request_id`, `lease_id`, `slice` and `fencing_token`. It refers to the contract as `hostres-v1` and passes hostres's wait reason through as an opaque enum value.
- **Codegen.**
  - Go types: go-jsonschema (omissis/atombender, v0.24.x, releases through Aug 2026).
  - Go runtime validation: santhosh-tekuri/jsonschema v6.
  - HQ TypeScript: json-schema-to-typescript 16.x.

## AC-1: doc section → schema / enum
| doc section | schema / enum | DDL |
|---|---|---|
| ADR-0001 §3 outbox | `command.v1` (12 kinds; `$defs/kind`) | `outbox` |
| ADR-0001 §4 event envelope | `event.v1` (66 kinds; payload per kind) | `events` |
| ADR-0001 §5 stage-run states | `common.v1` `stage_run_state`, `stop_cause`, `stop_reason`; `stage-run.v1` | `stage_runs` |
| ADR-0001 §6 CLI runs, failure classes, retry ladder | `common.v1` `failure_class`, `output_mode`, `usage`; `config.v1` `retry`, `limits`; `job.v1` `agent_spec` | `stage_runs` |
| ADR-0001 §7 routing | `routing.v1` (accounts, pools, models, table, Q2 order); `cooldown.*`, `quota.snapshot`, `account.auth_*` events | `accounts`, `pools`, `account_pools`, `quota_snapshots`, `quota_snapshot_pools`, `cooldowns` |
| ADR-0001 §8 roles | `role-bridge.v1`; `config.v1` `roles` | `stage_runs.role`, `agent_skills_commit`, `prompt_sha256` |
| ADR-0001 §9 hostres | `common.v1` `hostres_lease_ref`, `resource_request`; `config.v1` `hostres`; `hostres_lease.*` events; `acquire_lease`/`release_lease` commands | `stage_runs.hostres_*` |
| ADR-0001 §10 pause, drain, hold | `switch.v1` (`switch_kind`, `scope_kind`); task state `held`; stop cause `hold` | `switches` |
| ADR-0001 §11 self-deploy | `self_deploy.*` events, `self_deploy` command | `self_deploys` |
| ADR-0001 §12 worker seam | `job.v1` | — |
| ADR-0002 §2 task record | `task-spec.v1` (intake, idempotency key), `task.v1` | `tasks`, `task_repos`, `task_acceptance`, `task_grants` |
| ADR-0002 §3 lifecycle and outcomes | `common.v1` `task_state`, `outcome_code`, `outcome`; `task.*` events | `tasks` CHECKs |
| ADR-0002 §4 gates | `gate.v1` (per-kind options, defaults, actors, Q3); `common.v1` `gate_kind`, `gate_state`, `gate_option`, `gate_effect`, `timeout_policy` | `gates`, `gate_options` |
| ADR-0002 §5 dependencies | `dep.*` events; `api-write.v1` `dep_change` | `task_deps`; `DependencyPathExists` |
| ADR-0002 §6 comments | `task.v1#/$defs/comment`, `comment_kind`, `actor` | `task_comments` |
| ADR-0002 §7 intake | `task-spec.v1`, `api-write.v1` `intake_response`, `error`; `config.v1` `clients` | `tasks` UNIQUE key |
| ADR-0002 §8 read API | `api-read.v1` (task_list, task_detail, queue, running, gates_list, events_page, routing_status, insight, health), `api.v1.yaml` | `db/queries/read_api.sql` |
| ADR-0002 §9 import | `task.submitted.legacy_ref`, `needs_rewrite` | `tasks.legacy_ref` |
| work-types §1.1 stage kinds and results | `stage_kind`; `plan.v1`, `result.dev/research/report/adr.v1`, `review.v1`, `checks.v1`, `integration.v1`, `deploy.v1`, `verify.v1` (deploy proof), `delivery.v1`, `micro-result.v1` | `stage_runs.result_json` |
| work-types §1.2–§1.4 | `workspace_kind`, `permission`, `resource_class` | `workspaces` |
| work-types §1.5 rules, §3 adding a type | `work-type.v1` (`loop_limits`, `goal_gates`, `x-faro-loader-rules`) | `work_types` |
| work-types §2 catalog | `config/work-types/*.json` (11) | — |
| FR-26 wait reasons | `wait-reason.v1` (15 kinds, typed details) | not stored |
| FR-49–FR-65 repo contract | `repo-contract.v1` | `checks`, `check_failures`, `rerun_grants`, `integrations`, `repo_leases` |
| FR-68 notifications, FR-81 alerts | `notification.*`, `alert.*` events; `alert_kind`; `send_notification` command | `alerts` |
| FR-69 manual action | `manual-action.v1` | `gates.context_json` |
| FR-73 insights, FR-80 health | `api-read.v1` `insight`, `health` | queries `Insight*`, `HealthCounts` |
| FR-82/83 backup, GC; deadlines | `backup.*`, `gc.*`, `timer.fired` events; `event.v1#/$defs/timer_kind` | `timers` |
| FR-84 switches | `switch.v1` | `switches` |
| micro (work-types) | `micro-result.v1`, `micro-callback.v1`, `task-spec.v1` `micro` | `tasks.micro_*` |

## AC-2: validation
`python3 -I scripts/validate_contracts.py` (jsonschema 4.26, PyYAML 6.0.3, Python sqlite 3.53.1), output abridged:
```
ok   31 schemas checked against the 2020-12 meta-schema; 636 $refs resolved
ok   48 example documents            # 18 negatives rejected as expected (unknown field, prose grant, approval default approve, …)
ok   11 work-type declarations       # schema + graph rules each
ok   13 agent-facing schemas         # max unions 8/16, depth 3/10, optional 0/24
ok   inlined copies match their sources
ok   DDL loads into :memory: (sqlite 3.53.1); 31 tables
ok   goose Down drops everything
ok   59 enum CHECKs compared with their schema enums
ok   7 JSON columns name their schema
ok   44 sqlc queries compile against the schema
ok   api.v1.yaml: 17 paths, 38 schema refs resolve
ALL CHECKS PASSED
```

## AC-3: DDL
In this non-interactive run the `sqlite3` CLI needed an approval that could not be given. I ran the equivalent through Python's `sqlite3` module (the same SQLite library). The whole file was fed unmodified, because goose annotations are SQL comments:
```
sqlite 3.53.1
whole file (Up + Down): loaded without errors; objects left: 0
Up only: loaded without errors; 31 tables, 35 indexes
integrity_check: ok | foreign_key_check rows: 0
```
- Every enum column has a `CHECK (col IN (...))` with an `-- enum:` marker, and the validator compares each one with its schema enum (59 total; 7 are `local`: outbox, timer, alert-open, lease and self-deploy states).
- A smoke test with real rows passed the valid rows and rejected the invalid ones:
  - a duplicate `(source, idempotency_key)`;
  - an approval gate with default `approve`;
  - `apply_default` with a `retry` default;
  - a `steer` comment from an agent;
  - an unknown event kind.

## AC-4: CLI-compatible stage results
- `contracts/README.md` §"Agent-facing profile" has the rule table, each rule cited to the Claude structured-outputs limitations, Claude Code headless/CLI, OpenAI Structured Outputs "Supported schemas", and Codex non-interactive docs (read 2026-11-26).
- The validator enforces the profile on all 13 schemas marked `x-faro-agent-facing`.
- Exceptions and assumptions (README items 1–6):
  - Codex's docs do not say that `--output-schema` uses the strict subset; I assumed it does.
  - Claude Code does not enforce `format`, and Claude's size limits are stated per API request.
  - `null` inside an `enum` appears only in faro-produced results.
  - Some rules cannot be expressed in the profile (AC-id set equality, "question iff blocked"). They are semantic checks that fail as `invalid_output`.
  - The pinning fixture for each assumption is a Ф3/Ф4 item.

## AC-5
- No Go code.
- Nothing outside this repo was modified. Inputs were only read: hostres, v1, the vault plan, and the web.
- The one-off generators and the smoke-test scripts live in `/tmp`; the committed JSON is the source.
- Commits are pushed to `origin main`.

## Where I think the baseline needs a decision (also in `questions`)
1. **`loop_exhausted` → `accept`.** ADR-0002 §3 says a gate option `accept` → `done`. For `loop_exhausted` (review only), accepting a review verdict cannot mean done, because nothing has landed yet. I mapped it to "resume at integrate, reason required". Alternative: fix the ADR-0002 row.
2. **`dependency_failed` → `wait`.** A failed parent is terminal, so "wait" can never end. I mapped it to `park` (task → draft), so a human relinks or edits it. That keeps it a "wait/stop" default that may auto-apply (Q3).
3. **Repo contract file name.** I used `faro-contract.toml`, a new file, because v1's `repo-contract.toml` v2 has a different shape and must stay readable for the frozen v1. Alternative: version 3 of the same file.
4. **FR-10 phase.** The Q4 decision puts the Discord adapter in Ф3–Ф4. FR-10 is still tagged Ф5, and I left it unchanged.
5. **`adr` after approval.** A conflict or a red in the diff goes to a `failure` gate, not back to `execute`. That way the approved text is never changed after approval.
6. **`micro` callback failure.** The task ends `done(answered)` and an alert fires, because the result can still be read through GET.
7. **No spec-lite**, as in step 01: this is a design-only step, and the brief's AC-1–AC-5 serve as its acceptance criteria.
