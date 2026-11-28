> Historical, not authoritative. Current: docs/ARCHITECTURE.md §9 and docs/decisions.md.

# Review 0001: independent design review of faro (steps 01–02)

- Date: 2026-11-26. Reviewer: independent run (step 03), not the author of steps 01–02.
- Scope: `docs/` (ADR-0001..0003, PROJECT_SPEC, work-types, v1-findings-map, db.md, open-questions), `contracts/`,
  `config/work-types/`, `db/migrations/0001_init.sql`, `db/queries/`, `scripts/validate_contracts.py`, `plan/01-report.md`, `plan/02-report.md`.
- Context read: plan of record and its decision log (binding), hostres ADR-0001 and `~/dev/hostres/contracts/v1`, v1 at
  `~/dev/shuffler` (read-only: `checkpoint.py`, `docker_guard.py`, `steering.py`, `card_tmp.py`, `merge_queue.py`, `service_delivery.py`).
- Cited CLI docs were re-read on 2026-11-26: Claude Code headless and cli-reference, Claude structured outputs, Codex
  non-interactive (the cited URL now redirects with 308 to `learn.chatgpt.com/docs/non-interactive-mode`), and OpenAI Structured Outputs *Supported schemas*.
- Not reported as findings, because they were decided after step 02: no regex/`pattern` and UUIDv7 ids; pool `applies_to`;
  no borrow or yield in hostres; the validator script is temporary; step-02 question defaults.

Severity: **blocker** = fix before any Ф3 code; **major** = fix in the fix step, before the phase that needs it;
**minor** = fix when the touched part is built; **nit** = wording or tidy-up.
Totals: 3 blockers, 15 major, 15 minor, 3 nits (36 findings).

---

## 1. Simplicity and size

The base model (two state levels, gates, outbox) is right for the problem. The size comes from building the Ф6 vocabulary into
Ф3, plus mirrored data: config copied into tables, the immutable spec copied into columns, lease bookkeeping copied into core. Counts after the cuts are in "Proposed cuts".

### F-1 · minor · Config is mirrored into four tables
- **Location:** `0001_init.sql` `repos`, `accounts`, `pools`, `account_pools`; db.md rows "engine on config load".
- **Problem:** Config is immutable while the daemon runs, and it is already logged whole in `config.applied`. The four mirror tables
  exist for foreign keys and for two dynamic facts that sit on them: `accounts.auth_state` and `repos.fencing_seq`.
- **Evidence:** db.md lines 14–18; `config.applied` payload carries `accounts, pools, repos, work_types, roles`.
- **Fix:** Keep config in memory, validated at load (ids are checked there, FR-75), and handed to core inside `Snapshot`. Move
  `auth_failed` and cooldowns into one fact table `account_blocks(account_id, pool_id NULL, kind cooldown|auth_failed, until,
  credential_sha256, source_event_id, cleared_event_id)`, and move `fencing_seq` into `repo_leases` (one row per repo, holder nullable).
  Keep `work_types`, because tasks pin declarations by sha (FR-12). Keeps FR-32, FR-33 and NFR-3. −4 tables.

### F-2 · major · hostres lease lifecycle lives in core, but it is a worker concern
- **Location:** ADR-0001 §9; events `hostres_lease.{requested,granted,released,lost,yield_requested}`; commands `acquire_lease`,
  `release_lease`; six `stage_runs.hostres_*` columns.
- **Problem:** A hostres request can stay queued for hours (hostres §5), so it does not fit an outbox command that returns one result.
  ADR-0001 §12 also says each remote worker uses its own host's hostres, so core-driven acquisition breaks in Ф6.
- **Evidence:** ADR-0001 §12 "Each worker runs its own hostres. Placement is faro's decision"; `job.v1.lease` is already
  passed into the job; hostres §8 item 2 lets the client start the unit with `Slice=` from its own lease.
- **Fix:** `Worker.Prepare` acquires the lease (or child lease) from the local hostres and heartbeats it. `stage_run.started` reports
  `{lease_id, slice}`, and a lost lease becomes `stage_run.stop_requested(cause=lease_lost)`. Wait reasons `hostres_queued` and
  `hostres_unavailable` come from the worker's live lease status at read time (FR-26, FR-41). The trade-off: an account slot is held
  while hostres queues. At ~30 tasks/day this is acceptable. Removes 5 events, 2 commands and 5 columns.

### F-3 · minor · Two gate mechanisms
- **Location:** `common.v1` `stage_kind` includes `gate` (`adr.json` stage `approval`, `host.change.json` stage `apply`); edges also target `{gate: …}`.
- **Problem:** A human gate is both a stage run of kind `gate`, with routing keys `approve/applied`, and a task-level gate opened by an
  edge. That gives two code paths, a stage run that never runs a process, and stage outcomes that duplicate gate options.
- **Evidence:** `stage_runs.kind` CHECK lists `gate`; `stage_outcome` holds `approve, reject, applied, not_applied` next to the gate options of the same names.
- **Fix:** Drop stage kind `gate`. An edge `{gate: approval, then: {approve: {stage: integrate}, reject: {end: failed, outcome: rejected}}}`
  carries the continuation, and option effects stay in `gate.v1`. Keeps FR-66, FR-67, FR-69. −1 stage kind, −4 stage outcomes.

### F-4 · minor · Redundant states and events
- **Location:** `stage_run_state.lost` together with `failure_class.lost`; task state `partially_landed`; events `task.closed/blocked/requeued`,
  `switch.expired`, `notification.*`, `gc.*`, `backup.*`, `self_deploy.*`, `integration.landed/partial`, `repo_lease.*`; table `self_deploys`.
- **Problem:** Each is either derivable from another fact or the same fact under two names. For example, `partially_landed` is
  `blocked` with a `partial_land` gate open, and `notification.sent` is the result of a `send_notification` command.
