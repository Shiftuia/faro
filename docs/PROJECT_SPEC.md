# faro: project spec

Status: proposed (step 01). Source: plan of record §1, §5, §9 and its decision log. Each line is one testable statement. Tags: the phase that delivers it (plan §9: Ф2 hostres pilot, Ф3 walking skeleton, Ф4 `dev.repo` on faro itself, Ф5 repo moves, Ф6 extensions). Requirements tagged `owner: hostres` are delivered in the hostres repo and consumed by faro through its contract.

Terms: *task*, *work type*, *role*, *stage run*, *workspace*, *lease*, *artifact*, *event*, *gate* as in [ADR-0001](adr/0001-faro-architecture.md) and [ADR-0002](adr/0002-task-store.md).

## Functional requirements

### Intake and task store
- **FR-1** [Ф3] `faro task create` accepts a `task-spec.v1` JSON; a spec that fails the schema is rejected with the schema errors and nothing is stored.
- **FR-2** [Ф3] The HTTP intake `POST /v1/tasks` runs the same validation as the CLI; the CLI writes only through this API.
- **FR-3** [Ф3] A repeated `(source, idempotency_key)` with the same payload hash returns the existing task id; with a different hash it returns `409` and stores nothing.
- **FR-4** [Ф3] Dependencies form a DAG: a link that would create a cycle is rejected; a task does not start while any parent is not `done`.
- **FR-5** [Ф3] When a parent ends `failed` or `cancelled`, each `queued` child moves to `blocked` with a `dependency_failed` gate.
- **FR-6** [Ф3] Every comment carries a typed author (`dima | randy | agent | system | external`) plus an id; a comment without a known author is rejected.
- **FR-7** [Ф4] A `steer` comment is accepted only from `dima` or `randy`, is delivered to the running agent once at its next turn boundary, and its delivery is an event.
- **FR-8** [Ф3] A `draft` task is never scheduled; only `faro task release` makes it `queued`.
- **FR-9** [Ф6] External systems submit tasks with a per-system API token; the token maps to the actor `external:<system>`.
- **FR-10** [Ф5] The Discord adapter creates tasks and answers gates through the HTTP API as the mapped actor (`dima` or `randy`).

### Work types and roles
- **FR-11** [Ф3] Work types are declarations validated against `work-type.v1` at startup; an invalid declaration stops startup.
- **FR-12** [Ф3] A task pins its work type's name, version and content hash at intake; later declaration changes do not affect it.
- **FR-13** [Ф3] A new work type built only from existing stage kinds needs a declaration file and no Go change.
- **FR-14** [Ф3] A new stage kind needs an adapter implementing the `StageAdapter` interface; an unhandled kind fails the `exhaustive` lint.
- **FR-15** [Ф3] Work types `research.repo`, `research.multi`, `research.web` and `report` run end to end ([work-types.md](work-types.md)).
- **FR-16** [Ф4] Work types `dev.repo` and `adr` run end to end.
- **FR-17** [Ф5] Work types `host.inspect`, `host.change` and `ops.deploy` run end to end.
- **FR-18** [Ф6] Work types `micro` and `dev.multi` run end to end.
- **FR-19** [Ф3] A role manifest from `agent-skills` is validated at load; a task naming an unknown or incompatible role is rejected at intake.
- **FR-20** [Ф3] The effective permission of a stage is the intersection of the work-type stage permission and the role ceiling.
- **FR-21** [Ф3] The agent prompt is assembled in the fixed order of ADR-0001 §8, and its sha256 is stored on the stage run.

### Scheduling
- **FR-22** [Ф3] Order is priority class, then FIFO by `enqueued_at`; aging raises a waiter one class per `aging_s`, never into the top class.
- **FR-23** [Ф3] A global agent-slot limit holds at every instant (property test over random event sequences).
- **FR-24** [Ф4] A per-repo active-task limit holds; an `exclusive` task runs alone among tasks of its repo.
- **FR-25** [Ф4] At most one `integrate` stage run per repo holds the repo integration lease; each side effect carries its fencing token.
- **FR-26** [Ф3] Every queued task and waiting stage run exposes a typed wait-reason list computed from live state at read time (kind, holder, amount, position).
- **FR-27** [Ф3] The scheduler is deterministic: the same snapshot yields the same commands.

