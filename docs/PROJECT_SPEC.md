# faro: project spec

Status: proposed (step 04: review 0001 and decisions applied; step 05: cross-model review 0002 applied, `plan/05-fix-log.md`). Source: plan of record §1, §5, §9 and its decision log. Each line is one testable statement. Tags: the phase that delivers it (plan §9: Ф2 hostres pilot, Ф3 walking skeleton, Ф4 `dev.repo` on faro itself, Ф5 repo moves, Ф6 extensions). `owner: hostres` requirements are delivered in the hostres repo and consumed through `hostres.v1`. Numbers are stable; a removed requirement keeps its number with the reason.

Terms: *task*, *work type*, *role*, *stage run*, *invocation*, *workspace*, *lease*, *artifact*, *event* (input or derived), *gate* as in [ADR-0001](adr/0001-faro-architecture.md), [ADR-0002](adr/0002-task-store.md), [ADR-0004](adr/0004-agent-runs.md). Ф3 scope: [phase-3-slice](phase-3-slice.md).

## Functional requirements

### Intake and task store
- **FR-1** [Ф3] `faro task create` accepts a `task-spec.v1` JSON; a spec that fails the schema or the declaration's intake rules is rejected with typed errors and nothing is stored.
- **FR-2** [Ф3] The HTTP intake `POST /v1/tasks` runs the same validation as the CLI; the CLI writes only through this API.
- **FR-3** [Ф3] A repeated `(source, idempotency_key)` with the same hash as the original submission returns the existing task, also after the draft was edited; with a different hash it returns `409` and stores nothing.
- **FR-4** [Ф3] Dependencies form a DAG: a link that would create a cycle is rejected; a task is not claimed while any parent is not `done`.
- **FR-5** [Ф3] Every `Schedule` pass moves each `queued` child of a `failed` or `cancelled` parent that has no open gate to `blocked` with a `dependency_failed` gate (level-triggered).
- **FR-6** [Ф3] Every comment carries a typed author (`dima | randy | agent | system | external`) plus an id; a comment without a known author is rejected.
- **FR-7** [Ф4] A `steer` comment is accepted only from `dima` or `randy`; it is delivered by stopping the agent at a checkpoint and resuming with the steer as the next user turn, at most 3 per stage run; delivery is recorded.
- **FR-8** [Ф3] A `draft` task is never scheduled; only `faro task release` makes it `queued`.
- **FR-9** [Ф6] External systems submit tasks with a per-system API token mapped to the actor `external:<system>`.
- **FR-10** [Ф5] The Discord adapter creates tasks and answers gates through the HTTP API as the mapped actor.

### Work types and roles
- **FR-11** [Ф3] Work types are declarations validated against `work-type.v1` and the loader rules at startup; an invalid declaration stops startup.
- **FR-12** [Ф3] A task pins its work type's name, version and content hash at intake; later declaration changes do not affect it.
- **FR-13** [Ф3] A new work type built only from existing stage kinds needs a declaration file and no Go or intake-schema change.
- **FR-14** [Ф3] A new stage kind needs an adapter implementing `StageAdapter`; an unhandled kind fails the `exhaustive` lint.
- **FR-15** [Ф3] Work types `research` (intake aliases `research.repo`, `research.multi`, `research.web`) and `report` run end to end.
- **FR-16** [Ф4] Work types `dev.repo` and `adr` run end to end.
- **FR-17** [Ф5] Work types `host.inspect`, `host.change` and `ops.deploy` run end to end.
- **FR-18** [Ф6] Work types `micro` and `dev.multi` run end to end.
- **FR-19** [Ф3] A role manifest is validated at load; a task naming an unknown or incompatible role is rejected at intake.
- **FR-20** [Ф3] The effective permission of a stage is the intersection of the work-type stage permission and the role ceiling.
- **FR-21** [Ф3] The agent prompt is assembled by the worker in the fixed order of ADR-0001 §8; its sha256 and the agent-skills commit are stored on the stage run.

