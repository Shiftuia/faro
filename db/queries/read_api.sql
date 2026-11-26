-- /v1 read API (contracts/api-read.v1.json) and the observability read model (ADR-0001 §14). Read connections only;
-- the API never writes. Keyset paging on writer seq; no OFFSET. sqlc (engine: sqlite).

-- name: ListTasks :many
SELECT t.id, t.seq, t.title, w.name AS work_type, t.state, t.priority_class, t.tier, t.current_stage, t.outcome_code,
       t.enqueued_at, t.updated_at,
       (SELECT r.repo_id FROM task_repos r WHERE r.task_id = t.id AND r.kind = 'primary') AS primary_repo,
       (SELECT g.kind FROM gates g WHERE g.task_id = t.id AND g.state = 'open') AS open_gate_kind
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE (sqlc.narg(state) IS NULL OR t.state = sqlc.narg(state))
  AND (sqlc.narg(work_type) IS NULL OR w.name = sqlc.narg(work_type))
  AND (sqlc.narg(repo) IS NULL OR EXISTS (SELECT 1 FROM task_repos r WHERE r.task_id = t.id AND r.repo_id = sqlc.narg(repo)))
  AND (sqlc.narg(closed_after) IS NULL OR t.closed_at > sqlc.narg(closed_after))
  AND (sqlc.narg(before_seq) IS NULL OR t.seq < sqlc.narg(before_seq))
ORDER BY t.seq DESC
LIMIT sqlc.arg(max_rows);

-- name: GetTask :one
SELECT t.*, w.name AS work_type_name, w.version AS work_type_version
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE t.id = sqlc.arg(id);

-- name: TaskRepos :many
SELECT repo_id, kind, position FROM task_repos WHERE task_id = sqlc.arg(task_id) ORDER BY position;

-- name: TaskParents :many
SELECT d.parent AS task_id, p.state FROM task_deps d JOIN tasks p ON p.id = d.parent WHERE d.child = sqlc.arg(task_id) ORDER BY p.seq;

-- name: TaskChildren :many
SELECT d.child AS task_id, c.state FROM task_deps d JOIN tasks c ON c.id = d.child WHERE d.parent = sqlc.arg(task_id) ORDER BY c.seq;

-- name: TaskStageRuns :many
SELECT * FROM stage_runs WHERE task_id = sqlc.arg(task_id) ORDER BY created_seq;

-- name: TaskInvocations :many
SELECT i.* FROM invocations i JOIN stage_runs s ON s.id = i.stage_run_id
WHERE s.task_id = sqlc.arg(task_id) ORDER BY s.created_seq, i.n;

-- name: GetStageRun :one
SELECT * FROM stage_runs WHERE id = sqlc.arg(id);

-- name: StageRunInvocations :many
SELECT * FROM invocations WHERE stage_run_id = sqlc.arg(stage_run_id) ORDER BY n;

-- name: TaskGates :many
SELECT g.* FROM gates g JOIN events e ON e.id = g.opened_event_id WHERE g.task_id = sqlc.arg(task_id) ORDER BY e.seq;

-- name: TaskComments :many
SELECT c.* FROM task_comments c JOIN events e ON e.id = c.event_id WHERE c.task_id = sqlc.arg(task_id) ORDER BY e.seq;

-- name: TaskArtifacts :many
SELECT a.* FROM artifacts a JOIN events e ON e.id = a.event_id WHERE a.task_id = sqlc.arg(task_id) ORDER BY e.seq, a.path;

-- name: TaskTimelineEvents :many
-- FR-71: the per-task stage timeline (run time vs wait time per stage run) is computed from these events only.
SELECT seq, ts, kind, stage_run_id, payload_json FROM events
WHERE task_id = sqlc.arg(task_id)
  AND kind IN ('task.state_changed', 'task.claimed', 'stage_run.created', 'stage_run.admitted', 'stage_run.started',
               'stage_run.stop_requested', 'stage_run.succeeded', 'stage_run.failed', 'stage_run.stopped', 'gate.opened', 'gate.resolved')
ORDER BY seq;