- **Evidence:** ADR-0001 §5 (`lost` is terminal and its failure class is also `lost`); ADR-0002 §3 (the `partially_landed` exits are gate resolutions only).
- **Fix:** Apply the event and state merges in "Proposed cuts". Each merge keeps its FR: FR-61 through `stage_run.succeeded(integrate)`,
  FR-68 through command results, FR-82/83 through `maintenance.*`, FR-79 through `self_deploy.verified/rolled_back`.

### F-5 · minor · The immutable task spec is copied into 15 columns and 2 tables
- **Location:** `tasks` columns `opt_*`, `micro_*`, `callback_url`, `notify_*`, `target_sha`, `reject_if_paused`; tables
  `task_acceptance`, `task_grants`; also `gate_options`, `check_failures`, `quota_snapshots` + `quota_snapshot_pools`.
- **Problem:** No query decides on these columns. Only `BuildJob` reads them, and it reads them whole. Every per-type field means a migration.
- **Evidence:** `db/queries/queue.sql` reads only `priority_class, enqueued_at, tier, exclusive, work_type_sha256, role, pin_*, deadline`.
- **Fix:** Add `tasks.spec_json` (schema `faro/task-spec.v1`, immutable except `task.edited`) and keep typed columns only for fields that
  queries decide on. Store `gate_options` as `gates.options_json` (`gate.v1#/$defs/option`) and failing tests in `result_json`. Merge
  the two quota tables into `quota_readings(pool_id, collected_at, …, event_id)`. This is not a KV dump: each JSON column names its
  schema and is never partially updated. −5 tables.

### F-6 · nit · Three research declarations differ only in workspace
- **Location:** `config/work-types/research.{repo,multi,web}.json`.
- **Problem:** Their stages, edges and contract are identical. Only `workspace.kinds` and the repo count differ.
- **Evidence:** diff of the three files: `name`, `summary`, `workspace.kinds`, `task_may_add`.
- **Fix:** One declaration `research` whose workspace follows the repo count (0 → `dir`, 1 → `ro-main`, ≥2 → `ro-main-set`). Keep the three
  plan names as intake aliases if Dima wants them. Keeps FR-15. 11 → 9 declarations.

## 2. State machines (task, stage run, gate, integration)

### F-7 · major · Double landing is still possible after an unrecorded push
- **Location:** ADR-0001 §3 (re-dispatch after crash), §6 ladder (`lost` → new attempt); `integration.v1`; `dev.repo.json` integrate edges.
- **Problem:** Suppose integrate pushes, then the run is lost before its result is stored (faro crash, unit gone). The next attempt merges
  fresh main, which now contains the task, and runs the land steps again. A red or a conflict then routes `integrate → execute`, which
  hands landed work back to an agent: the v1 bug. The loader rule only checks graph edges, and `integrations_landed` fires after the push.
  The repo-lease fencing token cannot fence `git push`. Only the non-force fast-forward rule is a compare-and-swap.
- **Evidence:** `0001_init.sql:411` (unique index, no pre-check); ADR-0001 §3 "`git push` compares remote SHA first" covers only the push itself;
  v1 `merge_queue.py:757` handles "origin/main already contains every worktree".
- **Fix:** (1) The integrate job's first step is `git merge-base --is-ancestor <branch head> origin/main` for each repo. If true, it returns
  `landed` with `push_flag=up_to_date` without running steps. (2) `core/task` refuses to create an agent stage run for a `(task, repo)` that has
  a `landed` integration, and an attempt is recorded as `event.rejected`. This is a property test, not only a loader rule. (3) The repo
  lease is released only when the integrate unit is confirmed inactive (systemd), never on a heartbeat timeout. (4) Drop the claim that
  the fencing token guards the push. It guards only faro's own acceptance of results.

### F-8 · major · `stopping` discards a valid terminal result
- **Location:** ADR-0001 §5, row `stopping`.
- **Problem:** A hold or cancel can race with completion. The only exits from `stopping` are `stopped` and `failed`, so a valid result that
  arrives while stopping is lost. For integrate, that is a landed push with no record (see F-7).
- **Evidence:** ADR-0001 §5: "exit within grace, or SIGKILL after grace → `stopped` … or `failed`".
- **Fix:** Add `stopping` + valid result → `succeeded`, and `stopping` + classified terminal failure → `failed(class)`. The task applies the
  pending hold or cancel after it routes the result.

### F-9 · major · Hold or cancel during integrate, deploy, verify or deliver kills a side-effecting step
- **Location:** ADR-0002 §3 rows `running + task.held/cancelled`; ADR-0001 §10 `hold`.
- **Problem:** "Stop current run" applies to every stage kind. Killing a deploy leaves production half-deployed, and killing integrate
  between push and record is the F-7 hole. Cancel during deploy has no defined outcome.
- **Evidence:** ADR-0002:57–58; `stop_cause` has no notion of a stage that cannot be interrupted.
- **Fix:** Add a per-kind property `interruptible`: true for `plan/execute/review/checks`, false for `integrate/deploy/verify/deliver`.
  On a non-interruptible kind, hold or cancel is recorded as `pending_intent` on the task and applied at the stage boundary. Cancel after
  `landed` ends `cancelled` with the landed SHAs in `outcome.landed`, which ADR-0002 already keeps. Add these rows to ADR-0002 §3.

### F-10 · major · `dep.failed` is edge-triggered, so some children wait forever
- **Location:** ADR-0002 §3 (`queued + dep.failed` only), §5; FR-5.
- **Problem:** A child that is `held`, `blocked` or `draft` when its parent fails never receives `dep.failed`. After release it sits in
  `queued` with wait reason `dependency` on a terminal parent. That is a dead end with no gate.
