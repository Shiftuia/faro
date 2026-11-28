> Historical, not authoritative. Current: docs/SPEC.md §1–§8.

# faro: project spec

Status: proposed (step 04: review 0001; step 05: review 0002; step 06: Ф3 cut to its exit gate, review 0003 fixed, `plan/06-fix-log.md`; amended 2026-11-28 by [ADR-0006](adr/0006-f3-hardening-and-ownership.md) H1/H1b/H1c). Source: plan of record §1, §5, §9 and its decision log. Each line is one testable statement. Tags: the phase that delivers it (plan §9: Ф2 hostres pilot, Ф3 walking skeleton, Ф4 `dev.repo` on faro itself, Ф5 repo moves, Ф6 extensions). Only Ф3 lines are designed in contracts and DDL; later lines are designed by their phase. `owner: hostres` lines are delivered in the hostres repo and consumed through `hostres.v1`. Numbers are stable; a removed requirement keeps its number with the reason.

Terms: *task*, *work type*, *role*, *stage run*, *invocation*, *lease*, *event* (input or derived), *gate* as in [ADR-0001](adr/0001-faro-architecture.md), [ADR-0002](adr/0002-task-store.md), [ADR-0004](adr/0004-agent-runs.md). Ф3 scope: [phase-3-slice](phase-3-slice.md).

## Functional requirements

### Intake and task store
- **FR-1** [Ф3] `faro task create` accepts a `task-spec.v1` JSON; a spec that fails the schema or the declaration's intake rules is rejected with typed errors and nothing is stored.
- **FR-2** [Ф3] The HTTP intake `POST /v1/tasks` runs the same validation as the CLI; the CLI writes only through this API.
- **FR-3** [Ф3] Every write endpoint (`POST /v1/tasks`, `cancel`, `gate answer`, `switch set`) runs the same `EventByIdempotencyKey(actor, key)` lookup inside `BEGIN IMMEDIATE` before applying current admission rules (`reject_if_paused`) or choosing a replay response (D-121): cross-endpoint key reuse returns `409 idempotency_conflict`; on intake (`task.submitted`), a repeated key with the same `submit_sha256` returns the existing task (`200`, unaffected by a later pause) and a different hash returns `409` storing nothing; on non-intake writes, replay compares canonical caller-supplied request identity atomically: mismatch returns `409 idempotency_conflict`, matched accepted returns `200 accepted {replayed: true}`, and matched `event.rejected` replays the mapped HTTP error (`unknown_entity` → `404 unknown_task` on cancel or `404 not_found` on gate answer; never `200`, D-119, D-121).
- **FR-4** [Ф4] Dependencies form a DAG: a link that would create a cycle is rejected; a task is not claimed while any parent is not `done`. (Step 06: cut from Ф3.)
- **FR-5** [Ф4] Every `Schedule` pass moves each `queued` child of a `failed` or `cancelled` parent that has no open gate to `blocked` with a `dependency_failed` gate. (Step 06: cut from Ф3.)
- **FR-6** [Ф4] Every comment carries a typed author (`dima | randy | agent | system | external`) plus an id. (Step 06: cut from Ф3.)
- **FR-7** [Ф4] A `steer` comment is accepted only from `dima` or `randy`; it is delivered by stopping the agent at a checkpoint and resuming with the steer as the next user turn, at most 3 per stage run.
- **FR-8** [Ф4] A `draft` task is never scheduled; only `faro task release` makes it `queued`. (Step 06: Ф3 queues at intake.)
- **FR-9** [Ф6] External systems submit tasks with a per-system API token mapped to the actor `external:<system>`.
- **FR-10** [Ф5] The Discord adapter creates tasks and answers gates through the HTTP API as the mapped actor.

