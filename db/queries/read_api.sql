-- /v1 read API (contracts/api-read.v1.json). Read connections only; the API never writes. sqlc (engine: sqlite).
-- Cursor paging is keyset on (updated_at, id) or event id; no OFFSET.

-- name: ListTasks :many
SELECT t.id, t.title, w.name AS work_type, t.state, t.priority_class, t.tier, t.current_stage, t.outcome_code,
       t.enqueued_at, t.updated_at,
       (SELECT r.repo_id FROM task_repos r WHERE r.task_id = t.id AND r.kind = 'primary') AS primary_repo,
       (SELECT g.kind FROM gates g WHERE g.task_id = t.id AND g.state = 'open') AS open_gate_kind
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE (sqlc.narg(state) IS NULL OR t.state = sqlc.narg(state))
  AND (sqlc.narg(work_type) IS NULL OR w.name = sqlc.narg(work_type))
  AND (sqlc.narg(repo) IS NULL OR EXISTS (SELECT 1 FROM task_repos r WHERE r.task_id = t.id AND r.repo_id = sqlc.narg(repo)))
  AND (sqlc.narg(closed_after) IS NULL OR t.closed_at > sqlc.narg(closed_after))
  AND (sqlc.narg(cursor_updated_at) IS NULL OR (t.updated_at, t.id) < (sqlc.narg(cursor_updated_at), sqlc.narg(cursor_id)))
ORDER BY t.updated_at DESC, t.id DESC
LIMIT sqlc.arg(max_rows);

-- name: SearchTaskIds :many
SELECT DISTINCT task_id FROM task_search WHERE task_search MATCH sqlc.arg(query) LIMIT sqlc.arg(max_rows);

-- name: GetTask :one
SELECT t.*, w.name AS work_type_name, w.version AS work_type_version
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE t.id = sqlc.arg(id);

-- name: TaskRepos :many
SELECT repo_id, kind, position FROM task_repos WHERE task_id = sqlc.arg(task_id) ORDER BY position;

-- name: TaskAcceptance :many
SELECT ac_id, text FROM task_acceptance WHERE task_id = sqlc.arg(task_id) ORDER BY position;

-- name: TaskGrants :many
SELECT kind, repo_id FROM task_grants WHERE task_id = sqlc.arg(task_id) ORDER BY kind, repo_id;

-- name: TaskParents :many
SELECT d.parent AS task_id, p.state FROM task_deps d JOIN tasks p ON p.id = d.parent WHERE d.child = sqlc.arg(task_id) ORDER BY d.parent;

-- name: TaskChildren :many
SELECT d.child AS task_id, c.state FROM task_deps d JOIN tasks c ON c.id = d.child WHERE d.parent = sqlc.arg(task_id) ORDER BY d.child;

-- name: TaskStageRuns :many
SELECT * FROM stage_runs WHERE task_id = sqlc.arg(task_id) ORDER BY created_at, id;

-- name: TaskGates :many
SELECT * FROM gates WHERE task_id = sqlc.arg(task_id) ORDER BY opened_at, id;

-- name: GateOptionsForTask :many
SELECT o.* FROM gate_options o JOIN gates g ON g.id = o.gate_id WHERE g.task_id = sqlc.arg(task_id) ORDER BY o.gate_id, o.position;

-- name: TaskComments :many
SELECT * FROM task_comments WHERE task_id = sqlc.arg(task_id) ORDER BY created_at, id;

-- name: TaskArtifacts :many
SELECT * FROM artifacts WHERE task_id = sqlc.arg(task_id) ORDER BY id;

-- name: TaskTimelineEvents :many
-- FR-71: the timeline is computed from these events, nothing else.
SELECT id, ts, kind, stage_run_id, payload_json FROM events
WHERE task_id = sqlc.arg(task_id) AND kind IN ('stage_run.created', 'stage_run.admitted', 'runner.started', 'stage_run.stop_requested',
                                             'stage_run.succeeded', 'stage_run.failed', 'stage_run.stopped', 'stage_run.lost')