- **Evidence:** `UnfinishedParents` (`queue.sql:19`) reports it as an ordinary wait; ADR-0002 §3 has no `held/blocked + dep.failed` row.
- **Fix:** Make it level-triggered. Each `Schedule` pass emits `dep.failed` for every `queued` task that has a `failed` or `cancelled` parent
  and no open gate. Drop the edge-triggered emit at parent close.

### F-11 · major · `push_rejected → integrate` is an unbounded loop
- **Location:** `dev.repo.json:285`, `adr.json:151`, and the same edge in `dev.multi` and `host.change`; `integration.v1.push_flag`.
- **Problem:** A server-side refusal (`remote_rejected`: protected branch, pre-receive hook) never clears, and every loop re-runs the full
  land suite under the repo lease. No loop limit applies (`"loop": null`).
- **Evidence:** `push_flag` enum separates `rejected` from `remote_rejected`, but the routing key merges them into `push_rejected`.
- **Fix:** Use routing keys `push_raced` (non-fast-forward, main moved), with loop limit `push_race: 3` → `loop_exhausted`, and
  `push_refused` (`remote_rejected` or `error`) → `failure` gate.

### F-12 · major · The rollback path loops or reports the wrong outcome
- **Location:** README option table "rollback → resume at deploy in rollback mode"; `dev.repo.json` edges `deploy:ok → verify`,
  `verify:mismatch → gate:deploy_failed`, `verify:proven → end:deployed`.
- **Problem:** After a rollback, `verify` (`revision_proof`) expects the pushed SHA. It sees the previous revision, reports `mismatch`,
  and reopens `deploy_failed`, whose default is `rollback`: a loop. If it ever matches, the task ends `done(deployed)` although the change is not running.
- **Evidence:** `verify.v1` `expected_revision` is the pushed SHA; `deploy.v1.mode` has `rollback`, but no edge distinguishes it.
- **Fix:** Add a separate stage `rollback` (kind `deploy`, mode `rollback`) → `verify` (mode `revision_proof`, expected = `previous_revision`)
  → `end: done, outcome: landed` with `outcome.deployed = []`, or a new outcome code `rolled_back`. Verify mismatch after a rollback → `failure` gate.

### F-13 · major · Outbox ordering and dedupe holes
- **Location:** ADR-0001 §3; `outbox.state` (`pending|dispatched|done|failed`); `events_command_result` (`0001_init.sql:40`).
- **Problem:** (a) A hold can emit `stop_job` while `start_job` is still `pending`. Dispatch order across rows is not defined per stage run,
  so the stop can run first and the agent then starts after the hold. (b) There is no `cancelled` state for a command that is no longer
  wanted. (c) The unique index `(causation_id, kind)` rejects a second `command.failed` for a retried command. (d) `post_callback` and
  Discord sends are at-least-once and nothing says so.
- **Evidence:** `OpenOutbox` orders only by `created_at, id`; ADR-0002 §3 "stop current run" with no outbox interaction.
- **Fix:** (a) Dispatch serially per `stage_run_id`. (b) When core emits `stop_job` for a run whose `start_job` is `pending`, the engine marks
  that row `cancelled` in the same transaction (new local state). (c) Make the dedupe key `(causation_id, kind, attempt)`. (d) Send
  `Idempotency-Key: <command id>` on callbacks and accept duplicate Discord messages.

### F-14 · major · A faro restart can kill agents, or turn finished runs into `lost`
- **Location:** ADR-0001 §5 `lost`, §6 "Launch" (prompt on stdin, events "streaming"); NFR-11 kill-9 test.
- **Problem:** Two gaps. If the CLI's stdout is a pipe to faro, a faro restart breaks the pipe and the agent dies. A transient unit that
  exits while faro is down is garbage-collected with its exit status, so faro later sees "unit gone without terminal event" → `lost`,
  even though the result exists. Self-deploy waits for zero runs, but a crash or kill -9 does not.
- **Evidence:** ADR-0001 §5: `lost` = "unit gone without terminal event"; no output path is specified anywhere.
- **Fix:** The unit runs `faro worker exec <job>`, which owns the CLI. stdout goes to `<run dir>/events.jsonl` (`StandardOutput=append:`),
  the result goes to `<run dir>/result.json`, and the exit status goes to `exit.json` (temp file + rename, NFR-13). After a restart, `Collect` reads
  the run dir first. `lost` means: unit inactive, and no terminal event in `events.jsonl`, and no `exit.json`.

### F-15 · minor · The signature breaker gates on quota limits
- **Location:** ADR-0001 §6, last line; FR-39.
- **Problem:** `limit` and `auth` are account states, not task failures. Two limits in a row (two accounts at 95 %) have the same signature
  and open a gate instead of waiting for a reset. Also, "resume the session" for `stalled/lost/spawn_error` means nothing for faro stages (checks, integrate).
- **Evidence:** the ladder treats `limit` as "next eligible candidate", and the breaker sentence has no exceptions.
- **Fix:** Exclude `limit` and `auth` from the breaker. For non-agent kinds, write the action as "new attempt" (no session).

### F-16 · minor · Agent slots are held by tasks that run no agent
- **Location:** ADR-0002 §3 ("`running` … holding a task slot"); `SlotHolders` (`queue.sql:26`).
- **Problem:** A task running a 30-minute land suite, or waiting hours for a quota reset, holds a global agent slot. Subscriptions sit idle
  while suites run, which is the v1 "80 h/day waits" pattern on the agent side.
- **Evidence:** `SlotHolders` counts `tasks.state='running'`; `stage_runs` `waiting` lives inside `running`.
- **Fix:** Keep two limits. `agent_slots` = active agent stage runs (`starting|running|stopping` of kind plan/execute/review);
  `repo_slots` = running tasks per repo (WIP). The FR-23 property test targets `agent_slots`. Ф4 work, no schema change.