### Scheduling
- **FR-22** [Ф3] Order is priority class, then FIFO by `enqueue_seq`; aging raises a waiter one class per `aging_s`, never into the top class.
- **FR-23** [Ф3] The agent-slot limit (active agent stage runs) holds at every instant (property test over random input sequences).
- **FR-24** [Ф4] A per-repo running-task limit holds; an `exclusive` task runs alone among tasks of its repo.
- **FR-25** [Ф3] At most one stage run per repo holds the repo lease (vault deliver in Ф3; integrate, deploy, rollback and verify of that repo's target in Ф4; Ф6 one dev.multi integrate holds the set of its repos); its fencing token is the writer seq of the admitting event; a result for a run that does not hold the lease, or an older attempt, is rejected.
- **FR-26** [Ф3] Every queued task and waiting or starting stage run exposes a typed wait-reason list computed from live state at read time, including hostres's own wait status passed through.
- **FR-27** [Ф3] The scheduler is deterministic: the same snapshot yields the same decisions; every id `Apply` creates is derived from the input's id, so replaying a stored input reproduces the same bytes.

### Agent execution and routing
- **FR-28** [Ф3] Agents run only through the official CLIs on subscription credentials, with the account's home: `claude` in Ф3, `codex` in Ф4, `agy` from Ф4 in native mode if its fixtures pass, else file mode.
- **FR-29** [Ф3] Agent output is obtained by the CLI's native schema flag or file mode, validated against the stage contract, given one repair turn, then failed `invalid_output`.
- **FR-30** [Ф3] Limit, auth and transient failures are classified only from typed fields of the CLI's terminal event; a missing or unknown terminal shape is `protocol_error`.
- **FR-31** [Ф4] The routing table `(work_type × stage × tier) → ordered candidates` resolves by most specific match; an ambiguous or unknown key fails config load.
- **FR-32** [Ф4] A candidate `(cli, model)` on an account is eligible only if every pool that applies to the model (`applies_to`, or all models when absent) has a reading fresh by `collected_at` and above its reserve; a configured pool missing from the readings makes the models it applies to ineligible and raises an alert.
- **FR-33** [Ф4] A cooldown is keyed by `(account, pool)` with its source event id and blocks only the models that pool applies to; it clears only when the provider reset passes or a reading collected after it shows headroom.
- **FR-34** [Ф3] The resolved `(cli, model, effort, account)` is stored on the stage run; a resume uses the same values.
- **FR-35** [Ф4] A task pin on cli or model is never overridden; an unavailable pin is a wait reason, not a fallback.
- **FR-36** [Ф3] The CLI session id is assigned before launch (claude) or stored at first sight (codex); an interrupted stage run resumes that session (Ф4: from its checkpoint).
- **FR-37** [Ф3] The stall watchdog, inside the unit, stops a run with no CLI event for `stall_s` (`failure_class=stalled`); a process that outlives its terminal event by `exit_grace_s` is killed; both keep working while faro is down.
- **FR-38** [Ф3] The wall budget counts only the agent's `running` time, never lease waits or faro-run steps, and is set per tier. (Moved from Ф4: a looping research agent is caught by no other watchdog.)
- **FR-39** [Ф3] Retries follow the retry ladder (ADR-0001 §6); the same `(stage, class, signature)` twice in a row opens a gate, except `limit` and `auth`.

### Resources (hostres)
- **FR-40** [Ф3] Every stage run holds a hostres lease taken by the worker in Prepare, with the whole need declared up front (no child leases); its unit starts through `hostres exec`, so the payload runs only while the lease is confirmed `granted`, and its whole process tree runs in the lease slice.
- **FR-41** [Ф3] While hostres is unreachable, no new stage run starts (`hostres_unavailable`), running ones continue, and the same session resumes afterwards.
- **FR-99** [Ф3] A later dispatch attempt of a start recovers before it relaunches: it attaches to a live unit, reports a run that ended while faro was down from its run dir, and starts a payload only when hostres shows none was confirmed; an uncertain start ends in exactly one execution or a `failure` gate.
- **FR-100** [Ф3] Cancelling a `starting` run cancels its lease by request, whether queued or just granted, and ends the run `stopped(cancel)` even if no unit ever existed; no payload starts after the cancel.
- **FR-101** [Ф3] A lease lost while its run is active stops the run through a typed observation; no new attempt starts until the old unit is inactive.
- **FR-104** [Ф3] Every request faro sends is valid against the vendored, pinned hostres schema, and everything it stores from hostres is an explicit projection that keeps unknown values as `unknown`; the validator checks both against the hostres fixtures.
- **FR-42** [Ф2, owner: hostres] Leases queue by class, then FIFO by lease seq; the wait reason is computed at read time.
- **FR-43** [Ф2, owner: hostres] CPU is shared by `cpu.weight` (idle CPU is burst). (Interactive borrowing is deferred in hostres v1.)
- **FR-44** [Ф2, owner: hostres] The GPU is an exclusive lease; an `interactive` waiter goes first; no holder is asked to yield, frozen or preempted.
- **FR-45** [Ф2, owner: hostres] Leases belong to a heartbeated session; lease seq is the fencing token; usage is accounted per lease (`cpu_usec`, memory peak) and returned in the release receipt.
- **FR-46** [Ф2, owner: hostres] On a host without cgroups, hostres serves the same API in slots mode.
- **FR-47** — removed: GPU yield is deferred in hostres v1 (decision of 26.11), so faro has no yield path.
- **FR-48** [Ф6, owner: hostres] Admission charges measured p90 usage instead of declared tokens.

### Verification
- **FR-49** [Ф4] Checks are the repo's declared `repo-contract` steps, run by faro inside a lease, never by the agent.
- **FR-50** [Ф4] Per-test results come only from the JUnit XML a step declares; a step without JUnit yields pass or fail by exit code only.
- **FR-51** [Ф4] A `(repo, tree, step)` that went red is not re-run unless the tree changes or an audited grant points at that red row; this fact has one table.
- **FR-52** [Ф4] `faro checks allow-rerun --check <id> --why` records the actor and reason as an event and is the only override.
- **FR-53** [Ф4] Before checks or integration re-run after an outside-diff red, faro merges the current `origin/main` into the workspace.
- **FR-54** [Ф4] A red test is in the diff when its JUnit `file` (repo-relative) is a diff path; an unattributable red goes to the agent with the log.
- **FR-55** [Ф4] A goal step whose JUnit reports skipped tests counts as red (`skipped_tests`).
- **FR-56** [Ф4] A step exceeding its declared `timeout_s` ends `overrun`, which opens a gate.
- **FR-57** [Ф4] Review is a read-only agent returning `review.v1`: verdict `pass | fix | escalate` and one answer per AC number with evidence; after 2 `fix` loops a gate opens.
- **FR-58** [Ф3] After a read-only stage, the workspace tree and status and the live checkouts' HEAD and status are unchanged, else `permission_violation`.

### Integration and delivery
- **FR-59** [Ф4] Integrate: hold the repo lease; if the branch head is already on `origin/main`, report `landed` without running steps; else merge fresh `origin/main`, run the land steps, `git push --porcelain`, and classify from porcelain status lines only (`push_raced` vs `push_refused`).
- **FR-60** [Ф4] A merge conflict aborts the merge, leaves the workspace clean, and routes to `execute` with a typed conflict input.
- **FR-61** [Ф4] An accepted push records the pushed SHA as `landed`; no graph edge and no runtime transition leads that repo back to an agent stage.
- **FR-62** [Ф4] Deploy runs only through the repo-contract entrypoint, only when the repo policy is `auto`, or `on-grant` with a typed task grant.
- **FR-63** [Ф4] After deploy, faro probes health and requires running revision = pushed SHA; otherwise a `deploy_failed` gate opens. A retry probes first and never re-runs a deploy that is live; a target running a third revision is `superseded` and is neither deployed over nor rolled back.
- **FR-64** [Ф4] Rollback is its own stage (deploy in rollback mode) followed by a verify against the previous revision; a verified rollback ends `done(rolled_back)`, a failed one opens `failure`.
- **FR-65** [Ф3] The vault lane integrates `second-brain` docs-only under its repo lease and validates note front-matter before push.
- **FR-102** [Ф3] A vault push records its intent (ref, expected tip, commit, path, blob) before pushing; after any ambiguous outcome the next attempt fetches and, if the commit or the blob is on `origin/main`, reports the original path and SHA without pushing again.
- **FR-103** [Ф4] An integrate push and a deploy record their intent before the effect and probe after an ambiguous outcome; integrate reports the exact merge commit it pushed; an undecidable probe opens a gate.

### Human in the loop
- **FR-66** [Ф3] A gate has kind, question, options, default option, deadline and timeout policy, and opens only from a typed input; option semantics come from `gate.v1` `x-faro-gate-kinds` only.
- **FR-67** [Ф4] An approval gate never resolves to approve by timeout or error.
- **FR-68** [Ф3] Notifications go out for gates and alerts (Ф4: opt-in task events) as `send_notification` commands built by the pure `notify.For`; each attempt's result is an input event.
- **FR-69** [Ф5] A manual action (`host.change` apply) is typed: command, host, expected effect, verify probe; `verify` runs the probe after the human confirms.

### Observability
- **FR-70** [Ф3] All state changes are events in the `event.v1` envelope; each input appends itself and its derived events in one transaction.
- **FR-71** [Ф3] The per-task stage timeline (states, run time and wait time per stage run) is computed from events.
- **FR-72** [Ф3] Tokens and cost are stored per invocation only and summed from those rows per stage run, stage and task; usage without a terminal event is summed from typed stream events and marked partial.
- **FR-73** [Ф3] Saved queries (cost, run and wait time per reason, failure rate; Ф4 quota per pool) are served by `/v1/insights`.
- **FR-74** [Ф3] The read API is versioned (`/v1`), schema-pinned, and offers an SSE event stream resumable by seq.
- **FR-90** [Ф3] Logs are one JSON object per line on stderr (journald) with `ts`, `level`, a fixed `msg` code, and the applicable `seq`, `task_id`, `stage_run_id`, `command_id`, `lease_id`.
- **FR-91** [Ф3] Wait time is attributed to the primary wait reason of each scheduler pass and recorded with the claim or admit decision; hostres queue time per reason comes from the lease receipt.
- **FR-92** [Ф4] Quota readings per pool are kept as a time series and served per pool over time.
- **FR-93** [Ф3] Each stage run stores the projected release receipt (waited, held, usage); a `draining` receipt is completed when the lease ends; `/health` shows hostres health and metrics.
- **FR-94** [Ф3] `GET /v1/routing` shows per account × pool: remaining, reset time, reserve, reading age, applicable models, and quota spent per stage run when the CLI reports it; and per account × model: eligibility with reasons.

### Agent session capture
- **FR-95** [Ф3] Every CLI invocation's stdout and stderr are saved byte for byte in the run dir before decoding.
- **FR-96** [Ф3] Each stage run records a pointer to the CLI's native transcript (path, home, sha256, byte range it appended), never a copy; not found is null, not a failure.
- **FR-97** [Ф3] Each stage run writes `faro.run-manifest.v1` atomically at Collect and at its terminal state; manifests hold no message text.
- **FR-98** [Ф3] Usage is stored per invocation with the CLI's reported model and, for codex, reasoning tokens.

### Operations
- **FR-75** [Ф3] Config with an unknown key or a type error fails load, and the process does not start.
- **FR-76** [Ф3] Pause stops claims (Ф3 global; Ф4 per repo and work type) with actor and reason; queued tasks show `paused`.
- **FR-77** [Ф4] Hold stops an interruptible run with a checkpoint (a non-interruptible one at its boundary) with no restart until release; release resumes the session.
- **FR-78** [Ф4] Drain stops new stage runs and reports the remaining active ones until zero.
- **FR-79** [Ф4] Self-deploy runs from a maintenance unit at a stage boundary: drain → zero units → stop faro → backup → swap → migrate → start → verify; it keeps the previous binary, rolls back by a marker file keyed by operation id, and is recorded as one event before dispatch reopens.
- **FR-80** [Ф3] `/health` reports DB, engine lag, outbox backlog, overdue timers, hostres (reachability, contract, session, health), runner CLI versions, disk, last GC and backup, quota reading age, and open alerts.
- **FR-81** [Ф3] Health degradations and hostres `warning`/`alert` events raise typed alerts through notify; a hostres event is imported once, keyed by `(host_id, event_id)`, with its cursor committed in the same transaction; Ф4 adds stale or missing quota readings.
- **FR-82** [Ф3] An online backup runs daily and before each migration; the restore check verifies integrity and the event count.
- **FR-83** [Ф3] GC runs on a schedule inside faro: raw CLI logs after `cli_log_retention_days` (≥ 30), run dirs and worktrees after their retention, temp dirs of ended runs whose owner file names that run; manifests are never deleted; each run is a command result event.
- **FR-84** [Ф3] Every switch stores actor, reason and optional `expires_at`; an expired switch reverts and alerts.
- **FR-85** [Ф5] Open Hermes cards of a repo are imported into typed tasks when the repo moves; a card without front-matter becomes a `draft` marked `needs_rewrite`.
- **FR-86** [Ф5] Every `kanban.db` consumer in ADR-0002 §10 reads faro's API or the frozen archive.

### Remote workers
- **FR-87** [Ф3] A stage run is a serialisable `job.v1`, executed through the `Worker` interface; the local worker is the only one before Ф6.
- **FR-88** [Ф6] `faro worker` runs a job on a remote Linux or macOS machine, takes leases from that host's hostres, and streams events back; control stays on the host.
- **FR-89** [Ф6] A worker that misses its heartbeat TTL fails its stage run with class `lost`, which goes through the retry ladder.

## Non-functional requirements
- **NFR-1** [Ф3] No decision from free text: no decision reads a prose field; tool output is parsed only from machine formats (JSON, `--porcelain`, `-z`, JUnit XML).
- **NFR-2** [Ф3] Contracts have one source, the JSON Schemas in `contracts/`; Go and HQ TypeScript types and CLI wire schemas are generated, and CI fails on stale generated code.
- **NFR-3** [Ф3] The schema is relational with goose migrations split by phase; no key-value table; each fact has one writer, listed in the owner table.
- **NFR-4** [Ф3] Fail closed: an unknown enum value, config key, CLI event shape or DB state stops that decision with an error and never takes a default.
- **NFR-5** [Ф3] Transitions are idempotent by event id, command id and attempt, SHA or boot id; no join or dedupe uses a time window or id order.
- **NFR-6** [Ф3] `core/` imports no IO, clock, randomness, network, filesystem, exec or database package (depguard + forbidigo).
- **NFR-7** [Ф3] The `exhaustive` linter passes; every switch over a state or kind enum is exhaustive.
- **NFR-8** [Ф3] Tests are deterministic: fake clock, fake IDSource, fake CLI, fake hostres, fake git remote; real processes only in tests tagged `realproc`.
- **NFR-9** [Ф3] Only the faro daemon writes the DB; a second writer fails to start (exclusive lock).
- **NFR-10** [Ф3] Size budget: ≤ 2,000 lines per package and ≤ 80 lines per function (lint); each feature's spec-lite names its kill metric and date.
- **NFR-11** [Ф3] Kill -9 of faro at any point never duplicates a side effect and never kills a running agent: every side effect has a durable intent, a probe after an ambiguous outcome and one resulting event (ADR-0001 §15; `docs/acceptance-scenarios.md`).
- **NFR-12** [Ф3] All timestamps are UTC from the injected clock; order comes from writer seq, never from timestamps or ids.
- **NFR-13** [Ф3] Every file faro writes that another process reads is written via temp file + rename.
- **NFR-14** [Ф3] faro deletes files only inside its own roots (run dirs, temp roots, worktrees it created), never paths read from tool output, and never touches CLI account homes.
- **NFR-15** [Ф3] Every subprocess and network call has an explicit timeout from config.
- **NFR-16** [Ф3] faro code holds no repo-specific rule; per-repo behaviour comes from that repo's contract.
- **NFR-17** [Ф3] One static binary for linux/amd64 and linux/arm64; darwin/arm64 for the worker in Ф6.
- **NFR-18** [Ф3] The raw CLI streams (FR-95) form a replay corpus that pins classification decisions; a change may not reduce agreement (enforced from Ф4).
- **NFR-19** [Ф3] No regex anywhere: no `regexp` import in the module, tests included (forbidigo/depguard), and no JSON Schema regex keyword (validator); an exception needs Dima's approval through an ADR.
- **NFR-20** [Ф3] Identity ids are UUIDv7 generated outside the pure core; systemd unit names use 32 hex digits, never a dashed UUID.
- **NFR-21** [Ф3] Native transcripts and raw CLI logs are 0600 in 0700 dirs and are never served by the API, SSE, HQ or Discord.
- **NFR-22** [Ф3] Retention: events, stage runs, invocations and manifests are kept forever (backed up); raw CLI logs at least 30 days; journald logs by host policy.

## Non-goals
Multi-tenancy; cloud sandboxes; speculative merge pipelines; a workflow-engine UI or a hand-moved board; free/OpenRouter models for real work; preempt and GPU yield; EASY backfill; weighted-random routing; a unified session format before the raw corpus exists.