### Work types and roles
- **FR-11** [Ф3] Work types are declarations validated against `work-type.v1` and the loader rules at startup; an invalid declaration stops startup.
- **FR-12** [Ф3] A task pins its work type's name, version and content hash at intake; later declaration changes do not affect it.
- **FR-13** [Ф3] A new work type built only from existing stage kinds needs a declaration file and no Go or intake-schema change.
- **FR-14** [Ф3] A new stage kind needs an adapter implementing `StageAdapter`; an unhandled kind fails the `exhaustive` lint.
- **FR-15** [Ф3] Work type `research` (intake aliases `research.repo`, `research.multi`, `research.web`) runs end to end. (Step 06: `report` moved to Ф4.)
- **FR-16** [Ф4] Work types `dev.repo`, `adr` and `report` run end to end.
- **FR-17** [Ф5] Work types `host.inspect`, `host.change` and `ops.deploy` run end to end.
- **FR-18** [Ф6] Work types `micro` and `dev.multi` run end to end.
- **FR-19** [Ф3] A role manifest is validated at load; a task naming an unknown or incompatible role is rejected at intake.
- **FR-20** [Ф3] The effective permission of a stage is the intersection of the work-type stage permission and the role ceiling.
- **FR-21** [Ф3] The agent prompt is assembled by the worker in the fixed order of ADR-0001 §8; its sha256 and the agent-skills commit are stored on the stage run.

### Scheduling
- **FR-22** [Ф3] Order is priority class, then FIFO by `enqueue_seq`; aging raises a waiter one class per `aging_s`, never into the top class.
- **FR-23** [Ф3] No task claim or agent-stage admission ever causes active agent stage runs to exceed the effective `agent_slots` limit (config `1..64` or active switch override `0..64`, property test over random input sequences); lowering the override below current active usage is accepted and blocks new claims and admissions (`agent_slots`) while active runs drain naturally (no preempt, D-006, D-117).
- **FR-24** [Ф4] A per-repo running-task limit holds; an `exclusive` task runs alone among tasks of its repo.
- **FR-25** [Ф3] At most one stage run per repo holds the repo lease (Ф3: vault deliver); its fencing token is the writer seq of the admitting event, taken from the envelope in the same transaction (G-8); a result for a run that does not hold the lease, or an older attempt, is rejected.
- **FR-26** [Ф3] Every queued task and active stage run exposes a typed wait-reason list computed from one `store.ReadTx` snapshot by the same pure `core/queue.Evaluate` used for scheduling, plus hostres's live `hostres_wait` passed through from `leases` only when its `(lease_id, history_gen)` matches the snapshot row (otherwise omitted as `null`, D-114, D-121); startup fails closed naming conflicting tasks/runs if any non-terminal route-pinned run's `account_id` is missing or `enabled: false` (alongside unchanged `config.v1` loader rules, D-123).
- **FR-27** [Ф3] The scheduler is deterministic: the same snapshot yields the same decisions; every id created while applying an input is derived from the input's id with one cursor shared by all aggregates and `notify.For`, so a replay reproduces the same bytes.
- **FR-105** [Ф3] Deadlines live on their owners (gate deadline, switch expiry, retry-after, maintenance not-before); the writer processes due work with one `now`, then wakes at the earliest deadline after that `now` (V-6), and a missed wake-up only delays a level-triggered decision. There is no timer table.

### Agent execution and routing
- **FR-28** [Ф3] Agents run only through the official CLIs on subscription credentials, with the account's home: `claude` in Ф3, `codex` in Ф4, `agy` from Ф4 in native mode if its fixtures pass, else file mode.
- **FR-29** [Ф3] Agent output is obtained by the CLI's native schema flag or file mode, validated against the stage contract, given one repair turn, then failed `invalid_output`.
- **FR-30** [Ф3] Limit, auth and transient failures are classified only from typed fields of the CLI's terminal event; a missing or unknown terminal shape is `protocol_error`.
- **FR-31** [Ф3] The routing table `(work_type × stage × tier) → ordered candidates` resolves by most specific match; an ambiguous or unknown key fails config load.
- **FR-32** [Ф4] A candidate `(cli, model)` on an account is eligible only if every pool that applies to the model has a reading fresh by `collected_at` and above its reserve; a configured pool missing from the readings makes those models ineligible and raises an alert.
- **FR-33** [Ф4] A cooldown is keyed by `(account, pool)` with its source event id and blocks only the models that pool applies to.
- **FR-34** [Ф3] The resolved `(cli, model, effort, account)` is stored on the stage run; a resume uses the same values.
- **FR-35** [Ф4] A task pin on cli or model is never overridden; an unavailable pin is a wait reason, not a fallback.
- **FR-36** [Ф3] The CLI session id is assigned before launch; an interrupted stage run resumes that session.
- **FR-37** [Ф3] The stall watchdog, inside the unit, stops a run with no CLI event for `stall_s` (`stalled`); a process that outlives its terminal event by `exit_grace_s` is killed; both keep working while faro is down.
- **FR-38** [Ф3] The wall budget counts only the agent's `running` time and is set per tier.
- **FR-39** [Ф3] Retries follow the retry ladder (ADR-0001 §6); the same `(stage, class, signature)` twice in a row opens a gate, except `limit` and `auth`.
- **FR-106** [Ф3] A ladder retry creates the next stage run in the same transaction as the failure, with `retry_after` when it must wait; a running task therefore always has a current run, shown by `/v1/queue` (`retry_backoff`), and a cancel of a waiting run of any kind ends it at once (G-5).