Gate state machine (`open → resolved|cancelled`, reminders): no unreachable or dead-end state found. The one-open-gate-per-task index is sound.

## 3. Coupling and cohesion

The component table does prevent the import cycle: it is acyclic and adapters cannot import core. No KV dump was found: every
JSON column names a schema. Rules owned more than once remain, and the core API is not yet well-defined enough to implement:

### F-17 · blocker · Core API: input events vs derived events, and two owners of task state
- **Location:** ADR-0001 §2 (`Apply`, `Schedule`); db.md lines 22, 30, 42, 45, 47; FR-70.
- **Problem:** (a) `tasks.state` is owned by "core/task (lifecycle), core/queue (claim)". `stage_runs` routing is owned by "core/route + core/queue".
  `switches` and `alerts` are written by tracker or engine and by core/queue. This is v1's "one rule, several owners" (R11).
  (b) `Schedule` returns commands, but a claim is a state change. (c) FR-70 says "each transition writes exactly one event", while one
  input (`stage_run.succeeded{blocked}`) produces a stage-run change, `gate.opened` and `task.blocked`. ADR-0002 §3 keys on
  `gate.opened`/`stage_run.succeeded`, and db.md keys on `task.blocked/requeued/closed`.
- **Evidence:** the cited db.md rows; ADR-0002:46–55 vs db.md:22.
- **Fix:** Define `Apply(state, input) → (state, []DerivedEvent, []Command)`. *Inputs* are facts from outside the core: intake, human
  answers, adapter results, `timer.fired`, and scheduler decisions. *Derived* events are written by the engine and are never fed back.
  `Schedule(snapshot) → []Decision` (`claim`, `admit`, `dep_failed`, `switch_expired`) only proposes. Each decision is applied as an input to
  the owning aggregate's `Apply`. In db.md, give every column group exactly one owner, `core/task` or `core/route`, and drop "core/queue" as an owner.
  Reword FR-70 to "each input appends its derived events in one transaction".

### F-18 · blocker · BuildJob, prompt assembly and workspace creation sit inside the write transaction
- **Location:** `command.v1` `start_job` (payload = whole `job`, `command.v1.json:306`); `event.v1` `stage_run.admitted` requires
  `prompt_sha256`, `agent_skills_commit`, `workspace_id` (`event.v1.json:1780`); work-types §3 ("BuildJob … pure", "runs inside worker").
- **Problem:** Prompt assembly reads agent-skills files at a commit, and workspace creation runs git. Both are IO, but their outputs are needed
  before the outbox row and the admit event are written, that is, inside the engine's write transaction. The adapter is said to run in the worker,
  yet its output must exist before dispatch. The run dir is owned three times: `roles` ("per-CLI run dir"), `workspace`, and ADR-0001 §6.
- **Evidence:** the payload shapes above; ADR-0001 §1 table rows `roles` and `workspace`.
- **Fix:** `start_job` carries only `{stage_run_id, resolved inputs}`. The worker builds the job (prompt, workspace, run dir, lease) in
  `Prepare` and reports `stage_run.started{prompt_sha256, agent_skills_commit, workspace_id, lease, unit, pid…}`. `stage_run.admitted` keeps
  only the routing choice. `worker` owns the run dir layout; `roles` returns bytes.

### F-19 · major · Gate option semantics are written in four places, and they already drift
- **Location:** ADR-0002 §3 (blocked rows) and §4 (option table); `contracts/README.md` option→effect table; `gate.v1` `x-faro-gate-kinds` and `if/then`.
- **Problem:** Four owners of one rule. ADR-0002 §3 maps `continue or retry → queued` and `accept → done`. Step 02 remapped `loop_exhausted.accept`
  to "resume at integrate" and `dependency_failed.wait` to `park` (→ draft), but only in the README. ADR-0002 §3 has no `blocked → draft` row.
- **Evidence:** plan/02-report "Where I think the baseline needs a decision" items 1–2; ADR-0002:61–64.
- **Fix:** Make `gate.v1#/x-faro-gate-kinds` the single source: per kind, its options, each with `effect` and `resume` target. Generate the Go
  table and the doc table from it. ADR-0002 §3 then has one row per effect (`resume`, `accept`, `fail`, `cancel`, `park`), not per option.

### F-20 · minor · Two notification paths
- **Location:** ADR-0001 §1 `notify` ("event subscribers … reads store"); `command.v1` `send_notification`; FR-68.
- **Problem:** Notifications can be sent by a subscriber reading events or by an outbox command emitted by core. The two paths have
  different idempotency and different event writers.
- **Evidence:** ADR-0001 §1 `notify` row vs `command.v1` kinds.
- **Fix:** Make `notify.For(event) []Command` a pure function that the engine calls after `Apply`. Delivery only goes through the outbox.

### F-21 · minor · The intake schema hard-codes work-type names
- **Location:** `task-spec.v1.json:56–80` (`if work_type = micro/report/host.inspect/ops.deploy …`).
- **Problem:** A new work type, even one that needs only a declaration, means editing `task-spec.v1`, which contradicts FR-13. Per-type intake
  rules are owned by both the declaration and the intake schema.
- **Evidence:** seven `if/then` blocks keyed by name.
- **Fix:** Add an `intake` block to `work-type.v1` (`repos: {min, max}`, `options_allowed`, `fields_required` from a closed list).
  The intake handler checks it after schema validation. `task-spec.v1` keeps only shape.

