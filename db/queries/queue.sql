-- Engine: scheduler snapshot (core/queue, ADR-0001 sec. 2), dispatch, and the write queries the recovery fixes depend on.
-- Every decision is pure Go over these rows; ordering is by writer seq, never by id or time (F-29). Other write
-- queries are added by the implementation step that first needs them (docs/ARCHITECTURE.md sec. 8). sqlc (engine: sqlite).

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
-- Active switches (expiry -> a switch.set decision naming set_seq, V-7) and the pause history since the oldest waiter
-- (paused share, G-14).
SELECT s.id, s.kind, s.value_int, s.created_at, s.expires_at, s.superseded_at, e.seq AS set_seq FROM switches s JOIN events e ON e.id = s.set_event_id
WHERE s.superseded_at IS NULL OR (s.kind = 'pause' AND s.value_int = 1 AND s.superseded_at > CAST(sqlc.arg(since) AS TEXT))
ORDER BY e.seq;

-- name: OpenGateDeadlines :many
-- Gates whose default may apply by itself; at the deadline Schedule proposes gate.answered (actor system), in the
-- writer seq order of the events that opened them.
SELECT g.id, g.task_id, g.kind, g.default_option, g.deadline, e.seq AS opened_seq FROM gates g JOIN events e ON e.id = g.opened_event_id
WHERE g.state = 'open' AND g.deadline IS NOT NULL
ORDER BY e.seq;

-- name: NextDeadline :one
-- The writer's next wake-up besides commits: the earliest **future** deadline on any owner (no timer rows). The engine
-- first runs Schedule to a fixed point with Snapshot.Now = now, then calls this with the same now (V-6). A passed
-- deadline whose work still waits (a retry behind a busy account) is level-triggered by the next commit, never a
-- wake-up; retry_after is never rewritten, so the wait split still attributes the backoff to it.
SELECT min(d) AS next_at FROM (
  SELECT min(g.deadline) AS d FROM gates g WHERE g.state = 'open' AND g.deadline > CAST(sqlc.arg(now) AS TEXT)
  UNION ALL SELECT min(sw.expires_at) FROM switches sw WHERE sw.superseded_at IS NULL AND sw.expires_at > CAST(sqlc.arg(now) AS TEXT)
  UNION ALL SELECT min(sr.retry_after) FROM stage_runs sr WHERE sr.state = 'waiting' AND sr.retry_after > CAST(sqlc.arg(now) AS TEXT)
  UNION ALL SELECT min(o.not_before) FROM outbox o WHERE o.state = 'pending' AND o.not_before > CAST(sqlc.arg(now) AS TEXT)
);

-- name: DispatchableCommands :many
-- Serial per stage run in seq order, except stop_job, which never waits behind its run's start_job (X-2); a
-- start_job is never (re)dispatched once its run has a stop_job. Pending-only selection prevents live dispatched
-- rows from starving LIMIT (ADR-0006 H-5, SQL-6). run_started_at tells Recover to skip stage_run.started for a
-- run that already has it (G-1). The remaining envelope columns complete the command.v1 record handed to the adapter.
SELECT o.seq, o.id, o.kind, o.task_id, o.stage_run_id, o.payload_json, o.state, o.attempts, s.started_at AS run_started_at,
       o.created_at, o.not_before, o.caused_by_event
FROM outbox o LEFT JOIN stage_runs s ON s.id = o.stage_run_id
WHERE o.state = 'pending'
  AND (o.not_before IS NULL OR o.not_before <= CAST(sqlc.arg(now) AS TEXT))
  AND (o.stage_run_id IS NULL OR o.kind = 'stop_job' OR NOT EXISTS (
        SELECT 1 FROM outbox p WHERE p.stage_run_id = o.stage_run_id AND p.state IN ('pending', 'dispatched') AND p.seq < o.seq)) -- enum: local
  AND NOT (o.kind = 'start_job' AND EXISTS (SELECT 1 FROM outbox x WHERE x.stage_run_id = o.stage_run_id AND x.kind = 'stop_job'))
ORDER BY o.seq
LIMIT sqlc.arg(max_rows);

-- name: ClaimCommandAttempt :execrows
-- X-1: every attempt is claimed through the writer before any IO. ADR-0006 H-5, SQL-6: pending-only claim prevents
-- re-claiming live dispatched commands. V-10: a start_job claim re-checks, in the same statement, that its run is
-- still starting or running and has no stop_job, so a selection made before a cancel committed claims 0 rows.
-- The same statement re-checks not_before, so a clock rollback after selection cannot claim a command early.
UPDATE outbox SET state = 'dispatched', attempts = outbox.attempts + 1, dispatched_at = CAST(sqlc.arg(now) AS TEXT)
WHERE outbox.id = sqlc.arg(id) AND outbox.state = 'pending' AND outbox.attempts = sqlc.arg(seen_attempts)
  AND (outbox.not_before IS NULL OR outbox.not_before <= CAST(sqlc.arg(now) AS TEXT))
  AND (outbox.kind <> 'start_job' OR (
        EXISTS (SELECT 1 FROM stage_runs s WHERE s.id = outbox.stage_run_id AND s.state IN ('starting', 'running')) -- enum: local
    AND NOT EXISTS (SELECT 1 FROM outbox x WHERE x.stage_run_id = outbox.stage_run_id AND x.kind = 'stop_job')));

-- name: RequeueDispatchedCommands :exec
-- ADR-0006 H-5, SQL-6: startup recovery requeues interrupted dispatched rows before dispatch starts, preserving attempts.
UPDATE outbox SET state = 'pending' WHERE state = 'dispatched';

