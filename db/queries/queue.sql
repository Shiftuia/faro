-- Engine: scheduler snapshot (core/queue, ADR-0001 §2), dispatch, and the write queries the recovery fixes depend on.
-- Every decision is pure Go over these rows; ordering is by writer seq, never by id or time (F-29). Other write
-- queries are added by the implementation step that first needs them (phase-3-slice.md). sqlc (engine: sqlite).

-- name: QueuedTasks :many
-- Claim candidates in base order; aging is applied in core/queue from enqueued_at and Snapshot.Now.
SELECT id, seq, priority_class, tier, enqueued_at, enqueue_seq, work_type_sha256, role, current_stage, primary_repo
FROM tasks WHERE state = 'queued'
ORDER BY priority_class, enqueue_seq;

-- name: ActiveStageRuns :many
-- Agent slots, account concurrency, repo leases, retry backoff (G-5): everything Schedule needs about active runs.
SELECT s.id, s.task_id, s.stage, s.kind, s.attempt, s.state, s.created_seq, s.created_at, s.retry_after, s.account_id,
       s.repo_lease_repo_id, t.priority_class, t.enqueued_at, t.enqueue_seq
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state IN ('waiting', 'starting', 'running', 'stopping') -- enum: common.v1.json#/$defs/active_stage_run_state
ORDER BY t.priority_class, t.enqueue_seq, s.created_seq;

-- name: SwitchRows :many
-- Active switches (expiry → a switch.set decision) and the pause history since the oldest waiter (paused share, G-14).
SELECT s.id, s.kind, s.value_int, s.created_at, s.expires_at, s.superseded_at FROM switches s JOIN events e ON e.id = s.set_event_id
WHERE s.superseded_at IS NULL OR (s.kind = 'pause' AND s.value_int = 1 AND s.superseded_at > sqlc.arg(since))
ORDER BY e.seq;

-- name: OpenGateDeadlines :many
-- Gates whose default may apply by itself; at the deadline Schedule proposes gate.answered (actor system), in the
-- writer seq order of the events that opened them.
SELECT g.id, g.task_id, g.default_option, g.deadline FROM gates g JOIN events e ON e.id = g.opened_event_id
WHERE g.state = 'open' AND g.deadline IS NOT NULL
ORDER BY e.seq;

-- name: NextDeadline :one
-- The writer's next wake-up besides commits: the earliest deadline on any owner (no timer rows).
SELECT min(d) AS next_at FROM (
  SELECT min(deadline) AS d FROM gates WHERE state = 'open' AND deadline IS NOT NULL
  UNION ALL SELECT min(expires_at) FROM switches WHERE superseded_at IS NULL AND expires_at IS NOT NULL
  UNION ALL SELECT min(retry_after) FROM stage_runs WHERE state = 'waiting' AND retry_after IS NOT NULL
  UNION ALL SELECT min(not_before) FROM outbox WHERE state = 'pending' AND not_before IS NOT NULL
);

-- name: DispatchableCommands :many
-- Serial per stage run in seq order, except stop_job, which never waits behind its run's start_job (X-2); a
-- start_job is never (re)dispatched once its run has a stop_job. run_started_at tells Recover to skip
-- stage_run.started for a run that already has it (G-1).
SELECT o.seq, o.id, o.kind, o.task_id, o.stage_run_id, o.payload_json, o.state, o.attempts, s.started_at AS run_started_at
FROM outbox o LEFT JOIN stage_runs s ON s.id = o.stage_run_id
WHERE o.state IN ('pending', 'dispatched') -- enum: local
  AND (o.not_before IS NULL OR o.not_before <= sqlc.arg(now))
  AND (o.stage_run_id IS NULL OR o.kind = 'stop_job' OR NOT EXISTS (
        SELECT 1 FROM outbox p WHERE p.stage_run_id = o.stage_run_id AND p.state IN ('pending', 'dispatched') AND p.seq < o.seq)) -- enum: local
  AND NOT (o.kind = 'start_job' AND EXISTS (SELECT 1 FROM outbox x WHERE x.stage_run_id = o.stage_run_id AND x.kind = 'stop_job'))