### F-22 · minor · Self-deploy rollback writes the DB outside the engine
- **Location:** ADR-0001 §11 step 5 (an `OnFailure` script swaps the symlink, restores the backup, and an event `self_deploy.rolled_back` follows).
- **Problem:** The script restores the DB file while no engine runs, and nothing defines who writes the event.
- **Evidence:** NFR-9 (single writer); the `self_deploys` owner row names "self-deploy procedure".
- **Fix:** The script writes only `rollback.json` (cause, sha; temp file + rename). The restored old binary records `self_deploy.rolled_back`
  from that marker on start, then deletes it. Drop table `self_deploys` (F-4).

## 4. Contracts

### F-23 · blocker · faro's hostres client side disagrees with hostres-v1
- **Location:** ADR-0001 §9 rows 2–3; `common.v1` `hostres_lease_ref` (`:158`), `resource_request` (`:168`); `config.v1.hostres`.
- **Problem:** hostres leases belong to a **session**, which is heartbeated with a bearer secret and optionally bound to a pid. faro models no session.
  So (a) the secret is not persisted, and a faro restart, including self-deploy, cannot heartbeat. Its leases then go
  `draining(session_lost)` → `expired` while units still run. (b) ADR-0001's "re-claim with lease id and secret" has no hostres endpoint.
  (c) Binding the session to faro's pid ends it on every restart. Field mismatches: `mem_mib` vs `mem_mb`; `gpu: boolean` vs
  `gpu: none|exclusive`; per-lease `ttl_s` vs per-session `ttl_s` (10–600); `preemptible` vs `yield_mode` (deferred); `lease_id` string vs
  integer; separate `fencing_token` vs fence = lease id; missing `max_hold_s`, `profile_key`, `holder_label`, `parent_lease_id`.
- **Evidence:** hostres ADR-0001 §2 and §9 step 3 ("clients … keep heartbeating with the same session secret");
  `~/dev/hostres/contracts/v1/{session-open,lease-request,grant}.schema.json`.
- **Fix:** Add `hostres_session(id, secret_ref, opened_at)` to faro state. The secret lives in a 0600 file under the faro state dir, not in
  SQLite, and is never bound to a pid. Use `ttl_s=600` so a restart fits inside one TTL. On start, resume the stored session; if it expired,
  running units keep going and their stage runs get `lease_lost` at the end (no kill). Replace `resource_request` with a `$ref`-free mirror of
  hostres `lease-request` minus `request_id`, and make `hostres_lease_ref = {request_id, lease_id (integer, = fence), slice}`. Pin both with a
  contract fixture shared with the hostres repo.

### F-24 · major · The CLI flag combinations faro depends on are not documented
- **Location:** ADR-0001 §6 "Launch" (`claude -p --output-format stream-json --json-schema …`) and "Structured output" (repair turn by resume);
  ADR-0003 Consequences.
- **Problem:** The claude headless docs say "use `--output-format json` with `--json-schema`". They do not mention `stream-json` or `--resume` with
  it, and a run without valid output simply has no `structured_output` field (no retry is described). The stall watchdog needs stream events,
  and the repair turn (FR-29) needs resume. Codex `--output-schema` takes a file path, writes the final message with `-o`, and its docs do not say
  whether `codex exec resume` accepts `--output-schema`. The fields of `turn.failed`/`error` are undocumented, and FR-30 classifies from exactly those.
- **Evidence:** docs listed in the header, read 2026-11-26.
- **Fix:** Make the first Ф3 step a spike that records fixtures for `claude -p` with `stream-json` + `--json-schema`, with `--resume` + `--json-schema`,
  and with a run that ends without valid output. If stream-json + schema fails, fall back to stream-json plus file mode (`$FARO_OUT/result.json`),
  which ADR-0001 already defines for agy. Treat a missing `structured_output` as `invalid_output`. Codex fixtures (`turn.failed` and
  `error` shapes, resume + schema) gate Ф4 routing. Until a fixture exists, every unknown shape is `protocol_error`, as already specified.

### F-25 · minor · Agent-facing schema files are not wire-clean
- **Location:** `contracts/README.md` "passed to the CLI unchanged"; agent-facing files carry `$schema`, `$id`, `title`, `x-faro-*`.
- **Problem:** OpenAI's *Supported schemas* page says unsupported keywords make strict mode fail with 400 `invalid_json_schema`, and it does not
  list `$id`, `$schema` or `x-` keys. Claude allows `title` and `description` and says nothing about the rest. `claude --json-schema` takes an
  inline string; codex takes a path. The faro-produced results (`checks`, `integration`, `deploy`, `verify`, `delivery`) are never output
  schemas, yet they carry the agent profile's constraints (all fields required, nullable unions).
- **Evidence:** README items 1–3; `checks.v1` description: "kept in the agent-facing profile so … receive it verbatim".
- **Fix:** Codegen writes `contracts/wire/<name>.json`, stripped to an allowlist of keywords, and the runner passes those files (inline for claude,
  as a path for codex). Limit `x-faro-agent-facing` to agent outputs (`plan`, `result.*`, `review`, micro outputs). Update the moved Codex URL.

### F-26 · minor · Land evidence has no producer
- **Location:** `checks.phase IN ('card','land')` (`0001_init.sql:352`); db.md "checks … `stage_run.succeeded` (checks or integrate result)"; `integration.v1`.
- **Problem:** `integration.v1` carries only `red_steps` names and failing tests. It has no per-step status, duration, exit code or JUnit counts,
  so `checks` rows with `phase=land` cannot be written, and the red-tree rule (FR-51) cannot apply to land steps. v1 kept this evidence.
- **Evidence:** `integration.v1` `repos[].properties` vs `checks.v1` `steps[]`; v1 `merge_queue.py:580–582` (`evidence` per landing).
- **Fix:** Give `integration.v1 repos[]` a `steps` array that reuses `checks.v1#/properties/steps/items`.