-- name: CloseRunCommands :execrows
-- G-1: in the transaction of stage_run.ended every open row of the run closes, so no stop_job outlives its run.
UPDATE outbox
SET state = CASE WHEN id = sqlc.arg(reporting_command_id) THEN 'done' ELSE 'cancelled' END,
    cancelled_by_event = CASE WHEN id = sqlc.arg(reporting_command_id) THEN NULL ELSE sqlc.arg(event_id) END,
    result_event_id = CASE WHEN id = sqlc.arg(reporting_command_id) THEN sqlc.arg(event_id) ELSE NULL END,
    done_at = CAST(sqlc.arg(now) AS TEXT)
WHERE stage_run_id = sqlc.arg(stage_run_id) AND state IN ('pending', 'dispatched'); -- enum: local

-- name: OpenMaintenance :many
-- core/ops keeps exactly one open scheduled run_maintenance per kind (ADR-0006 H-6, SQL-10).
SELECT id, CAST(json_extract(payload_json, '$.kind') AS TEXT) AS kind, not_before FROM outbox
WHERE kind = 'run_maintenance' AND json_extract(payload_json, '$.trigger') = 'schedule'
  AND state IN ('pending', 'dispatched') ORDER BY seq; -- enum: local

-- name: UpdateStageRunLease :execrows
-- ADR-0006 sec. 1.3, SQL-4: aggregate-driven persistence of core/task.Apply's accepted lease projection (works before
-- stage_run.started and preserves terminal views on terminal runs via single-owner core/task state).
UPDATE stage_runs
SET hostres_lease_id = sqlc.arg(hostres_lease_id),
    hostres_session_id = sqlc.arg(hostres_session_id),
    lease_json = sqlc.arg(lease_json),
    lease_gen = sqlc.arg(lease_gen),
    lease_rev = sqlc.arg(lease_rev)
WHERE id = sqlc.arg(id);

-- name: OpenLeases :many
-- G-10, SQL-1, SQL-5: long-poll every recorded lease until its stored view is terminal or lost to a history reset
-- ('unknown' excluded). Matches stage_runs_open_lease partial index predicate.
SELECT id, state, hostres_session_id, hostres_lease_id, lease_gen, lease_rev FROM stage_runs
WHERE hostres_lease_id IS NOT NULL
  AND (lease_json IS NULL OR json_extract(lease_json, '$.state') IN ('queued', 'granted', 'draining')) -- enum: local
ORDER BY created_seq;

-- name: HostresCursor :one
SELECT instance_id, seq, history_gen FROM hostres_cursor WHERE host_id = sqlc.arg(host_id);

-- name: InitHostresCursor :exec
-- ADR-0006 SQL-2: initial cursor row creation before fenced advances.
INSERT INTO hostres_cursor (host_id, instance_id, seq, history_gen, rescan_needed, updated_at)
VALUES (sqlc.arg(host_id), sqlc.arg(instance_id), sqlc.arg(seq), 0, 0, CAST(sqlc.arg(now) AS TEXT));

-- name: AdvanceHostresCursor :execrows
-- G-13, ADR-0006 SQL-2: generation-, rescan-, instance-, and monotonic-seq-fenced update; 0 rows stops stale subscribers.
UPDATE hostres_cursor
SET seq = sqlc.arg(seq), updated_at = CAST(sqlc.arg(now) AS TEXT)
WHERE host_id = sqlc.arg(host_id)
  AND history_gen = sqlc.arg(history_gen)
  AND rescan_needed = 0
  AND instance_id = sqlc.arg(instance_id)
  AND seq < sqlc.arg(seq);

-- name: ResetHostresHistory :execrows
-- G-13, V-5, SQL-3: generation-fenced start of the next history. The engine loses the old history's leases in the same
-- transaction and clears rescan_needed there too (D-132).
UPDATE hostres_cursor
SET instance_id = sqlc.arg(instance_id),
    seq = 0,
    history_gen = history_gen + 1,
    rescan_needed = 1,
    updated_at = CAST(sqlc.arg(now) AS TEXT)
WHERE host_id = sqlc.arg(host_id)
  AND history_gen = sqlc.arg(expected_gen);

-- name: MarkHostresRescanComplete :execrows
-- SQL-3: clear rescan_needed only for the matching history generation; it never survives a reset transaction (D-132).
UPDATE hostres_cursor
SET rescan_needed = 0, updated_at = CAST(sqlc.arg(now) AS TEXT)
WHERE host_id = sqlc.arg(host_id)
  AND history_gen = sqlc.arg(history_gen);

-- name: TaskByIdempotencyKey :one
-- FR-3, X-13: intake replay compares the hash of the original submission.
SELECT id, seq, submit_sha256, state FROM tasks
WHERE source_kind = sqlc.arg(source_kind) AND source_id = sqlc.arg(source_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: EventByIdempotencyKey :one
-- ADR-0006 H-7, SQL-9: unified actor+key lookup across all 4 write endpoints, joining any derived event.rejected.
SELECT e.id, e.seq, e.kind, e.task_id, e.payload_json, r.payload_json AS rejected_payload_json
FROM events e
LEFT JOIN events r
  ON r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected'
WHERE e.actor_kind = sqlc.arg(actor_kind)
  AND e.actor_id = sqlc.arg(actor_id)
  AND e.idempotency_key = sqlc.arg(idempotency_key);

-- name: CommandResultSeen :one
SELECT EXISTS (SELECT 1 FROM events WHERE causation_kind = 'command' AND causation_id = sqlc.arg(command_id)
               AND kind = sqlc.arg(kind) AND causation_attempt = sqlc.arg(attempt)) AS seen;