### Agent execution and routing
- **FR-28** [Ф3] Agents run only through the official CLIs on subscription credentials: `claude` in Ф3, `codex` in Ф4, `agy` in file mode once its fixture suite passes (Ф4 at the earliest; open question Q5).
- **FR-29** [Ф3] Agent output is obtained by the CLI's native schema flag or the file mode, validated against the stage contract, given one repair turn, then failed `invalid_output`.
- **FR-30** [Ф3] Limit, auth and transient failures are classified only from typed fields of the CLI's terminal event; a missing or unknown terminal shape is `protocol_error`.
- **FR-31** [Ф4] The routing table `(work_type × stage × tier) → ordered candidates` resolves by most specific match; an ambiguous or unknown key fails config load.
- **FR-32** [Ф4] A candidate account is eligible only if its pool snapshot is fresh by `collected_at` and above the pool reserve; a configured pool id missing from the snapshot makes it ineligible and raises a health alert.
- **FR-33** [Ф4] A cooldown is keyed by `(account, pool)` with the source event id; it clears only when the provider reset time passes or a snapshot collected after the cooldown shows headroom.
- **FR-34** [Ф3] The resolved `(cli, model, effort, account)` is stored on the stage run; a resume uses the same values.
- **FR-35** [Ф4] A task pin on cli or model is never overridden; an unavailable pin is a wait reason, not a fallback.
- **FR-36** [Ф3] The CLI session id is stored at first sight; an interrupted stage run resumes that session from its checkpoint.
- **FR-37** [Ф3] The stall watchdog stops a run with no CLI event for `stall_s` and records `failure_class=stalled`; a process that outlives its terminal event by `exit_grace_s` is killed.
- **FR-38** [Ф4] The wall budget counts only the agent's `running` time, never lease waits or faro-run checks, and is set per tier.
- **FR-39** [Ф3] Retries follow the retry-ladder table (ADR-0001 §6); the same failure signature twice in a row opens a gate instead of retrying.

### Resources (hostres)
- **FR-40** [Ф3] A stage run that uses host resources holds a hostres lease, and its whole process tree runs inside the lease slice.
- **FR-41** [Ф3] While hostres is unreachable, no new stage run starts (wait reason `hostres_unavailable`) and running ones continue.
- **FR-42** [Ф2, owner: hostres] Leases queue by class, then FIFO with aging; the wait reason is computed at read time.
- **FR-43** [Ф2, owner: hostres] CPU is shared by `cpu.weight` (idle CPU is burst); the `interactive` class borrows tokens through recorded loans and returns them on release.
- **FR-44** [Ф2, owner: hostres] The GPU is an exclusive lease; an `interactive` waiter goes first; a preemptible holder gets `yield_requested`; no holder is frozen or preempted.
- **FR-45** [Ф2, owner: hostres] A lease has a TTL, a fencing token and accounted usage (`cpu_s`, memory peak); a lease for an external client works with a wait timeout.
- **FR-46** [Ф2, owner: hostres] On a host without cgroups, hostres serves the same API in slots mode.
- **FR-47** [Ф5] A preemptible GPU checks step that gets `yield_requested` stops at its safe point and requeues with its original `enqueued_at`.
- **FR-48** [Ф6, owner: hostres] Admission charges measured p90 usage instead of declared tokens.