### F-27 · minor · Codegen choices are untested on the actual shapes
- **Location:** ADR-0003 §4; event payload defs named with dots (`$defs/payload/task.submitted`); `job.v1.spec` `oneOf` over six specs.
- **Problem:** go-jsonschema naming of defs with dots, and its handling of `oneOf`, are unverified. If it fails, the fallback is described only as
  "a bundling pass", which does not fix either problem.
- **Evidence:** README "Risk: go-jsonschema does not state draft 2020-12 conformance".
- **Fix:** Rename payload defs to snake_case (`task_submitted`). Make `job.v1.spec` a tagged object (`type` + one optional field per type). The
  acceptance criterion for the Ф3 codegen spike: generated types for `common`, `event`, `job` and `task-spec` round-trip all examples. Fallback: a
  small in-repo generator for this restricted profile (no `pattern` left after the regex decision).

### F-28 · minor · `RedTree` orders ids across entities
- **Location:** `queue.sql:81–89` (`g.event_id > s.id`).
- **Problem:** It compares a grant's event id with a stage-run id, which is a time-order join in disguise (NFR-5). It also breaks if ids stop being
  time-ordered.
- **Evidence:** the query text.
- **Fix:** `rerun_grants.check_id` references the red `checks` row it overrides. A tree is red iff a red row exists with no grant pointing at it.

Consistency checked with no finding: the 59 enum CHECKs match the schemas (validator); work-type edges cover every routing key of their
contract; `examples/*.invalid.json` reject as claimed.

## 5. Determinism

### F-29 · major · Ids are random inside the pure core
- **Location:** ADR-0001 §2 (`Apply` creates stage runs, gates, timers and commands, which all need ids); FIFO tie-break `ORDER BY enqueued_at, id`.
- **Problem:** UUIDv7 and ULID both have random bits, so the same `(state, event)` yields different outputs, and ties at equal `enqueued_at` break
  at random. Table tests and replay need byte-equal outputs.
- **Evidence:** `queue.sql:11` and `:38` tie-breaks by id.
- **Fix:** Use `Apply(state, input, ids IDSource)`. The engine passes UUIDv7 in production and a counter in tests. FIFO ties break on a monotonic
  `enqueue_seq` integer assigned by the engine, not on id bits.

### F-30 · nit · Time in `Schedule` is implicit
- **Location:** ADR-0001 §2 ("time enters only as `e.TS`"); `Schedule(snap)`.
- **Problem:** Aging (FR-22) and snapshot staleness (`max_age_s`) depend on now, but `Schedule` has no event.
- **Evidence:** the signature.
- **Fix:** Add `Snapshot.Now` from the engine clock and say so in ADR-0001 §2.

### F-31 · minor · Gate option `fix_task` has no defined input
- **Location:** README "fix_task → resume after a new fix task (dependency)"; `gate.v1` `answer_request`.
- **Problem:** Nothing says who writes the new task's spec. If it is free text in `answer_reason`, prose creates work.
- **Evidence:** `answer_request` has `option`, `reason` and no task reference.
- **Fix:** `fix_task` requires `fix_task_id` (an existing task id created through intake). The engine links it as a parent and resumes when it is `done`.

Other places checked with no finding: routing (ordered table, Q2 order from snapshot), attribution (JUnit `file`), classification (terminal
event fields only), gate questions (display only), and `brief_md` (never read by a decision).

## 6. Implementability by agents in phases

### F-32 · major · Ф3 cannot be built without carrying Ф4–Ф6 vocabulary
- **Location:** `0001_init.sql` (one migration, 31 tables); enums with 66 event kinds, 12 commands, 33 stage outcomes; `exhaustive` (NFR-7).
- **Problem:** `exhaustive` forces every Ф3 switch to handle `integration.partial`, `self_deploy.*`, `post_callback`, and so on. A Ф3 agent will
  write stub handlers that later phases must find and replace. SQLite cannot `ALTER` a `CHECK`: each later enum addition to `events.kind` means
  rebuilding the largest table.
- **Evidence:** README "Adding an enum value … lands in one commit with … the DDL migration of the `CHECK`"; SQLite has no `ALTER CONSTRAINT`.
- **Fix:** (1) Split the migrations by phase now, while there is no code: `0001` holds only the Ф3 slice below, and Ф4–Ф6 tables arrive as additive
  migrations. (2) Contracts in `contracts/` hold only Ф3 enum values and schemas. The deferred schemas move to `contracts/next/` (not codegen'd,
  not validated as live). (3) High-churn enums (`event kind`, `command kind`, `stage_outcome`, `outcome_code`, `failure_class`) become small lookup
  tables (`event_kinds(kind PRIMARY KEY)` with FK), so each phase adds rows by `INSERT`. Stable enums keep `CHECK`.

## 7. v1 parity

Kept and adequate: repo-contract steps (`repo-contract.v1` as `faro-contract.toml`), red-tree with audited override, typed land record,
TMPDIR per run (in principle), fail-closed worktree checks (FR-58), and strict intake. Gaps:

### F-33 · major · Checkpoint is named, but not defined
- **Location:** ADR-0001 §5 `stopping` ("checkpoint being taken"), §6 ladder ("briefed from the checkpoint"), §10; FR-36, FR-77; artifact kind `checkpoint`.
- **Problem:** v1's working mechanism is not carried over. v1 snapshots the worktree, including staged, unstaged and untracked non-ignored files under a
  20 MiB cap, as a commit at `refs/shuffler/checkpoints/<card>` without touching HEAD, index or origin. It writes a brief for a fresh session, and
  if a resume dies within 60 s it falls back to a fresh session. faro models a checkpoint as a file artifact with a relative path.