### Resources (hostres)
- **FR-40** [Ф3] Every stage run holds a hostres lease taken by the worker in Prepare, with the whole need declared up front; its unit starts through `hostres exec`, so the payload runs only while the lease is confirmed `granted`, and its process tree runs in the lease slice.
- **FR-41** [Ф3] While hostres is unreachable, no new stage run starts (`hostres_unavailable`), runs reconciling a persisted submit intent stay in their current state with `hostres_unavailable` wait (raising `hostres_unreachable` alert after a fixed time, D-123), running units continue, and the same session resumes afterwards.
- **FR-99** [Ф3] The submit intent is the hostres `request_id` (UUIDv7), persisted in SQLite before the first send; one unbounded function (`reconcileIntent`) reconciles lost or ambiguous hostres submit replies on the live attempt, on stop/cancel, and on restart (resending `POST /v1/leases` per hostres FR-10 or looking up `GET /v1/sessions/{sid}/lease?request_id=K` per FR-27, with capped backoff and no `failed(unreconciled)` bound, D-123); a later dispatch attempt recovers before it relaunches: it attaches to a live unit, reports a run that ended while faro was down from its run dir, and starts a payload only when hostres shows none was confirmed; an uncertain start ends in exactly one execution or a `failure` gate.
- **FR-100** [Ф3] Cancelling a `starting` run ends its lease and the run `stopped(cancel)` even if no unit ever existed; no payload starts after the cancel, because a start claim re-checks the run state and the absence of a stop in the same statement (V-10) and the worker reconciles any timed-out `StartTransientUnit` systemd job and unit until inactive before emitting `stage_run.ended` (X-2, X-3, D-120); the run's prepared metadata (unit, run dir, temp dir, the resolved lease) is recorded before its terminal event (G-1, V-3). Once a cancel is recorded, the run's end cancels the task whatever the run reports: its result is stored, and no successor, retry or gate follows (V-11).
- **FR-101** [Ф3] A lease lost while its run is active stops the run through a typed observation; no new attempt starts until the old unit is inactive.
- **FR-104** [Ф3] Every request faro sends is valid against the vendored, pinned hostres schema, and everything it stores from hostres is an explicit projection that keeps unknown values as `unknown`; the validator checks both against the hostres fixtures.
- **FR-107** [Ф3] The terminal report of a stage run closes every open outbox command of that run in the same transaction (G-1).
- **FR-108** [Ф3] faro holds each hostres session reference (`sessions_file` `{current, retiring[]}`) until `reconcileIntent` returns a terminal state or confirmed `404` in the current `history_gen` (and once `hostres_lease_id` is recorded, while open in SQLite `OpenLeases`; `stage_run.ended` alone never retires a session; startup queries SQLite for persisted unreconciled intents and `OpenLeases`, V-4, D-115, D-123), records a lease id in the run dir before its unit starts, and never replays a request id in a session newer than the one that submitted it unless confirmed `404`; a cancel or reconcile works across any faro downtime (G-2).
- **FR-109** [Ф3] `hostres exec` exit codes map by hostres CI §0: 77 `lease_lost`, 69 and 2 `spawn_error` (never `lost`), with the lease released `abandoned` (G-6).
- **FR-42** [Ф2, owner: hostres] Leases queue by class, then FIFO by lease seq; the wait reason is computed at read time.
- **FR-43** [Ф2, owner: hostres] CPU is shared by `cpu.weight` (idle CPU is burst).
- **FR-44** [Ф2, owner: hostres] The GPU is an exclusive lease; no holder is asked to yield, frozen or preempted.
- **FR-45** [Ф2, owner: hostres] Leases belong to a heartbeated session; lease seq is the fencing token; usage and waits are accounted per lease and carried by every terminal lease view.
- **FR-46** [Ф2, owner: hostres] On a host without cgroups, hostres serves the same API in slots mode.
- **FR-47** — removed: GPU yield is deferred in hostres v1 (decision of 26.11).
- **FR-48** [Ф6, owner: hostres] Admission charges measured usage instead of declared tokens.

