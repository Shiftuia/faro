-- Queue snapshot (core/queue.Snapshot, ADR-0001 §2). Read by the engine inside its write transaction before
-- calling Schedule; every query is a plain read, the decision is pure Go. sqlc (engine: sqlite).

-- name: QueuedTasks :many
-- Candidates for task.claimed, in base order (class, FIFO); aging is applied in core/queue from enqueued_at.
SELECT t.id, t.priority_class, t.enqueued_at, t.tier, t.exclusive, t.work_type_sha256, t.role,
       t.pin_cli, t.pin_model, t.pin_effort, t.deadline, t.current_stage,
       (SELECT r.repo_id FROM task_repos r WHERE r.task_id = t.id AND r.kind = 'primary') AS primary_repo
FROM tasks t
WHERE t.state = 'queued'
ORDER BY t.priority_class, t.enqueued_at, t.id;

-- name: QueuedTaskRepos :many
SELECT r.task_id, r.repo_id, r.kind, r.position
FROM task_repos r JOIN tasks t ON t.id = r.task_id
WHERE t.state = 'queued'
ORDER BY r.task_id, r.position;

-- name: UnfinishedParents :many
-- Wait reason `dependency`: parents of queued or held tasks that are not done.
SELECT d.child, d.parent, p.state AS parent_state
FROM task_deps d JOIN tasks c ON c.id = d.child JOIN tasks p ON p.id = d.parent
WHERE c.state IN ('queued', 'held') AND p.state <> 'done'
ORDER BY d.child, d.parent;

-- name: SlotHolders :many
-- Global and per-repo agent slots: every running task holds one (ADR-0002 §3).
SELECT t.id, t.exclusive, r.repo_id AS primary_repo
FROM tasks t LEFT JOIN task_repos r ON r.task_id = t.id AND r.kind = 'primary'
WHERE t.state = 'running'
ORDER BY t.id;

-- name: ActiveStageRuns :many
SELECT s.id, s.task_id, s.stage, s.kind, s.attempt, s.state, s.account_id, s.resolved_cli, s.resolved_model, s.resolved_effort,
       s.hostres_lease_state, s.hostres_client_request_id, s.repo_lease_fencing_token, s.resumed_from, s.created_at, s.enqueued_at
FROM stage_runs s
WHERE s.state IN ('waiting', 'starting', 'running', 'stopping')
ORDER BY s.enqueued_at, s.id;

-- name: StoppingRunsOfHeldOrQueued :many
-- Wait reason `previous_run_stopping` (ADR-0002 §3).
SELECT s.task_id, s.id
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state = 'stopping' AND t.state IN ('queued', 'held');

-- name: RepoLeaseHolders :many
SELECT l.repo_id, l.stage_run_id, l.fencing_token, s.task_id
FROM repo_leases l JOIN stage_runs s ON s.id = l.stage_run_id;

-- name: AccountsWithPools :many
SELECT a.id, a.cli, a.max_concurrent, a.enabled, a.auth_state, a.credential_home, ap.pool_id
FROM accounts a JOIN account_pools ap ON ap.account_id = a.id
ORDER BY a.rowid, ap.pool_id;

-- name: AccountActiveRuns :many
SELECT s.account_id, count(*) AS active
FROM stage_runs s
WHERE s.account_id IS NOT NULL AND s.state IN ('starting', 'running', 'stopping')
GROUP BY s.account_id;

-- name: Pools :many
SELECT id, session_min_pct, weekly_min_pct, max_age_s FROM pools ORDER BY id;

-- name: LatestPoolSnapshots :many
-- Newest snapshot row per pool by collected_at (FR-32); a configured pool with no row is `snapshot_missing`.
SELECT sp.pool_id, q.id AS snapshot_id, q.collected_at, sp.session_remaining_pct, sp.weekly_remaining_pct,
       sp.session_resets_at, sp.weekly_resets_at
FROM quota_snapshot_pools sp JOIN quota_snapshots q ON q.id = sp.snapshot_id
WHERE q.collected_at = (SELECT max(q2.collected_at) FROM quota_snapshot_pools sp2 JOIN quota_snapshots q2 ON q2.id = sp2.snapshot_id
                        WHERE sp2.pool_id = sp.pool_id);

-- name: ActiveCooldowns :many
SELECT id, account_id, pool_id, until, source_event_id
FROM cooldowns WHERE cleared_event_id IS NULL;

-- name: ActiveSwitches :many
SELECT id, kind, scope_kind, scope_value, value_int, overlay_json, actor_kind, actor_id, reason, created_at, expires_at
FROM switches WHERE cleared_event_id IS NULL
ORDER BY created_at, id;

-- name: RedTree :one
-- FR-51: is (repo, tree, step) red without an unconsumed rerun grant recorded after that red?
SELECT EXISTS (
  SELECT 1 FROM checks c JOIN stage_runs s ON s.id = c.stage_run_id
  WHERE c.repo_id = sqlc.arg(repo_id) AND c.tree_sha = sqlc.arg(tree_sha) AND c.step = sqlc.arg(step) AND c.status = 'red'
    AND NOT EXISTS (SELECT 1 FROM rerun_grants g
                    WHERE g.repo_id = c.repo_id AND g.tree_sha = c.tree_sha AND g.step = c.step
                      AND g.consumed_by IS NULL AND g.event_id > s.id)
) AS red;

-- name: DueTimers :many
SELECT id, kind, due_at, task_id, stage_run_id, gate_id, switch_id
FROM timers WHERE state = 'pending' AND due_at <= sqlc.arg(now)
ORDER BY due_at, id;

-- name: OpenOutbox :many
-- dispatch: pending and dispatched commands; after a crash both are dispatched again (ADR-0001 §3).
SELECT id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, attempts
FROM outbox WHERE state IN ('pending', 'dispatched')
ORDER BY created_at, id
LIMIT sqlc.arg(max_rows);

-- name: TaskByIdempotencyKey :one
-- FR-3: intake replay check.
SELECT id, payload_sha256, state
FROM tasks WHERE source_kind = sqlc.arg(source_kind) AND source_id = sqlc.arg(source_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: DependencyPathExists :one
-- FR-4: would linking parent → child create a cycle? (is child an ancestor of parent?)
WITH RECURSIVE ancestors(id) AS (
  SELECT d.parent FROM task_deps d WHERE d.child = sqlc.arg(parent)
  UNION
  SELECT d.parent FROM task_deps d JOIN ancestors a ON d.child = a.id
)
SELECT EXISTS (SELECT 1 FROM ancestors WHERE id = sqlc.arg(child)) OR sqlc.arg(parent) = sqlc.arg(child) AS cycle;
