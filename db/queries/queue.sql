-- Engine: scheduler snapshot (core/queue), dispatch, and the write queries the recovery fixes depend on.
-- Every decision is pure Go over these rows; ordering is by writer seq, never by id or time. Other write
-- queries are added by the implementation step that first needs them. sqlc (engine: sqlite).

-- name: QueuedTasks :many
-- Claim candidates in base order; aging is applied in core/queue from enqueued_at and Snapshot.Now.
SELECT id, seq, priority_class, tier, enqueued_at, enqueue_seq, work_type_sha256, role, current_stage, primary_repo
FROM tasks WHERE state = 'queued'
ORDER BY priority_class, enqueue_seq;

-- name: ActiveStageRuns :many
-- Agent slots, account concurrency, repo leases, retry backoff and broker waits: everything Evaluate needs about
-- active runs.
SELECT s.id, s.task_id, s.stage, s.kind, s.attempt, s.state, s.created_seq, s.created_at, s.retry_after, s.account_id,
       s.repo_lease_repo_id, s.broker_pending, t.priority_class, t.enqueued_at, t.enqueue_seq
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state IN ('waiting', 'starting', 'running', 'stopping') -- enum: common.v1.json#/$defs/active_stage_run_state
ORDER BY t.priority_class, t.enqueue_seq, s.created_seq;

-- name: SwitchRows :many
-- Active switches (expiry -> a switch.set decision naming set_seq) and the pause history since the oldest waiter
-- (paused share).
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
-- first runs Schedule to a fixed point with Snapshot.Now = now, then calls this with the same now. A passed
-- deadline whose work still waits (a retry behind a busy account) is level-triggered by the next commit, never a
-- wake-up; retry_after is never rewritten, so the wait split still attributes the backoff to it.
SELECT min(d) AS next_at FROM (
  SELECT min(g.deadline) AS d FROM gates g WHERE g.state = 'open' AND g.deadline > CAST(sqlc.arg(now) AS TEXT)
  UNION ALL SELECT min(sw.expires_at) FROM switches sw WHERE sw.superseded_at IS NULL AND sw.expires_at > CAST(sqlc.arg(now) AS TEXT)
  UNION ALL SELECT min(sr.retry_after) FROM stage_runs sr WHERE sr.state = 'waiting' AND sr.retry_after > CAST(sqlc.arg(now) AS TEXT)
  UNION ALL SELECT min(o.not_before) FROM outbox o WHERE o.state = 'pending' AND o.not_before > CAST(sqlc.arg(now) AS TEXT)
);

-- name: DispatchableCommands :many
-- Serial per stage run in seq order, except stop_job, which never waits behind its run's start_job; a
-- start_job is never (re)dispatched once its run has a stop_job. Pending-only selection prevents live dispatched
-- rows from starving LIMIT. run_started_at tells Recover to skip stage_run.started for a
-- run that already has it. The remaining envelope columns complete the command.v1 record handed to the adapter.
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
-- every attempt is claimed through the writer before any IO. Pending-only claim prevents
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
-- startup recovery requeues interrupted dispatched rows before dispatch starts, preserving attempts.
UPDATE outbox SET state = 'pending' WHERE state = 'dispatched';

-- name: CloseRunCommands :execrows
-- in the transaction of stage_run.ended every open row of the run closes, so no stop_job outlives its run.
UPDATE outbox
SET state = CASE WHEN id = sqlc.arg(reporting_command_id) THEN 'done' ELSE 'cancelled' END,
    cancelled_by_event = CASE WHEN id = sqlc.arg(reporting_command_id) THEN NULL ELSE sqlc.arg(event_id) END,
    result_event_id = CASE WHEN id = sqlc.arg(reporting_command_id) THEN sqlc.arg(event_id) ELSE NULL END,
    done_at = CAST(sqlc.arg(now) AS TEXT)
WHERE stage_run_id = sqlc.arg(stage_run_id) AND state IN ('pending', 'dispatched'); -- enum: local

-- name: OpenMaintenance :many
-- core/ops keeps exactly one open scheduled run_maintenance per kind.
SELECT id, CAST(json_extract(payload_json, '$.kind') AS TEXT) AS kind, not_before FROM outbox
WHERE kind = 'run_maintenance' AND json_extract(payload_json, '$.trigger') = 'schedule'
  AND state IN ('pending', 'dispatched') ORDER BY seq; -- enum: local

-- name: UpdateStageRunCapacity :execrows
-- aggregate-driven persistence of core/task.Apply's accepted capacity observation (works before
-- stage_run.started and preserves settled observations on terminal runs via single-owner core/task state).
UPDATE stage_runs
SET broker_ref = sqlc.arg(broker_ref),
    broker_status = sqlc.arg(broker_status),
    broker_reason = sqlc.arg(broker_reason),
    broker_generation = sqlc.arg(broker_generation),
    broker_version = sqlc.arg(broker_version),
    broker_settled = sqlc.arg(broker_settled),
    broker_usage = sqlc.arg(broker_usage),
    broker_waited_ms = sqlc.arg(broker_waited_ms),
    broker_pending = 0