ORDER BY id;

-- name: ListGates :many
SELECT * FROM gates
WHERE (sqlc.narg(state) IS NULL OR state = sqlc.narg(state)) AND (sqlc.narg(task_id) IS NULL OR task_id = sqlc.narg(task_id))
ORDER BY opened_at, id;

-- name: GateOptionsForOpenGates :many
SELECT o.* FROM gate_options o JOIN gates g ON g.id = o.gate_id WHERE g.state = 'open' ORDER BY o.gate_id, o.position;

-- name: RunningStageRuns :many
SELECT s.id, s.task_id, t.title, s.stage, s.kind, s.state, s.started_at, s.created_at, s.running_s,
       s.resolved_cli, s.resolved_model, s.resolved_effort, s.account_id,
       s.hostres_client_request_id, s.hostres_lease_id, s.hostres_slice, s.hostres_fencing_token
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state IN ('starting', 'running', 'stopping')
ORDER BY s.started_at, s.id;

-- name: EventsAfter :many
SELECT * FROM events
WHERE id > sqlc.arg(after)
  AND (sqlc.narg(task_id) IS NULL OR task_id = sqlc.narg(task_id))
  AND (sqlc.narg(kind) IS NULL OR kind = sqlc.narg(kind))
ORDER BY id
LIMIT sqlc.arg(max_rows);

-- name: RoutingAccounts :many
SELECT a.id, a.cli, a.enabled, a.auth_state, a.max_concurrent,
       (SELECT count(*) FROM stage_runs s WHERE s.account_id = a.id AND s.state IN ('starting', 'running', 'stopping')) AS active_runs
FROM accounts a ORDER BY a.rowid;

-- name: RoutingCooldowns :many
SELECT account_id, pool_id, until, source_event_id FROM cooldowns WHERE cleared_event_id IS NULL ORDER BY account_id, pool_id;

-- name: RoutingSwitches :many
SELECT * FROM switches WHERE cleared_event_id IS NULL ORDER BY created_at, id;

-- name: OpenAlerts :many
SELECT a.id, a.kind, a.subject, e.ts AS raised_at
FROM alerts a JOIN events e ON e.id = a.raised_event_id
WHERE a.cleared_event_id IS NULL ORDER BY e.ts;

-- name: HealthCounts :one
SELECT (SELECT count(*) FROM events) AS event_count,
       (SELECT count(*) FROM outbox WHERE state IN ('pending', 'dispatched')) AS outbox_pending,
       (SELECT max(collected_at) FROM quota_snapshots) AS last_snapshot_at;

-- name: InsightFailureRate :many
SELECT r.repo_id, s.kind AS stage, count(*) AS runs,
       sum(s.state = 'failed') AS failed,
       s.failure_class
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
LEFT JOIN task_repos r ON r.task_id = t.id AND r.kind = 'primary'
WHERE s.ended_at BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
GROUP BY r.repo_id, s.kind, s.failure_class
ORDER BY r.repo_id, s.kind;

-- name: InsightCost :many
SELECT w.name AS work_type, s.kind AS stage, count(*) AS runs,
       coalesce(sum(s.cost_usd), 0) AS cost_usd, coalesce(sum(s.input_tokens), 0) AS input_tokens,
       coalesce(sum(s.output_tokens), 0) AS output_tokens
FROM stage_runs s JOIN tasks t ON t.id = s.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE s.ended_at BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
GROUP BY w.name, s.kind
ORDER BY w.name, s.kind;

-- name: InsightWaitSamples :many
-- FR-73 wait_time: waited_s attributed to last_wait_kinds of task.claimed and stage_run.admitted (event.v1 payloads).
SELECT k.value AS wait_kind, json_extract(e.payload_json, '$.waited_s') AS waited_s
FROM events e, json_each(e.payload_json, '$.last_wait_kinds') k
WHERE e.kind IN ('task.claimed', 'stage_run.admitted') AND e.ts BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
ORDER BY k.value;