-- name: TaskTotals :one
-- X-19: invocations are the only usage source; run and task totals are sums over them.
SELECT (SELECT coalesce(sum(s.running_s), 0) FROM stage_runs s WHERE s.task_id = sqlc.arg(task_id)) AS running_s,
       coalesce(sum(i.input_tokens), 0) AS input_tokens, coalesce(sum(i.output_tokens), 0) AS output_tokens,
       coalesce(sum(i.cache_read_tokens), 0) AS cache_read_tokens, coalesce(sum(i.cache_write_tokens), 0) AS cache_write_tokens,
       coalesce(sum(i.reasoning_tokens), 0) AS reasoning_tokens, sum(i.cost_usd) AS cost_usd,
       coalesce(max(i.usage_partial), 0) AS any_partial, count(i.n) AS invocations,
       count(i.n) - count(i.cost_usd) AS cost_unknown_invocations
FROM invocations i JOIN stage_runs s ON s.id = i.stage_run_id
WHERE s.task_id = sqlc.arg(task_id);

-- name: StageRunUsage :many
-- X-19: per-run usage for the stage-run read model, summed from invocations.
SELECT i.stage_run_id, coalesce(sum(i.input_tokens), 0) AS input_tokens, coalesce(sum(i.output_tokens), 0) AS output_tokens,
       coalesce(sum(i.cache_read_tokens), 0) AS cache_read_tokens, coalesce(sum(i.cache_write_tokens), 0) AS cache_write_tokens,
       sum(i.reasoning_tokens) AS reasoning_tokens, sum(i.cost_usd) AS cost_usd, max(i.usage_partial) AS partial
FROM invocations i JOIN stage_runs s ON s.id = i.stage_run_id
WHERE s.task_id = sqlc.arg(task_id)
GROUP BY i.stage_run_id
ORDER BY min(s.created_seq);

-- name: DrainingReceipts :many
-- X-10: ended runs whose lease receipt is still draining; the leases component long-polls these leases until terminal
-- and reports stage_run.lease_observed, which settles state, end_reason and usage.
SELECT s.id, s.hostres_session_id, s.hostres_lease_id FROM stage_runs s
WHERE s.ended_at IS NOT NULL AND json_extract(s.lease_receipt_json, '$.state') = 'draining'
ORDER BY s.created_seq;

-- name: HostresEventCursor :one
-- X-14: the subscriber resumes after the last imported hostres event of this host; it is committed with the import.
SELECT max(json_extract(payload_json, '$.hostres_event.seq')) AS last_seq FROM events
WHERE kind = 'alert.raised' AND json_extract(payload_json, '$.hostres_event.host_id') = sqlc.arg(host_id);

-- name: ListGates :many
SELECT g.* FROM gates g JOIN events e ON e.id = g.opened_event_id
WHERE (sqlc.narg(state) IS NULL OR g.state = sqlc.narg(state)) AND (sqlc.narg(task_id) IS NULL OR g.task_id = sqlc.narg(task_id))
ORDER BY e.seq;

-- name: RunningStageRuns :many
SELECT s.id, s.task_id, t.title, s.stage, s.kind, s.state, s.started_at, s.created_at, s.running_s,
       s.resolved_cli, s.resolved_model, s.resolved_effort, s.account_id,
       s.hostres_session_id, s.hostres_request_id, s.hostres_lease_id, s.hostres_lease_seq, s.hostres_slice
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state IN ('starting', 'running', 'stopping')
ORDER BY s.created_seq;

-- name: EventsSince :many
SELECT * FROM events
WHERE seq > sqlc.arg(since)
  AND (sqlc.narg(task_id) IS NULL OR task_id = sqlc.narg(task_id))
  AND (sqlc.narg(kind) IS NULL OR kind = sqlc.narg(kind))
ORDER BY seq
LIMIT sqlc.arg(max_rows);

-- name: RoutingAccountRuns :many
-- /v1/routing: accounts and pools come from config in memory; only live counts come from the DB (F-1).
SELECT account_id, count(*) AS active_runs FROM stage_runs
WHERE account_id IS NOT NULL AND state IN ('starting', 'running', 'stopping') GROUP BY account_id;