### Verification, integration and delivery
- **FR-49**–**FR-57** [Ф4] Checks from the repo contract, JUnit only, red-tree memory with an audited rerun grant, merge of fresh `origin/main`, in-diff attribution, skipped tests red, `overrun` gate, review with one answer per AC number and a 2-loop limit. (Text kept in git history at step 05; redesigned by Ф4.)
- **FR-58** [Ф3] After a read-only stage, the workspace tree and status and the live checkouts' HEAD and status are unchanged, else `permission_violation`.
- **FR-59**–**FR-64**, **FR-103** [Ф4] Integrate (already-landed check, porcelain push classes, conflict back to execute, landed is final for agents), deploy only by policy, deploy and rollback with probes, `superseded`, and intents before effects (see ADR-0001 §Later, G-7).
- **FR-65** [Ф3] The vault lane delivers to `second-brain` under its repo lease and validates note front-matter before push.
- **FR-102** [Ф3] A vault push validates the candidate `ref` (bounded Cyrillic `slug(title)`, `<= 471` UTF-8 chars per D-110, valid `rel_path`/`AgentText`) and front-matter before writing `intent.json` or pushing (D-119), then records its intent (ref, expected tip, commit, path, blob) before pushing; after any ambiguous outcome the next attempt fetches and, if the commit or the blob is on `origin/main`, reports the original path and SHA without pushing again. The path and bytes are pure functions of the job's inputs (the execute result carried in the job, V-9; task seq, title, `created` = task creation time) and `notes_dir` (G-14); the intent lives in one dir per logical delivery, and every later attempt reuses its first path (V-14).

### Human in the loop
- **FR-66** [Ф3] A gate has kind, question, options, default option and an optional deadline, and opens only from a typed input; option semantics come from `gate.v1` `x-faro-gate-kinds` only; only a cancel default applies at a deadline (Q3).
- **FR-67** [Ф4] An approval gate never resolves to approve by timeout or error.
- **FR-68** [Ф3] Notifications go out for gates, alerts, imported hostres warnings and switch expiry as `send_notification` commands built by the pure `notify.For`; each attempt's result is an input event.
- **FR-69** [Ф5] A manual action (`host.change` apply) is typed: command, host, expected effect, verify probe.