- **Evidence:** v1 `checkpoint.py:1–45` (`REF_PREFIX`, `MAX_FILE_BYTES`, `RESUME_FAILED_WITHIN_S`); `artifacts.path NOT LIKE '/%'`.
- **Fix:** Add ADR-0001 §6a: checkpoint = commit at `refs/faro/checkpoints/<stage_run>` built from a temporary index (`GIT_INDEX_FILE`),
  with the same size cap. `stage_run.stopped.checkpoint` = `{ref, sha}`. A resume that ends within `resume_min_s` without a terminal event is
  retried once as a fresh session with a generated brief: commits since base, checkpoint diffstat, last typed result. `workspace` owns it.

### F-34 · major · Agent permissions are not enforced (docker guard, live checkouts)
- **Location:** work-types §1.3 ("No agent stage ever gets push, deploy, docker mutations, sudo or writes to a live checkout"); FR-58 (checks `ro` afterwards only).
- **Problem:** An `rw` agent runs a shell. Nothing stops `docker compose down` in production or a commit in `~/dev/<repo>` (the live checkout).
  v1 had a PATH docker shim and a live-checkout snapshot check. faro states the rule without a mechanism, and permissions map to no CLI or unit setting.
- **Evidence:** v1 `docker_guard.py:1–5`, `worktrees_live.py`; findings map B15 and E14 rely on "agents get no docker access" with no enforcement point.
- **Fix:** For each permission token, define (a) the CLI tool allowlist per adapter, and (b) transient-unit sandboxing: `ReadWritePaths=` worktree,
  run dir, and CLI home; `ReadOnlyPaths=` live checkouts; `InaccessiblePaths=/run/docker.sock`. Plus a faro `docker` PATH shim that refuses
  mutations, and the v1 post-run live-checkout snapshot compare → `permission_violation`. Spike first: user-manager units need user namespaces for
  these properties. If unsupported, keep the shim plus the post-run check.

### F-35 · minor · The steer mechanism is unspecified
- **Location:** FR-7 ("delivered … at its next turn boundary"); command `deliver_steer`.
- **Problem:** `claude -p` and `codex exec` are one-shot, so "turn boundary" has no defined meaning. v1 polled every 5 s and capped steers at 3 per run.
- **Evidence:** v1 `steering.py:15–16` (`MAX_STEERS = 3`, `POLL_SECONDS = 5.0`).
- **Fix:** Steer = `stop_job(cause=steer)` at a checkpoint, then a resume whose next user turn is the steer text. Cap it at 3 per stage run;
  the next one is rejected with a typed error. Re-evaluate `--input-format stream-json` in the F-24 spike.

### F-36 · nit · TMPDIR details from v1 are lost
- **Location:** ADR-0001 §6 ("faro-owned `TMPDIR` under the run dir").
- **Problem:** v1 learned four things: keep temp on disk, not tmpfs (inode exhaustion); use a short root, because unix sockets are limited to 108 bytes;
  fall back under inode pressure; make trees owner-writable before deleting them (sealed fixtures).
- **Evidence:** v1 `card_tmp.py:1–15`.
- **Fix:** Config `temp_root` (short, on disk) with `TMPDIR=<temp_root>/<8-char stage-run suffix>`. GC runs `chmod -R u+w` before removal, and only inside its roots (NFR-14).

---

## Minimal Ф3 slice

Ф3 goal (plan §9): 10 real research tasks on faro. It assumes the fixes for F-2, F-3, F-17, F-18 and F-23, and it is built as phase-sliced files (F-32).

| item | Ф3 content | count |
|---|---|---|
| tables | `events`, `outbox`, `work_types`, `tasks` (+`spec_json`), `task_repos`, `task_deps`, `task_comments`, `workspaces`, `stage_runs`, `repo_leases` (vault lane push serialisation), `gates`, `switches`, `timers`, `artifacts` | **14** |
| events | `task.{submitted, edited, released, parked, claimed, cancelled, state_changed}`; `dep.{linked, unlinked, failed}`; `comment.added`; `stage_run.{created, admitted, started, session, stop_requested, succeeded, failed, stopped}`; `gate.{opened, reminded, resolved, cancelled}`; `workspace.{created, removed}`; `artifact.recorded`; `timer.fired`; `switch.{set, cleared}`; `config.applied`; `maintenance.{completed, failed}`; `command.{completed, failed}`; `event.rejected` | **35** |
| commands | `start_job`, `stop_job`, `remove_workspace`, `run_maintenance` (gc, backup) | **4** |
| contracts (live) | `common`, `task-spec`, `task`, `stage-run`, `work-type`, `role-bridge`, `routing` (one claude account, no snapshot), `config`, `event`, `command`, `job`, `gate`, `wait-reason`, `switch`, `repo-contract` (vault part), `result.research`, `result.report`, `delivery`, `api-read`, `api-write` (+ `api.v1.yaml`) | **20** of 31 |
| work types | `research` (repo/multi/web by repo count, F-6), `report` | **2** declarations |
| enums | stage kinds `execute, deliver`; task states without `held`, `partially_landed`; gate kinds `decision, failure, dependency_failed`; switches `pause(global)`, `agent_slots`; wait reasons `dependency, paused, priority, global_slots, no_eligible_account, hostres_unavailable, hostres_queued, retry_backoff` | — |

Deferred to `contracts/next/`, added later by additive migrations: `plan`, `result.dev`, `result.adr`, `review`, `checks`, `integration`, `deploy`,
`verify`, `manual-action`, `micro-result`, `micro-callback`. In Ф3, `limit` waits on a `retry_backoff` timer until the reset time in the terminal
event, which needs no cooldown table (one account).

