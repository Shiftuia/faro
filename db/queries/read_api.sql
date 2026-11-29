-- /v1 read API (contracts/api-read.v1.json). Read connections only. Keyset paging on writer seq; no OFFSET.
-- sqlc (engine: sqlite).

-- name: ListTasks :many
SELECT t.id, t.seq, t.title, w.name AS work_type, t.state, t.priority_class, t.tier, t.primary_repo, t.current_stage,
       t.outcome_code, t.created_at, t.updated_at, g.id AS open_gate_id, g.kind AS open_gate_kind
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN gates g ON g.task_id = t.id AND g.state = 'open'
WHERE (t.state = sqlc.narg(state) OR sqlc.narg(state) IS NULL)
  AND (t.seq < sqlc.narg(before_seq) OR sqlc.narg(before_seq) IS NULL)
ORDER BY t.seq DESC
LIMIT sqlc.arg(max_rows);

-- name: GetTask :one
SELECT t.*, w.name AS work_type_name, w.version AS work_type_version
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256 WHERE t.id = sqlc.arg(id);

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

-- name: TaskTimelineEvents :many
-- FR-71: run time vs wait time per stage run, from events only (the admit decision carries the wait split).
-- A rejected input stays in the log but changed nothing, so it is no timeline fact.
SELECT e.seq, e.ts, e.kind, e.stage_run_id, e.payload_json FROM events e
WHERE e.task_id = sqlc.arg(task_id)
  AND e.kind IN ('task.state_changed', 'task.claimed', 'stage_run.created', 'stage_run.admitted', 'stage_run.started',
               'stage_run.ended', 'gate.opened', 'gate.closed') -- enum: local
  AND NOT EXISTS (SELECT 1 FROM events r
                  WHERE r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected')
ORDER BY e.seq;

-- name: TaskTotals :many
-- X-19, ADR-0006 H-2, SQL-8: invocations are the only usage source; cost_usd is returned raw for exact decimal sum in Go.
SELECT (SELECT coalesce(sum(s2.running_s), 0) FROM stage_runs s2 WHERE s2.task_id = sqlc.arg(task_id)) AS running_s,
       coalesce(i.input_tokens, 0) AS input_tokens, coalesce(i.output_tokens, 0) AS output_tokens,
       coalesce(i.cache_read_tokens, 0) AS cache_read_tokens, coalesce(i.cache_write_tokens, 0) AS cache_write_tokens,
       i.reasoning_tokens, i.cost_usd, coalesce(i.usage_partial, 0) AS usage_partial
FROM stage_runs s LEFT JOIN invocations i ON i.stage_run_id = s.id
WHERE s.task_id = sqlc.arg(task_id)
ORDER BY s.created_seq, i.n;

-- name: QueueRuns :many
-- Every active run, waiting ones included, so a task in retry backoff is visible (G-5).
SELECT s.id, s.task_id, t.title, s.stage, s.kind, s.state, s.created_at, s.started_at, s.retry_after, s.running_s,
       s.resolved_cli, s.resolved_model, s.resolved_effort, s.account_id, s.route_source,
       s.hostres_session_id, s.hostres_request_id, s.hostres_lease_id, s.hostres_lease_seq, s.hostres_slice
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state IN ('waiting', 'starting', 'running', 'stopping') -- enum: common.v1.json#/$defs/active_stage_run_state
ORDER BY s.created_seq;

-- name: EventsSince :many
SELECT * FROM events
WHERE seq > sqlc.arg(since) AND (task_id = sqlc.narg(task_id) OR sqlc.narg(task_id) IS NULL)
ORDER BY seq LIMIT sqlc.arg(max_rows);

-- name: OpenAlerts :many
SELECT a.id, a.kind, a.subject, a.severity, e.ts AS raised_at
FROM alerts a JOIN events e ON e.id = a.raised_event_id WHERE a.cleared_event_id IS NULL ORDER BY e.seq;

-- name: HealthCounts :one
SELECT (SELECT count(*) FROM events e1) AS event_count, (SELECT max(e2.seq) FROM events e2) AS last_seq,
       (SELECT count(*) FROM outbox o1 WHERE o1.state = 'pending' AND (o1.not_before IS NULL OR o1.not_before <= CAST(sqlc.arg(now) AS TEXT))) AS outbox_due,
       (SELECT min(coalesce(o2.not_before, o2.created_at)) FROM outbox o2 WHERE o2.state = 'pending' AND (o2.not_before IS NULL OR o2.not_before <= CAST(sqlc.arg(now) AS TEXT))) AS outbox_oldest_due_at,
       (SELECT count(*) FROM events e3 WHERE e3.kind = 'hostres.event_imported' AND e3.ts > CAST(sqlc.arg(day_ago) AS TEXT)) AS hostres_warnings_24h;

-- name: LastMaintenance :many
-- A rejected report (a superseded attempt) is not a success.
SELECT CAST(json_extract(e.payload_json, '$.result.kind') AS TEXT) AS kind, CAST(max(e.ts) AS TEXT) AS at FROM events e
WHERE e.kind = 'command.finished' AND json_extract(e.payload_json, '$.kind') = 'run_maintenance' AND json_extract(e.payload_json, '$.ok') = 1
  AND NOT EXISTS (SELECT 1 FROM events r
                  WHERE r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected')
GROUP BY json_extract(e.payload_json, '$.result.kind');

-- name: InsightCost :many
-- ADR-0006 H-2, SQL-8: return per-invocation rows with raw cost_usd text for exact decimal aggregation in Go.
SELECT w.name AS work_type, s.stage, s.id AS stage_run_id,
       coalesce(i.input_tokens, 0) AS input_tokens, coalesce(i.output_tokens, 0) AS output_tokens,
       coalesce(i.cache_read_tokens, 0) AS cache_read_tokens, coalesce(i.cache_write_tokens, 0) AS cache_write_tokens,
       i.reasoning_tokens, i.cost_usd, coalesce(i.usage_partial, 0) AS usage_partial
FROM stage_runs s JOIN tasks t ON t.id = s.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN invocations i ON i.stage_run_id = s.id
WHERE s.ended_at BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
ORDER BY w.name, s.stage, s.created_seq, i.n;

-- name: InsightRunTimes :many
-- Run time per ended run (p50/p90 in Go) and hostres queue time from its terminal lease projection.
SELECT w.name AS work_type, s.stage, s.running_s, json_extract(s.lease_json, '$.waited_ms') AS hostres_waited_ms
FROM stage_runs s JOIN tasks t ON t.id = s.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE s.ended_at BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
ORDER BY w.name, s.stage, s.running_s;

-- name: InsightWaits :many
-- G-14: each claim/admit decision counted exactly once; its wait split is three fixed fields, no json_each.
SELECT w.name AS work_type, json_extract(e.payload_json, '$.stage') AS claim_stage, s.stage AS run_stage, count(*) AS decisions,
       sum(json_extract(e.payload_json, '$.waited_s')) AS waited_s,
       sum(json_extract(e.payload_json, '$.wait.paused_s')) AS paused_s,
       sum(json_extract(e.payload_json, '$.wait.retry_backoff_s')) AS retry_backoff_s,
       sum(json_extract(e.payload_json, '$.wait.contention_s')) AS contention_s
FROM events e JOIN tasks t ON t.id = e.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN stage_runs s ON s.id = e.stage_run_id
WHERE e.ts BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
  AND e.kind IN ('task.claimed', 'stage_run.admitted') -- enum: local
GROUP BY w.name, claim_stage, run_stage ORDER BY w.name, claim_stage, run_stage;

-- name: InsightFailureRate :many
SELECT s.kind AS stage_kind, s.failure_class, count(*) AS runs, sum(s.state = 'failed') AS failed
FROM stage_runs s WHERE s.ended_at BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
GROUP BY s.kind, s.failure_class ORDER BY s.kind, s.failure_class;