WHERE id = sqlc.arg(id);

-- name: OpenBrokerRuns :many
-- every run whose broker reference may still change. Matches the stage_runs_open_broker partial index predicate.
SELECT id FROM stage_runs
WHERE broker_ref IS NOT NULL AND broker_settled = 0
ORDER BY created_seq;

-- name: RetainedBrokerRuns :many
-- every run's id and raw reference recorded in this history generation, open or settled: unlike
-- OpenBrokerRuns, a settled lease stays visible so a late-arriving event can still resolve its
-- ownership, independent of the open-run watcher and the session release scan. A single-table
-- reference read: ownership never needs the task, outbox or event state a full broker.Run joins.
SELECT id, broker_ref FROM stage_runs
WHERE broker_ref IS NOT NULL AND broker_generation = sqlc.arg(generation)
ORDER BY created_seq;

-- name: BrokerCursor :one
SELECT instance_id, seq, history_gen FROM broker_cursor WHERE host_id = sqlc.arg(host_id);

-- name: InitBrokerCursor :exec
-- initial cursor row creation before fenced advances.
INSERT INTO broker_cursor (host_id, instance_id, seq, history_gen, rescan_needed, updated_at)
VALUES (sqlc.arg(host_id), sqlc.arg(instance_id), sqlc.arg(seq), 0, 0, CAST(sqlc.arg(now) AS TEXT));

-- name: AdvanceBrokerCursor :execrows
-- generation-, rescan-, instance-, and monotonic-seq-fenced update; 0 rows stops stale subscribers.
UPDATE broker_cursor
SET seq = sqlc.arg(seq), updated_at = CAST(sqlc.arg(now) AS TEXT)
WHERE host_id = sqlc.arg(host_id)
  AND history_gen = sqlc.arg(history_gen)
  AND rescan_needed = 0
  AND instance_id = sqlc.arg(instance_id)
  AND seq < sqlc.arg(seq);

-- name: ResetBrokerHistory :execrows
-- generation-fenced start of the next history. The engine settles the old history's reservations in the same
-- transaction and clears rescan_needed there too.
UPDATE broker_cursor
SET instance_id = sqlc.arg(instance_id),
    seq = 0,
    history_gen = history_gen + 1,
    rescan_needed = 1,
    updated_at = CAST(sqlc.arg(now) AS TEXT)
WHERE host_id = sqlc.arg(host_id)
  AND history_gen = sqlc.arg(expected_gen);

-- name: MarkBrokerRescanComplete :execrows
-- clear rescan_needed only for the matching history generation; it never survives a reset transaction.
UPDATE broker_cursor
SET rescan_needed = 0, updated_at = CAST(sqlc.arg(now) AS TEXT)
WHERE host_id = sqlc.arg(host_id)
  AND history_gen = sqlc.arg(history_gen);

-- name: TaskByIdempotencyKey :one
-- intake replay compares the hash of the original submission.
SELECT id, seq, submit_sha256, state FROM tasks
WHERE source_kind = sqlc.arg(source_kind) AND source_id = sqlc.arg(source_id) AND idempotency_key = sqlc.arg(idempotency_key);

-- name: EventByIdempotencyKey :one
-- unified actor+key lookup across all 4 write endpoints, joining any derived event.rejected.
SELECT e.id, e.seq, e.kind, e.task_id, e.payload_json, r.payload_json AS rejected_payload_json
FROM events e
LEFT JOIN events r
  ON r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected'
WHERE e.actor_kind = sqlc.arg(actor_kind)
  AND e.actor_id = sqlc.arg(actor_id)
  AND e.idempotency_key = sqlc.arg(idempotency_key);

-- name: CommandResult :one
-- the recorded result of one kind of a command attempt, if any, and whether it was rejected: a rejected one proves no
-- transition.
SELECT EXISTS (SELECT 1 FROM events r
               WHERE r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected') AS rejected
FROM events e
WHERE e.causation_kind = 'command' AND e.causation_id = sqlc.arg(command_id)
  AND e.kind = sqlc.arg(kind) AND e.causation_attempt = sqlc.arg(attempt);

-- name: DueNotifications :many
-- The due send_notification rows in seq order; rows are read in full before
-- any claim, so no read holds a connection the writer needs.
SELECT seq, id, task_id, attempts, payload_json FROM outbox
WHERE kind = 'send_notification' AND state = 'pending'
  AND (not_before IS NULL OR not_before <= CAST(sqlc.arg(now) AS TEXT))
ORDER BY seq;

-- name: LastSentNotificationAt :many
-- The last done send of each template: the rate limit's basis (gate_opened is
-- exempt in Go).
SELECT CAST(json_extract(o.payload_json, '$.template') AS TEXT) AS template, CAST(max(e.ts) AS TEXT) AS at
FROM outbox o JOIN events e ON e.id = o.result_event_id
WHERE o.kind = 'send_notification' AND o.state = 'done'
GROUP BY json_extract(o.payload_json, '$.template');