Suggested Ф3 run order (≈6 runs, within plan §9's 5–6):
1. Spikes with recorded fixtures: claude flags (F-24), codegen (F-27), unit sandboxing (F-34).
2. Trim contracts to the Ф3 slice, write migration `0001`, generate types.
3. `core/task` and `core/queue` with table and property tests.
4. `engine` + `store` + outbox + timers, with the kill-9 replay test (NFR-11).
5. Local worker: `ro-main`/`dir` workspaces, claude runner, hostres session client, checkpoint.
6. Vault delivery, `/v1` read API + CLI, GC/backup/`/health`.

## Proposed cuts

| cut | now → after | keeps |
|---|---|---|
| config mirrors `repos`, `accounts`, `pools`, `account_pools` → in-memory config; `cooldowns` → `account_blocks`; `fencing_seq` → `repo_leases` (F-1) | −4 tables | FR-31–33, NFR-3 |
| `task_acceptance`, `task_grants` → `tasks.spec_json`; `gate_options` → `gates.options_json`; `check_failures` → `result_json`; quota tables merged into `quota_readings` (F-5) | −5 tables | FR-1, FR-66, FR-54, FR-32 |
| `self_deploys` → events only (F-22) | −1 table | FR-79 |
| `task_search` (FTS5) deferred to Ф5 (Hermes import), additive | −1 table now | ADR-0002 search |
| `task.closed/blocked/requeued` → `task.state_changed{from,to,cause}` | −2 events | FR-70, FR-71 |
| `stage_run.lost` → `stage_run.failed(lost)`; state `lost` removed | −1 event, −1 state | FR-89 |
| `cooldown.*` + `account.auth_*` → `account_block.{set,cleared}` | −2 events | FR-33 |
| `repo_lease.*` folded into `stage_run.admitted` and the stage-run end | −2 events | FR-25 |
| `hostres_lease.*` → worker-reported (F-2); `yield_requested` per decision | −5 events, −2 commands | FR-40, FR-41 |
| `integration.landed/partial` → `stage_run.succeeded(integrate)` + `task.state_changed` | −2 events | FR-61 |
| `switch.expired` → `switch.cleared(cause=expired)` | −1 event | FR-84 |
| `notification.*` → `command.completed/failed` (replacing `command.dispatched`) | −2 events | FR-68 |
| `gc.*`, `backup.*` → `maintenance.{completed,failed}{kind}`; `run_gc` + `run_backup` → `run_maintenance` | −2 events, −1 command | FR-82, FR-83 |
| `self_deploy.*` → `self_deploy.{verified, rolled_back}` | −2 events | FR-79 |
| task state `partially_landed` → `blocked` + `partial_land` gate (outcome code kept) | −1 state | plan §5.4 |
| stage kind `gate` → gate edges (F-3) | −1 stage kind | FR-66, FR-67 |
| `research.repo/multi/web` → one `research` declaration (F-6) | −2 declarations | FR-15 |

**Estimated totals after the cuts (Ф6 end state / Ф3 slice):**

| | now | after cuts | Ф3 |
|---|---|---|---|
| tables | 31 | **20** (+1 FTS in Ф5) | **14** |
| event kinds | 66 | **45** | **35** |
| command kinds | 12 | **9** | **4** |
| work-type declarations | 11 | **9** | **2** |
| task / stage-run states | 9 / 8 | 8 / 7 | 7 / 7 |
| stage kinds | 9 | 8 | 2 |

The 20 tables: `events`, `outbox`, `work_types`, `tasks`, `task_repos`, `task_deps`, `task_comments`, `workspaces`, `stage_runs`, `repo_leases`,
`checks`, `rerun_grants`, `integrations`, `gates`, `switches`, `timers`, `alerts`, `artifacts`, `quota_readings`, `account_blocks`.

These can be deferred without a later schema rewrite, given F-5's `spec_json` and F-32's lookup tables: routing facts (`quota_readings`, `account_blocks`, Ф4);
`checks`, `rerun_grants`, `integrations`, `alerts` (Ф4); steer delivery (`task_comments.delivered_event_id`, `ADD COLUMN`, Ф4); self-deploy (Ф4);
`micro` fields (inside `spec_json`, Ф6); `dev.multi` partial land (a gate kind plus an outcome value, Ф6); FTS (Ф5).

## Verdict

**Proceed, with the fix step first.** The design is aimed at the right problems, and most v1 failure modes have a structural answer rather than a
patch. It is not ready for Ф3 code. Three blockers need answers on paper first: the core's input/derived event contract with one owner per fact
(F-17), where IO-bound job building runs (F-18), and the hostres session contract (F-23). The F-24 spike must settle the claude flags before the runner is
designed around them. The double-landing hole (F-7, F-8, F-9) must be closed before Ф4. Apply the cuts at the same time; they shrink
what Ф3 must build by about half.

## Good, and to keep
- Pure core + single writer + transactional outbox; table-driven tests; `Apply` errors recorded as `event.rejected` (fail closed).
- The `succeeded` / `failed` split: a typed result routes through the graph, and the lack of one goes through **one** retry-ladder table with a signature breaker.
- Gates with closed option sets per kind; approvals never auto-approve (DDL `CHECK` + schema); no triage, no hidden breaker.
- Wait reasons computed live and typed, never stored; `waited_s` + `last_wait_kinds` keep FR-73 without storing waits.
- Routing as an ordered most-specific table with pools matched by id (root cause of N1), eligibility as a pure function, and a deterministic account order (Q2).
- Landed-is-final as a loader rule plus a unique index (keep both, and add F-7's runtime guard).
- The red-tree fact in one table, with an audited rerun grant as the only override; JUnit-only attribution; `push --porcelain` only.
- Terminal-event-only CLI classification, with a fixture per CLI version and `protocol_error` for unknown shapes.
- The agent-facing profile, with semantic rules separated and listed per schema; must-reject examples that prove fail-closed.
- `job.v1` + `Worker` seam from Ф3; hostres mandatory with no off mode; `STRICT` tables, deferred event FKs, and `CHECK`s that tie state to columns.
- `docs/v1-findings-map.md`: every v1 finding traced to a requirement or an explicit drop.