-- name: RoutingSwitches :many
SELECT * FROM switches WHERE cleared_event_id IS NULL ORDER BY kind, scope_kind, scope_value;

-- name: OpenAlerts :many
SELECT a.id, a.kind, a.subject, a.severity, e.ts AS raised_at
FROM alerts a JOIN events e ON e.id = a.raised_event_id
WHERE a.cleared_event_id IS NULL ORDER BY e.seq;

-- name: HealthCounts :one
SELECT (SELECT count(*) FROM events) AS event_count,
       (SELECT max(seq) FROM events) AS last_seq,
       (SELECT count(*) FROM outbox WHERE state IN ('pending', 'dispatched')) AS outbox_pending,
       (SELECT min(created_at) FROM outbox WHERE state IN ('pending', 'dispatched')) AS outbox_oldest_at,
       (SELECT count(*) FROM timers WHERE state = 'pending' AND due_at < sqlc.arg(now)) AS timers_overdue;

-- name: LastMaintenance :many
-- /health: last successful gc and backup, from command results (F-4: no gc.* or backup.* events).
SELECT json_extract(payload_json, '$.result.kind') AS kind, max(ts) AS at
FROM events
WHERE kind = 'command.completed' AND json_extract(payload_json, '$.kind') = 'run_maintenance'
GROUP BY json_extract(payload_json, '$.result.kind');

-- name: InsightCost :many
-- Tokens and cost per invocation summed per work type × stage (decision 5). p50/p90 are computed in Go.
SELECT w.name AS work_type, s.stage, count(DISTINCT s.id) AS runs, count(i.n) AS invocations,
       coalesce(sum(i.input_tokens), 0) AS input_tokens, coalesce(sum(i.output_tokens), 0) AS output_tokens,
       coalesce(sum(i.cache_read_tokens), 0) AS cache_read_tokens, coalesce(sum(i.cache_write_tokens), 0) AS cache_write_tokens,
       coalesce(sum(i.reasoning_tokens), 0) AS reasoning_tokens, coalesce(sum(i.cost_usd), 0) AS cost_usd,
       count(DISTINCT CASE WHEN i.n IS NOT NULL AND i.cost_usd IS NULL THEN s.id END) AS cost_unknown_runs
FROM stage_runs s JOIN tasks t ON t.id = s.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN invocations i ON i.stage_run_id = s.id
WHERE s.ended_at BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
GROUP BY w.name, s.stage
ORDER BY w.name, s.stage;

-- name: InsightRunTimes :many
-- Run time per stage run (running state only, FR-38) and hostres queue time from the lease receipt.
SELECT w.name AS work_type, s.stage, s.running_s, coalesce(json_extract(s.lease_receipt_json, '$.waited_ms'), 0) AS lease_waited_ms
FROM stage_runs s JOIN tasks t ON t.id = s.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE s.ended_at BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
ORDER BY w.name, s.stage, s.running_s;

-- name: InsightWaits :many
-- Wait time per reason (decision 5): wait_s_by_reason of the scheduler decisions task.claimed and stage_run.admitted.
SELECT w.name AS work_type, coalesce(json_extract(e.payload_json, '$.stage'), s.stage) AS stage, r.key AS wait_kind, r.value AS wait_s,
       json_extract(e.payload_json, '$.unattributed_wait_s') AS unattributed_wait_s
FROM events e JOIN tasks t ON t.id = e.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN stage_runs s ON s.id = e.stage_run_id, json_each(e.payload_json, '$.wait_s_by_reason') r
WHERE e.kind IN ('task.claimed', 'stage_run.admitted') AND e.ts BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
ORDER BY e.seq;

-- name: InsightFailureRate :many
SELECT s.kind AS stage_kind, s.failure_class, count(*) AS runs, sum(s.state = 'failed') AS failed
FROM stage_runs s
WHERE s.ended_at BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
GROUP BY s.kind, s.failure_class
ORDER BY s.kind, s.failure_class;