### Observability
- **FR-70** [Ф3] All state changes are events in the `event.v1` envelope; each input appends itself and its derived events in one transaction.
- **FR-71** [Ф3] The per-task stage timeline (states, run time and wait time per stage run) is computed from events.
- **FR-72** [Ф3] Tokens and exact decimal `cost_usd` (`TEXT`, never `REAL`, D-116) are stored per invocation only and summed in Go from those rows per stage run, stage and task; usage without a terminal event is summed from typed stream events and marked partial.
- **FR-73** [Ф3] Saved queries (cost, run and wait time per reason, failure rate) are served by `/v1/insights`; each decision's wait is counted exactly once (G-14).
- **FR-74** [Ф3] The read API is versioned (`/v1`), schema-pinned, and the event log is readable by seq (`since=`); an SSE stream follows in Ф4.
- **FR-90** [Ф3] Logs are one JSON object per line on stderr (journald) with `ts`, `level`, a fixed `msg` code, and the applicable `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id`.
- **FR-91** [Ф3] The claim and admit decisions record the wait split (paused, retry backoff, contention) computed at decision time from durable rows only; hostres queue time per reason comes from the lease's terminal view (G-14).
- **FR-92** [Ф4] Quota readings per pool are kept as a time series and served per pool over time.
- **FR-93** [Ф3] Each stage run stores the highest `(history_gen, rev)` projection of its hostres lease view (fenced against `hostres_cursor.history_gen` by the writer and persisted atomically from `core/task`'s accepted aggregate, preserving terminal views on terminal runs, R-9c); `OpenLeases` watches only `lease_json IS NULL` or `state IN ('queued', 'granted', 'draining')` (excluding `'unknown'` and terminal states so confirmed `404` stops polling without looping, D-123); the lease is watched until terminal, so final usage and waits are recorded on every ending (G-10); a hostres lease event only triggers a GET of the view (V-2); after a hostres history loss, `rescan_needed` persists crash-final re-read of every affected lease before long-polls or SSE resume (V-5, D-115); `/health` shows hostres health.
- **FR-94** [Ф4] `GET /v1/routing` shows per account × pool remaining, reset, reserve, reading age, applicable models and spend, and per account × model eligibility with reasons.

### Agent session capture
- **FR-95** [Ф3] Every CLI invocation's stdout and stderr are saved byte for byte in the run dir before decoding.
- **FR-96** [Ф3] Each stage run records a pointer to the CLI's native transcript (path, sha256, byte range it appended), never a copy; not found is null.
- **FR-97** [Ф3] Each stage run writes `faro.run-manifest.v1` (the stage-run read model plus revision, time and CLI home) atomically at Collect and at its terminal state; manifests hold no message text.
- **FR-98** [Ф3] Usage is stored per invocation with the CLI's reported model (Ф4: codex reasoning tokens).

### Operations
- **FR-75** [Ф3] Config with an unknown key or a type error fails load, and the process does not start.
- **FR-76** [Ф3] Pause stops claims (Ф3 global; Ф4 per repo and work type) with actor and reason; queued tasks show `paused`.
- **FR-77** [Ф4] Hold stops an interruptible run with a checkpoint (a non-interruptible one at its boundary) until release.
- **FR-78** [Ф4] Drain stops new stage runs and reports the remaining active ones until zero.
- **FR-79** [Ф4] Self-deploy runs from a maintenance unit at a stage boundary with faro stopped, keeps the previous binary, and is recorded by the new binary before dispatch reopens (ADR-0001 §Later, G-7).
- **FR-80** [Ф3] `/health` reports DB, engine lag, due outbox rows, the next deadline, hostres (reachability, contract, sessions, health), runner CLI versions, disk, last GC and backup, and open alerts.
- **FR-81** [Ф3] Health degradations raise and clear typed alerts through notify. A hostres warning/alert event is imported once, keyed by `(host_id, event_id)`, notified, and never left open; the subscriber cursor `(instance_id, seq)` commits with each import, and a hostres restore (`410 cursor_unknown`) triggers a resync from the start and a new lease-revision baseline (G-13, V-5).
- **FR-82** [Ф3] An online backup runs every `backup_every_s` (default daily) and before each migration; the restore check verifies integrity and the event count.
- **FR-83** [Ф3] GC runs inside faro every `gc_every_s`: raw CLI logs after `cli_log_retention_days` (≥ 30), run dirs and workspaces after their retention (never removing a `run_dir` while SQLite shows an open lease or unreconciled submit intent for that run, D-123), and any temp or workspace dir whose owner names a terminal run; a delivery dir only once its task is terminal (V-14); manifests are never deleted; each run is a command result event.
- **FR-84** [Ф3] Every switch stores actor, reason and optional `expires_at`; an expired switch reverts to its default and is notified; the expiry names the row it expires and never clears a newer one (V-7).
- **FR-85** [Ф5] Open Hermes cards of a repo are imported into typed tasks when the repo moves.
- **FR-86** [Ф5] Every `kanban.db` consumer in ADR-0002 §Later reads faro's API or the frozen archive.

### Remote workers
- **FR-87** [Ф3] A stage run is a serialisable `job.v1` carrying every input the worker needs, executed through the `Worker` interface; the local worker is the only one before Ф6.
- **FR-88** [Ф6] `faro worker` runs a job on a remote Linux or macOS machine, takes leases from that host's hostres, and streams events back.
- **FR-89** [Ф6] A worker that misses its heartbeat TTL fails its stage run with class `lost`.

## Non-functional requirements
- **NFR-1** [Ф3] No decision from free text: no decision reads a prose field; tool output is parsed only from machine formats (JSON, `--porcelain`, `-z`, JUnit XML).
- **NFR-2** [Ф3] Contracts have one source, the JSON Schemas in `contracts/`; Go and HQ TypeScript types and CLI wire schemas are generated, and CI fails on stale generated code.
- **NFR-3** [Ф3] The schema is relational with one goose migration per phase, written when the phase starts; no key-value table; each fact has one writer, listed in the owner table.
- **NFR-4** [Ф3] Fail closed: an unknown enum value, config key, CLI event shape or DB state stops that decision with an error and never takes a default.
- **NFR-5** [Ф3] Transitions are idempotent by event id, command id and attempt, lease rev, SHA or boot id; no join or dedupe uses a time window or id order.
- **NFR-6** [Ф3] `core/` imports no IO, clock, randomness, network, filesystem, exec or database package (depguard + forbidigo).
- **NFR-7** [Ф3] The `exhaustive` linter passes; every switch over a state or kind enum is exhaustive.
- **NFR-8** [Ф3] Tests are deterministic: fake clock, fake IDSource, fake CLI, fake hostres, fake git remote; real processes only in tests tagged `realproc`.
- **NFR-9** [Ф3] Only the faro daemon writes the DB; a second writer fails to start (exclusive lock).
- **NFR-10** [Ф3] Size budget: ≤ 2,000 lines per package and ≤ 80 lines per function (lint); each feature's spec-lite names its kill metric and date.
- **NFR-11** [Ф3] Kill -9 of faro at any point never duplicates a side effect and never kills a running agent: every side effect has a durable intent, a probe after an ambiguous outcome and one resulting event (ADR-0001 §13; `docs/acceptance-scenarios.md`).
- **NFR-12** [Ф3] All timestamps are UTC from the injected clock; order comes from writer seq, never from timestamps or ids.
- **NFR-13** [Ф3] Every file faro writes that another process reads is written via temp file + rename.
- **NFR-14** [Ф3] faro deletes files only inside its own roots (run dirs, temp roots, workspaces it created), never paths read from tool output, and never touches CLI account homes.
- **NFR-15** [Ф3] Every subprocess and network call has an explicit timeout from config.
- **NFR-16** [Ф3] faro code holds no repo-specific rule; per-repo behaviour comes from that repo's contract.
- **NFR-17** [Ф3] One static binary for linux/amd64 and linux/arm64; darwin/arm64 for the worker in Ф6.
- **NFR-18** [Ф3] The raw CLI streams (FR-95) form a replay corpus that pins classification decisions; a change may not reduce agreement (enforced from Ф4).
- **NFR-19** [Ф3] No regex anywhere: no `regexp` import in the module, tests included (forbidigo/depguard), and no JSON Schema regex keyword (validator); an exception needs Dima's approval through an ADR.
- **NFR-20** [Ф3] Identity ids are UUIDv7 generated outside the pure core; systemd unit names use 32 hex digits, never a dashed UUID.
- **NFR-21** [Ф3] Native transcripts and raw CLI logs are 0600 in 0700 dirs and are never served by the API, HQ or Discord.
- **NFR-22** [Ф3] Retention: events, stage runs, invocations and manifests are kept forever (backed up); raw CLI logs at least 30 days; journald logs by host policy.
- **NFR-23** [Ф3] Contracts, declarations and DDL hold only the current phase; a later phase's schema, enum values and migration are designed when it starts (G-16).

## Non-goals
Multi-tenancy; cloud sandboxes; speculative merge pipelines; a workflow-engine UI or a hand-moved board; free/OpenRouter models for real work; preempt and GPU yield; EASY backfill; weighted-random routing; a unified session format before the raw corpus exists; designing a phase's schemas before it starts.