ORDER BY o.seq
LIMIT sqlc.arg(max_rows);

-- name: ClaimCommandAttempt :execrows
-- X-1: every attempt is claimed through the writer before any IO.
UPDATE outbox SET state = 'dispatched', attempts = attempts + 1, dispatched_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND state IN ('pending', 'dispatched') AND attempts = sqlc.arg(seen_attempts); -- enum: local

-- name: CloseRunCommands :execrows
-- G-1: in the transaction of stage_run.ended every open row of the run closes, so no stop_job outlives its run.
UPDATE outbox
SET state = CASE WHEN id = sqlc.arg(reporting_command_id) THEN 'done' ELSE 'cancelled' END,
    cancelled_by_event = CASE WHEN id = sqlc.arg(reporting_command_id) THEN NULL ELSE sqlc.arg(event_id) END,
    result_event_id = CASE WHEN id = sqlc.arg(reporting_command_id) THEN sqlc.arg(event_id) ELSE NULL END,
    done_at = sqlc.arg(now)
WHERE stage_run_id = sqlc.arg(stage_run_id) AND state IN ('pending', 'dispatched'); -- enum: local

-- name: OpenMaintenance :many
-- core/ops keeps exactly one open run_maintenance per kind (config.applied emits a missing one).
SELECT id, json_extract(payload_json, '$.kind') AS kind, not_before FROM outbox
WHERE kind = 'run_maintenance' AND state IN ('pending', 'dispatched') ORDER BY seq; -- enum: local

-- name: SettleLease :execrows
-- G-10: a lease projection replaces the stored one only with a higher rev, in any run state.
UPDATE stage_runs SET lease_json = sqlc.arg(lease_json), lease_rev = sqlc.arg(rev)
WHERE id = sqlc.arg(id) AND hostres_lease_id = sqlc.arg(lease_id) AND (lease_rev IS NULL OR lease_rev < sqlc.arg(rev));

-- name: OpenLeases :many
-- G-10: the leases watcher long-polls every recorded lease until its stored view is terminal, across restarts.
SELECT id, state, hostres_session_id, hostres_lease_id, lease_rev FROM stage_runs
WHERE hostres_lease_id IS NOT NULL
  AND (lease_json IS NULL OR json_extract(lease_json, '$.state') IN ('queued', 'granted', 'draining', 'unknown')) -- enum: local
ORDER BY created_seq;

-- name: HostresCursor :one
SELECT instance_id, seq FROM hostres_cursor WHERE host_id = sqlc.arg(host_id);

-- name: AdvanceHostresCursor :exec
-- G-13: committed with each import, and for info events alone; a lower seq is accepted only after a reset.
INSERT INTO hostres_cursor (host_id, instance_id, seq, updated_at) VALUES (sqlc.arg(host_id), sqlc.arg(instance_id), sqlc.arg(seq), sqlc.arg(now))
ON CONFLICT (host_id) DO UPDATE SET instance_id = excluded.instance_id, seq = excluded.seq, updated_at = excluded.updated_at;

-- name: ResetHostresCursor :exec
-- G-13: 410 cursor_unknown (hostres DB restored): re-read from since=0; the idempotency key drops what was imported.
DELETE FROM hostres_cursor WHERE host_id = sqlc.arg(host_id);

-- name: TaskByIdempotencyKey :one
-- FR-3, X-13: intake replay compares the hash of the original submission.
SELECT id, seq, submit_sha256, state FROM tasks
WHERE source_kind = sqlc.arg(source_kind) AND source_id = sqlc.arg(source_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: EventByIdempotencyKey :one
SELECT id, seq, kind FROM events
WHERE actor_kind = sqlc.arg(actor_kind) AND actor_id = sqlc.arg(actor_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: CommandResultSeen :one
SELECT EXISTS (SELECT 1 FROM events WHERE causation_kind = 'command' AND causation_id = sqlc.arg(command_id)
               AND kind = sqlc.arg(kind) AND causation_attempt = sqlc.arg(attempt)) AS seen;