### Verification
- **FR-49** [Ф4] Checks are the repo's declared `repo-contract` steps, run by faro inside a lease, never by the agent.
- **FR-50** [Ф4] Per-test results come only from the JUnit XML a step declares; a step without JUnit yields pass or fail by exit code only.
- **FR-51** [Ф4] A `(repo, tree, step)` that went red is not re-run unless the tree changes or an audited operator grant exists; this fact has one table.
- **FR-52** [Ф4] `faro checks allow-rerun --repo --tree --step --why` records the actor and reason as an event and is the only override.
- **FR-53** [Ф4] Before checks or integration re-run after an outside-diff red, faro merges the current `origin/main` into the workspace.
- **FR-54** [Ф4] A red test is in the diff when its JUnit `file` (repo-relative) is a diff path; an unattributable red goes to the agent with the log, and the agent's typed result may answer `red_outside_diff`.
- **FR-55** [Ф4] A goal step whose JUnit reports skipped tests counts as red (`skipped_tests`).
- **FR-56** [Ф4] A step exceeding its declared `timeout_s` ends `overrun`, which opens a gate.
- **FR-57** [Ф4] Review is a read-only agent returning `review.v1`: verdict `pass | fix | escalate` and one answer per `AC-n` with evidence; after 2 `fix` loops a gate opens.
- **FR-58** [Ф3] After a read-only stage, faro checks that the workspace tree and status are unchanged, else the stage fails `permission_violation`.

### Integration and delivery
- **FR-59** [Ф4] Integrate: take the repo lease, merge fresh `origin/main`, run the land steps, `git push --porcelain`, and classify the push from porcelain status lines only.
- **FR-60** [Ф4] A merge conflict aborts the merge, leaves the workspace clean, and routes to `execute` with a typed conflict input.
- **FR-61** [Ф4] An accepted push records the pushed SHA as `landed`; after that the task graph has no edge back to an agent stage for that repo.
- **FR-62** [Ф4] Deploy runs only through the repo-contract entrypoint, only when the repo policy is `auto`, or `on-grant` with a typed task grant.
- **FR-63** [Ф4] After deploy, faro probes health and requires running revision = pushed SHA; otherwise deploy fails and opens a gate.
- **FR-64** [Ф5] Rollback redeploys the previous revision through the repo-contract command, chosen as a gate option.
- **FR-65** [Ф3] The vault lane integrates `second-brain` docs-only (no test suite) and validates note front-matter before push.

### Human in the loop
- **FR-66** [Ф3] A gate has kind, question, options, default option, deadline and timeout policy, and opens only from a typed event.
- **FR-67** [Ф4] An approval gate never resolves to approve by timeout or error.
- **FR-68** [Ф4] Notifications go out only for gates, alerts and opt-in task events; each delivery attempt and its result is an event.
- **FR-69** [Ф5] A manual action (`host.change` apply) is typed: command, host, expected effect, verify probe; `verify` runs the probe after the human confirms.

### Observability
- **FR-70** [Ф3] All state changes append to one event log in the `event.v1` envelope; each transition writes exactly one event.
- **FR-71** [Ф3] The per-task stage timeline is computed from events.
- **FR-72** [Ф3] Cost and tokens are stored per stage run from the terminal event and aggregated per stage and task.
- **FR-73** [Ф4] Saved queries (failure rate per repo and stage, wait time per reason, cost per stage) are served by the API.
- **FR-74** [Ф3] The read API is versioned (`/v1`), schema-pinned, and offers an SSE event stream resumable by event id.

