-- Ф3 scheduler snapshot and engine lookups (core/queue Snapshot, ADR-0001 §2). Plain reads inside the engine's write
-- transaction; every decision is pure Go over these rows. Ordering is by writer seq, never by id or time (F-29).
-- sqlc (engine: sqlite). Later-phase queries: db/queries/next/.

-- name: QueuedTasks :many
-- Claim candidates in base order (class, FIFO by enqueue_seq); aging is applied in core/queue from enqueued_at and Snapshot.Now.
SELECT t.id, t.seq, t.priority_class, t.tier, t.enqueued_at, t.enqueue_seq, t.work_type_sha256, t.role, t.current_stage,
       (SELECT r.repo_id FROM task_repos r WHERE r.task_id = t.id AND r.kind = 'primary') AS primary_repo
FROM tasks t
WHERE t.state = 'queued'
ORDER BY t.priority_class, t.enqueue_seq;

-- name: QueuedTaskRepos :many
SELECT r.task_id, r.repo_id, r.kind, r.position
FROM task_repos r JOIN tasks t ON t.id = r.task_id
WHERE t.state = 'queued'
ORDER BY r.task_id, r.position;

-- name: QueuedTaskParents :many
-- Wait reason `dependency`, and the level-triggered `dep_failed` decision (F-10): parents of queued tasks that are not done.
SELECT d.child, d.parent, p.state AS parent_state,
       EXISTS (SELECT 1 FROM gates g WHERE g.task_id = d.child AND g.state = 'open') AS child_has_open_gate
FROM task_deps d JOIN tasks c ON c.id = d.child JOIN tasks p ON p.id = d.parent
WHERE c.state = 'queued' AND p.state <> 'done'
ORDER BY d.child, d.parent;

-- name: ActiveStageRuns :many
-- Agent slots (F-16): core/queue counts the active runs whose kind is an agent kind; admission order uses the task's class and enqueue_seq.
SELECT s.id, s.task_id, s.stage, s.kind, s.attempt, s.state, s.created_seq, s.account_id, s.resolved_cli, s.resolved_model,
       s.resolved_effort, s.hostres_lease_id, s.repo_lease_repo_id, s.resumed_from, t.priority_class, t.enqueued_at, t.enqueue_seq
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state IN ('waiting', 'starting', 'running', 'stopping')
ORDER BY t.priority_class, t.enqueue_seq, s.created_seq;

-- name: RepoLeases :many
SELECT repo_id, holder_stage_run_id, fencing_token FROM repo_leases ORDER BY repo_id;

-- name: AccountActiveRuns :many
SELECT account_id, count(*) AS active
FROM stage_runs
WHERE account_id IS NOT NULL AND state IN ('starting', 'running', 'stopping')
GROUP BY account_id;

-- name: ActiveSwitches :many
SELECT id, kind, scope_kind, scope_value, value_int, actor_kind, actor_id, reason, created_at, expires_at
FROM switches WHERE cleared_event_id IS NULL
ORDER BY kind, scope_kind, scope_value;

-- name: PendingRetryTimers :many
-- Wait reason `retry_backoff`: a stage run waiting for a limit reset or a transient backoff.
SELECT id, stage_run_id, task_id, due_at FROM timers WHERE kind = 'retry_backoff' AND state = 'pending' ORDER BY due_at;

-- name: DueTimers :many
SELECT id, kind, due_at, task_id, stage_run_id, gate_id, switch_id, workspace_id
FROM timers WHERE state = 'pending' AND due_at <= sqlc.arg(now)
ORDER BY due_at, id;

-- name: DispatchableCommands :many
-- F-13: commands of one stage run dispatch serially in seq order; after a crash pending and dispatched rows run again.
SELECT o.seq, o.id, o.kind, o.task_id, o.stage_run_id, o.caused_by_event, o.payload_json, o.state, o.attempts
FROM outbox o
WHERE o.state IN ('pending', 'dispatched')
  AND (o.stage_run_id IS NULL OR NOT EXISTS (
        SELECT 1 FROM outbox p WHERE p.stage_run_id = o.stage_run_id AND p.state IN ('pending', 'dispatched') AND p.seq < o.seq))
ORDER BY o.seq
LIMIT sqlc.arg(max_rows);

-- name: PendingStartJob :one
-- F-13: core emits stop_job for a run whose start_job never dispatched → the engine marks that row cancelled in the same transaction.
SELECT id FROM outbox WHERE stage_run_id = sqlc.arg(stage_run_id) AND kind = 'start_job' AND state = 'pending';

-- name: TaskByIdempotencyKey :one
-- FR-3: intake replay check.
SELECT id, seq, payload_sha256, state
FROM tasks WHERE source_kind = sqlc.arg(source_kind) AND source_id = sqlc.arg(source_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: DependencyPathExists :one
-- FR-4: would linking parent → child create a cycle? (is child an ancestor of parent?)
WITH RECURSIVE ancestors(id) AS (
  SELECT d.parent FROM task_deps d WHERE d.child = sqlc.arg(parent)
  UNION
  SELECT d.parent FROM task_deps d JOIN ancestors a ON d.child = a.id
)
SELECT EXISTS (SELECT 1 FROM ancestors WHERE id = sqlc.arg(child)) OR sqlc.arg(parent) = sqlc.arg(child) AS cycle;

-- name: EventByIdempotencyKey :one
-- Write API replay: the earlier input event for (actor, key).
SELECT id, seq, kind FROM events
WHERE actor_kind = sqlc.arg(actor_kind) AND actor_id = sqlc.arg(actor_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: CommandResultSeen :one
-- NFR-5 / F-13: a result for (command, kind, attempt) is applied once.
SELECT EXISTS (SELECT 1 FROM events WHERE causation_kind = 'command' AND causation_id = sqlc.arg(command_id)
               AND kind = sqlc.arg(kind) AND causation_attempt = sqlc.arg(attempt)) AS seen;