### Operations
- **FR-75** [Ф3] Config with an unknown key or a type error fails load, and the process does not start.
- **FR-76** [Ф4] Pause stops dispatch of new tasks per scope (global, repo, work type) with actor and reason; queued tasks show `paused`.
- **FR-77** [Ф4] Hold checkpoints and stops a task with no restart until release; release resumes the session.
- **FR-78** [Ф4] Drain stops new stage runs and reports the remaining active ones until zero.
- **FR-79** [Ф4] Self-deploy runs drain → backup → swap → migrate → start → resume, keeps the previous binary for rollback, and is recorded as events.
- **FR-80** [Ф3] `/health` reports DB, hostres, usage-snapshot age, runner CLI versions and engine lag.
- **FR-81** [Ф4] Health degradations (stale snapshot, missing pool, hostres down, failed GC, failed notification) raise alerts through notify.
- **FR-82** [Ф3] An online backup runs daily and before each migration; the restore check verifies integrity and the event count.
- **FR-83** [Ф3] GC runs on a schedule inside faro, removes logs, run dirs, temp roots and worktrees of terminal tasks past retention, and records each run as an event.
- **FR-84** [Ф3] Every switch (pause, capacity, lane on/off) stores actor, reason and optional `expires_at`; an expired switch reverts and alerts.
- **FR-85** [Ф5] Open Hermes cards of a repo are imported into typed tasks when the repo moves; a card without front-matter becomes a `draft` marked `needs_rewrite`.
- **FR-86** [Ф5] Every `kanban.db` consumer in ADR-0002 §10 reads faro's API or the frozen archive.

### Remote workers
- **FR-87** [Ф3] A stage run is a serialisable `job.v1`, executed through the `Worker` interface; the local worker is the only one before Ф6.
- **FR-88** [Ф6] `faro worker` runs a job on a remote Linux or macOS machine and streams events back; control stays on the host.
- **FR-89** [Ф6] A worker that misses its heartbeat TTL turns its stage run `lost`, which goes through the retry ladder.

## Non-functional requirements
- **NFR-1** [Ф3] No decision from free text: decision packages (`core`, `routing`, `verify`, `integrate`) do not import `regexp`, and no decision reads a prose field (lint).
- **NFR-2** [Ф3] Contracts have one source, the JSON Schemas in `contracts/`; Go and HQ TypeScript types are generated, and CI fails on stale generated code.
- **NFR-3** [Ф3] The schema is relational with goose migrations; no key-value table; each fact has one writer, listed in the store's owner table.
- **NFR-4** [Ф3] Fail closed: an unknown enum value, config key, CLI event shape or DB state stops that decision with an error and never takes a default.
- **NFR-5** [Ф3] Transitions are idempotent by event id, command id, SHA or boot id; no join or dedupe uses a time window.
- **NFR-6** [Ф3] `core/` imports no IO, clock, network, filesystem, exec or database package (depguard + forbidigo on `time.Now`).
- **NFR-7** [Ф3] The `exhaustive` linter passes; every switch over a state or kind enum is exhaustive.
- **NFR-8** [Ф3] Tests are deterministic: fake clock, fake CLI, fake hostres, fake git remote; real processes only in tests of kernel behaviour, tagged `realproc`.
- **NFR-9** [Ф3] Only the faro daemon writes the DB; a second writer fails to start (exclusive lock).
- **NFR-10** [Ф3] Size budget: ≤ 2,000 lines per package and ≤ 80 lines per function (lint); each new feature's spec-lite names its kill metric and date.
- **NFR-11** [Ф3] Kill -9 of faro at any point never duplicates a side effect after restart (outbox replay test).
- **NFR-12** [Ф3] All timestamps are UTC from the injected clock; every log line has a timestamp and the event or command id.
- **NFR-13** [Ф3] Every file faro writes that another process reads is written via temp file + rename.
- **NFR-14** [Ф3] faro deletes files only inside its own roots (run dirs, temp roots, worktrees it created), never paths read from tool output.
- **NFR-15** [Ф3] Every subprocess and network call has an explicit timeout from config.
- **NFR-16** [Ф3] faro code holds no repo-specific rule; per-repo behaviour (env, temp root, steps, deploy) comes from that repo's contract.
- **NFR-17** [Ф3] One static binary for linux/amd64 and linux/arm64; darwin/arm64 for the worker in Ф6.
- **NFR-18** [Ф4] A replay corpus of recorded CLI event streams and results pins classification decisions; a change may not reduce agreement.

## Non-goals
Multi-tenancy; cloud sandboxes; speculative merge pipelines; a workflow-engine UI or a hand-moved board; free/OpenRouter models for real work; preempt (decision log 5); EASY backfill; weighted-random routing.
