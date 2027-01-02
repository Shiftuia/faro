-- /v1 read API (contracts/api-read.v1.json). Read connections only. Keyset paging on writer seq; no OFFSET.
-- sqlc (engine: sqlite).

-- name: ListTasks :many
-- One keyset page of one state, newest first: state and before_seq are required, so both bound the index walk. Every
-- other filter is optional and they are ANDed; a task carries every label of labels and at least one of
-- any_labels (both JSON arrays); archived tasks stay out unless
-- include_archived is 1; a quota probe (a label under faro:probe:) is no task anyone lists. seqs, when given (a JSON array), narrows the page to the tasks a Go-side text match kept.
SELECT t.id, t.seq, t.title, w.name AS work_type, t.work_type_sha256, t.state, t.priority_class, t.tier,
       t.primary_repo, t.current_stage, t.outcome_code, t.created_at, t.updated_at, t.closed_at, t.archived_at,
       coalesce(json_extract(t.outcome_json, '$.delivery_ref'), '') AS delivery_ref,
       g.id AS open_gate_id, g.kind AS open_gate_kind, g.question AS open_gate_question,
       g.opened_at AS open_gate_opened_at, g.deadline AS open_gate_deadline,
       CAST(coalesce(gr.stage, t.current_stage, '') AS TEXT) AS open_gate_stage
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN gates g ON g.task_id = t.id AND g.state = 'open'
LEFT JOIN stage_runs gr ON gr.id = g.stage_run_id
WHERE t.state = sqlc.arg(state)
  AND (t.primary_repo = sqlc.narg(repo) OR sqlc.narg(repo) IS NULL)
  AND (w.name = sqlc.narg(work_type) OR sqlc.narg(work_type) IS NULL)
  AND NOT EXISTS (SELECT 1 FROM json_each(CAST(sqlc.narg(labels) AS TEXT)) AS want
    WHERE want.value NOT IN (SELECT l.label FROM task_labels l WHERE l.task_id = t.id))
  AND (CAST(sqlc.narg(any_labels) AS TEXT) IS NULL OR EXISTS (SELECT 1 FROM task_labels l WHERE l.task_id = t.id
    AND l.label IN (SELECT value FROM json_each(CAST(sqlc.narg(any_labels) AS TEXT)))))
  AND (CAST(sqlc.arg(include_archived) AS INTEGER) = 1 OR t.archived_at IS NULL)
  AND t.seq < sqlc.arg(before_seq)
  AND (CAST(sqlc.narg(seqs) AS TEXT) IS NULL OR t.seq IN (SELECT value FROM json_each(CAST(sqlc.narg(seqs) AS TEXT))))
  AND NOT EXISTS (SELECT 1 FROM task_labels p WHERE p.task_id = t.id AND p.label GLOB 'faro:probe:*')
ORDER BY t.seq DESC
LIMIT sqlc.arg(max_rows);

-- name: ListTaskTexts :many
-- The words a text filter reads, for the same tasks ListTasks would page (its filters, not the text), in the same
-- order: the Go match keeps the first page's worth and hands their seqs back to ListTasks.
SELECT t.seq, t.title, CAST(json_extract(t.spec_json, '$.brief_md') AS TEXT) AS brief
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE t.state = sqlc.arg(state)
  AND (t.primary_repo = sqlc.narg(repo) OR sqlc.narg(repo) IS NULL)
  AND (w.name = sqlc.narg(work_type) OR sqlc.narg(work_type) IS NULL)
  AND NOT EXISTS (SELECT 1 FROM json_each(CAST(sqlc.narg(labels) AS TEXT)) AS want
    WHERE want.value NOT IN (SELECT l.label FROM task_labels l WHERE l.task_id = t.id))
  AND (CAST(sqlc.narg(any_labels) AS TEXT) IS NULL OR EXISTS (SELECT 1 FROM task_labels l WHERE l.task_id = t.id
    AND l.label IN (SELECT value FROM json_each(CAST(sqlc.narg(any_labels) AS TEXT)))))
  AND (CAST(sqlc.arg(include_archived) AS INTEGER) = 1 OR t.archived_at IS NULL)
  AND t.seq < sqlc.arg(before_seq)
  AND NOT EXISTS (SELECT 1 FROM task_labels p WHERE p.task_id = t.id AND p.label GLOB 'faro:probe:*')
ORDER BY t.seq DESC
LIMIT sqlc.arg(max_rows);

-- name: LabelsForTasks :many
-- Every label of the listed tasks' ids (a JSON array), ascending by byte order per task, in one statement.
SELECT task_id, label FROM task_labels
WHERE task_id IN (SELECT value FROM json_each(CAST(sqlc.arg(task_ids) AS TEXT)))
ORDER BY task_id, label;

-- name: TaskIDBySeq :one
SELECT id FROM tasks WHERE seq = sqlc.arg(seq);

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

-- name: TaskRejectedWindows :many
-- The rejected quota windows the task's ended runs reported (source turn), in the order they were observed: what a
-- limit failure says about the limit it hit.
SELECT o.stage_run_id AS stage_run_id, o.pool AS pool, o.resets_at AS resets_at
FROM quota_observations o JOIN stage_runs s ON s.id = o.stage_run_id
WHERE s.task_id = sqlc.arg(task_id) AND o.source = 'turn' AND o.status = 'rejected'
ORDER BY o.id;

-- name: TaskTimelineEvents :many
-- run time vs wait time per stage run, from events only (the admit decision carries the wait split).
-- A rejected input stays in the log but changed nothing, so it is no timeline fact.
SELECT e.seq, e.ts, e.kind, e.stage_run_id, e.payload_json FROM events e
WHERE e.task_id = sqlc.arg(task_id)
  AND e.kind IN ('task.state_changed', 'task.claimed', 'stage_run.created', 'stage_run.admitted', 'stage_run.started',
               'stage_run.ended', 'gate.opened', 'gate.closed') -- enum: local
  AND NOT EXISTS (SELECT 1 FROM events r
                  WHERE r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected')
ORDER BY e.seq;

-- name: TaskTotals :many
-- invocations are the only usage source; cost_usd is returned raw for exact decimal sum in Go.
SELECT (SELECT coalesce(sum(s2.running_s), 0) FROM stage_runs s2 WHERE s2.task_id = sqlc.arg(task_id)) AS running_s,
       coalesce(i.input_tokens, 0) AS input_tokens, coalesce(i.output_tokens, 0) AS output_tokens,
       coalesce(i.cache_read_tokens, 0) AS cache_read_tokens, coalesce(i.cache_write_tokens, 0) AS cache_write_tokens,
       i.reasoning_tokens, i.cost_usd, coalesce(i.usage_partial, 0) AS usage_partial
FROM stage_runs s LEFT JOIN invocations i ON i.stage_run_id = s.id
WHERE s.task_id = sqlc.arg(task_id)
ORDER BY s.created_seq, i.n;

-- name: QueuedSummaries :many
-- Every queued task in base order; the queue read applies aging in Go and numbers the positions.
-- A queued task is never blocked, so it carries no outcome and no open gate; the columns are kept
-- so its summary shares one builder with ListTasks.
SELECT t.id, t.seq, t.title, w.name AS work_type, t.work_type_sha256, t.state, t.priority_class, t.tier,
       t.primary_repo, t.current_stage, t.outcome_code, t.created_at, t.updated_at, t.closed_at, t.archived_at,
       coalesce(json_extract(t.outcome_json, '$.delivery_ref'), '') AS delivery_ref,
       t.enqueue_seq, t.enqueued_at, g.id AS open_gate_id, g.kind AS open_gate_kind, g.question AS open_gate_question,
       g.opened_at AS open_gate_opened_at, g.deadline AS open_gate_deadline,
       CAST(coalesce(gr.stage, t.current_stage, '') AS TEXT) AS open_gate_stage
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN gates g ON g.task_id = t.id AND g.state = 'open'
LEFT JOIN stage_runs gr ON gr.id = g.stage_run_id
WHERE t.state = 'queued'
  AND NOT EXISTS (SELECT 1 FROM task_labels p WHERE p.task_id = t.id AND p.label GLOB 'faro:probe:*')
ORDER BY t.priority_class, t.enqueue_seq;

-- name: RunsForTasks :many
-- Every run of the listed tasks' ids (a JSON array), for their pipeline nodes and running_s
-- totals, in one statement however many tasks are listed.
SELECT task_id, stage, attempt, state, failure_class, running_s, started_at, ended_at,
       CAST(EXISTS (SELECT 1 FROM invocations i WHERE i.stage_run_id = stage_runs.id) AS INTEGER) AS has_invocation
FROM stage_runs
WHERE task_id IN (SELECT value FROM json_each(CAST(sqlc.arg(task_ids) AS TEXT)))
ORDER BY task_id, created_seq;

-- name: InvocationUsageForTasks :many
-- Every invocation of the listed tasks' runs, raw for the exact Go sum that also builds a task
-- detail's totals, in one statement however many tasks are listed (a JSON array of ids).
SELECT s.task_id AS task_id, i.input_tokens, i.output_tokens, i.cache_read_tokens, i.cache_write_tokens,
       i.reasoning_tokens, i.cost_usd, i.usage_partial
FROM invocations i JOIN stage_runs s ON s.id = i.stage_run_id
WHERE s.task_id IN (SELECT value FROM json_each(CAST(sqlc.arg(task_ids) AS TEXT)))
ORDER BY s.task_id, s.created_seq, i.n;

-- name: DeclarationsForShas :many
-- Every distinct declaration the listed pins need, in one statement however
-- many tasks or pins are listed: a list read orders stages from
-- declaration_json alone, never a result schema or the execution graph.
SELECT sha256, declaration_json
FROM work_types
WHERE sha256 IN (SELECT value FROM json_each(CAST(sqlc.arg(shas) AS TEXT)));

-- name: WorkTypePinCounts :many
-- Pinned tasks per declaration, with its work type name, in one statement however many there are: open
-- means queued, running or blocked. A quota probe is no task anyone counts.
SELECT t.work_type_sha256 AS sha256, w.name AS name, count(*) AS total,
       CAST(coalesce(sum(CASE WHEN t.state IN ('queued', 'running', 'blocked') THEN 1 ELSE 0 END), 0) AS INTEGER) AS open
FROM tasks t JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE NOT EXISTS (SELECT 1 FROM task_labels p WHERE p.task_id = t.id AND p.label GLOB 'faro:probe:*')
GROUP BY t.work_type_sha256, w.name;

-- name: QueueRuns :many
-- Every active run, waiting ones included, so a task in retry backoff is visible.
SELECT s.id, s.task_id, t.title, s.stage, s.kind, s.state, s.created_at, s.started_at, s.retry_after, s.running_s,
       s.resolved_cli, s.resolved_model, s.resolved_effort, s.account_id, s.route_source,
       s.broker_ref
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state IN ('waiting', 'starting', 'running', 'stopping') -- enum: common.v1.json#/$defs/active_stage_run_state
ORDER BY s.created_seq;

-- name: AccountInvocationUsage :many
-- Every invocation of a run routed to a configured account that ended in the
-- queue's 7-day usage window; the queue read sums 24 h and 7 d usage per
-- account exactly in Go, the 24 h window being filtered from this same set
-- by its own cutoff.
SELECT s.account_id AS account_id, i.ended_at AS ended_at, i.input_tokens AS input_tokens, i.output_tokens AS output_tokens,
       i.cache_read_tokens AS cache_read_tokens, i.cache_write_tokens AS cache_write_tokens,
       i.reasoning_tokens AS reasoning_tokens, i.cost_usd AS cost_usd, i.usage_partial AS usage_partial
FROM invocations i JOIN stage_runs s ON s.id = i.stage_run_id
WHERE s.account_id IS NOT NULL AND i.ended_at IS NOT NULL
  AND i.ended_at >= CAST(sqlc.arg(since_7d) AS TEXT) AND i.ended_at < CAST(sqlc.arg(computed_at) AS TEXT);

-- name: AccountLatestWindow :one
-- The account's latest ended run, by created_seq, that reported any usage
-- windows; no row when none did. One seek of stage_runs_windows.
SELECT s.id AS id, s.ended_at AS ended_at, s.limit_windows_json AS limit_windows_json
FROM stage_runs s
WHERE s.account_id = sqlc.arg(account_id) AND s.limit_windows_json IS NOT NULL
ORDER BY s.created_seq DESC
LIMIT 1;

-- name: EventsSince :many
-- The notify_ref is the event's task's, read from its spec and never stored with the event, '' when there is none (a ref
-- is never empty); the filter matches it whole.
SELECT e.seq, e.id, e.ts, e.kind, e.task_id, e.stage_run_id, e.actor_kind, e.actor_id, e.causation_id, e.causation_kind,
       e.causation_attempt, e.idempotency_key, e.payload_json, CAST(coalesce(json_extract(t.spec_json, '$.notify_ref'), '') AS TEXT) AS notify_ref
FROM events e LEFT JOIN tasks t ON t.id = e.task_id
WHERE e.seq > sqlc.arg(since) AND (e.task_id = sqlc.narg(task_id) OR sqlc.narg(task_id) IS NULL)
  AND (json_extract(t.spec_json, '$.notify_ref') = sqlc.narg(notify_ref) OR sqlc.narg(notify_ref) IS NULL)
ORDER BY e.seq LIMIT sqlc.arg(max_rows);

-- name: OpenAlerts :many
-- CROSS JOIN keeps alerts the outer loop: for the order by e.seq the planner would otherwise walk the whole event log.
SELECT a.id, a.kind, a.subject, a.severity, e.ts AS raised_at,
       CAST(coalesce(json_extract(e.payload_json, '$.detail'), '') AS TEXT) AS detail
FROM alerts a CROSS JOIN events e ON e.id = a.raised_event_id WHERE a.cleared_event_id IS NULL ORDER BY e.seq;

-- name: ActiveSwitches :many
-- The active row of each switch kind and subject with who set it and why, for GET /v1/switches and the queue's
-- halt; Go drops those at their default.
SELECT s.id, s.kind, s.subject, s.value_int, s.actor_kind, s.actor_id, s.reason, s.created_at, s.expires_at
FROM switches s WHERE s.superseded_at IS NULL ORDER BY s.kind, s.subject;

-- name: HealthCounts :one
SELECT (SELECT count(*) FROM events e1) AS event_count, (SELECT max(e2.seq) FROM events e2) AS last_seq,
       (SELECT count(*) FROM outbox o1 WHERE o1.state = 'pending' AND (o1.not_before IS NULL OR o1.not_before <= CAST(sqlc.arg(now) AS TEXT))) AS outbox_due,
       (SELECT min(coalesce(o2.not_before, o2.created_at)) FROM outbox o2 WHERE o2.state = 'pending' AND (o2.not_before IS NULL OR o2.not_before <= CAST(sqlc.arg(now) AS TEXT))) AS outbox_oldest_due_at,
       (SELECT count(*) FROM events e3 WHERE e3.kind = 'broker.event_imported' AND e3.ts > CAST(sqlc.arg(day_ago) AS TEXT)) AS broker_warnings_24h,
       (SELECT count(*) FROM stage_runs r1 WHERE r1.state IN ('waiting', 'starting', 'running', 'stopping') -- enum: common.v1.json#/$defs/active_stage_run_state
          AND r1.state <> 'waiting') AS running_runs; -- both lines, so that stage_runs_active serves the count

-- name: LastMaintenance :many
-- A rejected report (a superseded attempt) is not a success.
SELECT CAST(json_extract(e.payload_json, '$.result.kind') AS TEXT) AS kind, CAST(max(e.ts) AS TEXT) AS at FROM events e
WHERE e.kind = 'command.finished' AND json_extract(e.payload_json, '$.kind') = 'run_maintenance' AND json_extract(e.payload_json, '$.ok') = 1
  AND NOT EXISTS (SELECT 1 FROM events r
                  WHERE r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected')
GROUP BY json_extract(e.payload_json, '$.result.kind');

-- name: NotificationGate :one
-- The gate and task facts a gate_opened notification renders, read fresh: the
-- gate itself does not change once open, and a retry renders it again.
SELECT g.id, g.task_id, t.title AS task_title, t.seq AS task_seq, g.kind, g.question, g.options_json, g.default_option,
       g.context_json, CAST(coalesce(s.stage, t.current_stage, '') AS TEXT) AS stage
FROM gates g
JOIN tasks t ON t.id = g.task_id
LEFT JOIN stage_runs s ON s.id = g.stage_run_id
WHERE g.opened_event_id = sqlc.arg(event_id);

-- name: NotificationEvent :one
-- The about_event of a non-gate notification: alert.raised, alert.cleared,
-- broker.event_imported or switch.set.
SELECT kind, payload_json, actor_id FROM events WHERE id = sqlc.arg(id);

-- name: AlertByID :one
-- An alert's condition, read to render a cleared notification, whose own
-- payload carries only the alert id.
SELECT kind, subject, severity FROM alerts WHERE id = sqlc.arg(id);

-- name: TaskNotifyRef :one
-- The notify_ref a notification about the task carries, read fresh from its spec; '' when it has none (a ref is never
-- empty).
SELECT CAST(coalesce(json_extract(t.spec_json, '$.notify_ref'), '') AS TEXT) AS notify_ref FROM tasks t WHERE t.id = sqlc.arg(task_id);

-- name: NotificationTaskEnd :one
-- The task and outcome facts a task_ended notification renders, read fresh: a
-- replay renders the task as it stands now, not as it stood when it ended.
-- failure_class is the task's last ended stage run's, when that run failed.
SELECT t.id, t.seq, t.title, w.name AS work_type, t.outcome_json, t.created_at, t.closed_at,
       (SELECT sr.failure_class FROM stage_runs sr WHERE sr.task_id = t.id AND sr.ended_at IS NOT NULL
        ORDER BY sr.created_seq DESC LIMIT 1) AS failure_class
FROM tasks t
JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE t.id = sqlc.arg(task_id);

-- name: TaskInvocationCosts :many
-- Every invocation cost the task's stage runs reported, summed in Go for a
-- task_ended notification's cost_usd.
SELECT i.cost_usd FROM invocations i
JOIN stage_runs sr ON sr.id = i.stage_run_id
WHERE sr.task_id = sqlc.arg(task_id) AND i.cost_usd IS NOT NULL;

-- name: NotificationBacklog :one
-- Open send_notification rows, due or not, and the oldest one's created_at,
-- for health's backlog.
SELECT (SELECT count(*) FROM outbox o1 WHERE o1.kind = 'send_notification' AND o1.state = 'pending') AS pending,
       (SELECT min(o2.created_at) FROM outbox o2 WHERE o2.kind = 'send_notification' AND o2.state = 'pending') AS oldest_created_at;

-- name: MaintenanceCommand :one
-- One run_maintenance command for GET /v1/maintenance/{id}: its envelope and
-- the command.finished payload that closed it, if any. No row for an id of
-- another kind.
SELECT o.state, o.created_at, CAST(json_extract(o.payload_json, '$.kind') AS TEXT) AS kind,
       e.payload_json AS finished_payload_json
FROM outbox o
LEFT JOIN events e ON e.id = o.result_event_id
WHERE o.id = sqlc.arg(id) AND o.kind = 'run_maintenance';

-- name: LastNotificationResult :one
-- The latest send_notification command.finished, win or lose, for health's last_error.
SELECT CAST(json_extract(e.payload_json, '$.ok') AS INTEGER) AS ok,
       CAST(coalesce(json_extract(e.payload_json, '$.error.code'), '') AS TEXT) AS code,
       CAST(e.ts AS TEXT) AS at
FROM events e
WHERE e.kind = 'command.finished' AND json_extract(e.payload_json, '$.kind') = 'send_notification'
ORDER BY e.seq DESC LIMIT 1;

-- name: InsightUsage :many
-- return per-invocation rows with raw cost_usd text for exact decimal aggregation in Go, with every value the
-- usage insight groups by. A run without invocation is one row whose invocation_n is NULL, so a missing usage
-- stays distinguishable from a zero one. The estimate is derived in Go from these tokens and the catalog.
SELECT w.name AS work_type, s.stage, s.state AS run_state, s.id AS stage_run_id,
       s.resolved_cli, s.resolved_model, s.account_id, s.faro_version,
       t.tier, t.primary_repo, t.outcome_code,
       i.n AS invocation_n, i.started_at AS invocation_started_at, i.model_reported,
       coalesce(i.input_tokens, 0) AS input_tokens, coalesce(i.output_tokens, 0) AS output_tokens,
       coalesce(i.cache_read_tokens, 0) AS cache_read_tokens, coalesce(i.cache_write_tokens, 0) AS cache_write_tokens,
       i.reasoning_tokens, i.cost_usd, coalesce(i.usage_partial, 0) AS usage_partial
FROM stage_runs s JOIN tasks t ON t.id = s.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN invocations i ON i.stage_run_id = s.id
WHERE s.ended_at BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
ORDER BY s.created_seq, i.n;

-- name: InsightModels :many
-- return per-invocation rows of the agent runs (a resolved cli) that ended in the window, with what the models
-- statistics group and count by: the task's tier, the run's attempt and state, the task's state, and whether the
-- stage ran a later attempt on the task. A run without invocation is one row whose invocation_n is NULL.
SELECT CAST(s.resolved_model AS TEXT) AS model, s.stage, t.tier, s.id AS stage_run_id, s.attempt, s.state AS run_state,
       s.running_s, t.state AS task_state,
       EXISTS (SELECT 1 FROM stage_runs l WHERE l.task_id = s.task_id AND l.stage = s.stage AND l.attempt > s.attempt) AS later_attempt,
       i.n AS invocation_n,
       coalesce(i.input_tokens, 0) AS input_tokens, coalesce(i.output_tokens, 0) AS output_tokens,
       coalesce(i.cache_read_tokens, 0) AS cache_read_tokens, coalesce(i.cache_write_tokens, 0) AS cache_write_tokens,
       i.reasoning_tokens, i.cost_usd, coalesce(i.usage_partial, 0) AS usage_partial
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
LEFT JOIN invocations i ON i.stage_run_id = s.id
WHERE s.resolved_cli IS NOT NULL AND s.resolved_model IS NOT NULL
  AND s.ended_at BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
ORDER BY s.resolved_model, s.stage, t.tier, s.created_seq, i.n;

-- name: InsightRunTimes :many
-- Run time per ended run (p50/p90 in Go) and its broker wait time, which counts only from a settled observation.
SELECT w.name AS work_type, s.stage, s.running_s, s.broker_settled, s.broker_waited_ms
FROM stage_runs s JOIN tasks t ON t.id = s.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
WHERE s.ended_at BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
ORDER BY w.name, s.stage, s.running_s;

-- name: InsightWaits :many
-- each claim/admit decision counted exactly once; its wait split is three fixed fields, no json_each.
SELECT w.name AS work_type, json_extract(e.payload_json, '$.stage') AS claim_stage, s.stage AS run_stage, count(*) AS decisions,
       CAST(coalesce(sum(json_extract(e.payload_json, '$.waited_s')), 0) AS INTEGER) AS waited_s,
       CAST(coalesce(sum(json_extract(e.payload_json, '$.wait.paused_s')), 0) AS INTEGER) AS paused_s,
       CAST(coalesce(sum(json_extract(e.payload_json, '$.wait.retry_backoff_s')), 0) AS INTEGER) AS retry_backoff_s,
       CAST(coalesce(sum(json_extract(e.payload_json, '$.wait.contention_s')), 0) AS INTEGER) AS contention_s
FROM events e JOIN tasks t ON t.id = e.task_id JOIN work_types w ON w.sha256 = t.work_type_sha256
LEFT JOIN stage_runs s ON s.id = e.stage_run_id
WHERE e.ts BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
  AND e.kind IN ('task.claimed', 'stage_run.admitted') -- enum: local
GROUP BY w.name, claim_stage, run_stage ORDER BY w.name, claim_stage, run_stage;

-- name: InsightFailureRate :many
SELECT s.kind AS stage_kind, s.failure_class, count(*) AS runs, CAST(coalesce(sum(s.state = 'failed'), 0) AS INTEGER) AS failed
FROM stage_runs s WHERE s.ended_at BETWEEN CAST(sqlc.arg(from_ts) AS TEXT) AND CAST(sqlc.arg(to_ts) AS TEXT)
GROUP BY s.kind, s.failure_class ORDER BY s.kind, s.failure_class;

-- name: QuotaWindows :many
-- The current state of every observed window, grouped by account and pool in name order.
SELECT q.account_id AS account_id, q.pool AS pool, q.window_name AS window_name, q.status AS status, q.used_pct AS used_pct,
       q.resets_at AS resets_at, q.observed_at AS observed_at, q.source AS source, q.stage_run_id AS stage_run_id
FROM quota_windows q ORDER BY q.account_id, q.pool, q.window_name;

-- name: AccountLastSuccess :one
-- When the account's newest run that ended succeeded ended, whatever order the ends arrived in; NULL when none did.
-- One seek of stage_runs_last_success, flat however long the history is.
SELECT CAST(COALESCE(max(s.ended_at), '') AS TEXT) AS ended_at FROM stage_runs s WHERE s.state = 'succeeded' AND s.account_id = sqlc.arg(account_id);

-- name: AlertIDsBySubject :many
-- Every alert of one condition, open or cleared: a repeated write is the same request when its alert is among them.
SELECT a.id AS id FROM alerts a WHERE a.kind = sqlc.arg(kind) AND a.subject = sqlc.arg(subject);

-- name: DigestEnds :many
-- The tasks that closed after the first bound and up to the second (never a
-- quota probe, which no one lists), with the
-- stage each ended at: the digest counts them by outcome. closed_at is
-- canonical, so the bounds compare as text.
SELECT t.state AS state, t.outcome_code AS outcome_code, t.current_stage AS current_stage
FROM tasks t WHERE t.closed_at > CAST(sqlc.arg(after) AS TEXT) AND t.closed_at <= CAST(sqlc.arg(until) AS TEXT)
  AND NOT EXISTS (SELECT 1 FROM task_labels p WHERE p.task_id = t.id AND p.label GLOB 'faro:probe:*');

-- name: DigestInvocationCosts :many
-- Every cost an invocation reported that ended after the first bound and up to
-- the second, summed in Go for the digest's day.
SELECT i.cost_usd AS cost_usd FROM invocations i JOIN stage_runs sr ON sr.id = i.stage_run_id
WHERE i.cost_usd IS NOT NULL AND i.ended_at > CAST(sqlc.arg(after) AS TEXT) AND i.ended_at <= CAST(sqlc.arg(until) AS TEXT)
  AND NOT EXISTS (SELECT 1 FROM task_labels p WHERE p.task_id = sr.task_id AND p.label GLOB 'faro:probe:*');

-- name: DigestOpenTasks :many
-- The tasks the digest can call stuck: queued, running or blocked, in seq order.
SELECT t.id AS id, t.seq AS seq, t.state AS state, t.current_stage AS current_stage, t.enqueued_at AS enqueued_at
FROM tasks t WHERE t.state IN ('queued', 'running', 'blocked')
  AND NOT EXISTS (SELECT 1 FROM task_labels p WHERE p.task_id = t.id AND p.label GLOB 'faro:probe:*') ORDER BY t.seq;

-- name: DigestStageRuns :many
-- The stage runs of every running or blocked task in the order they were
-- created, so Go finds when each task entered its current stage.
SELECT sr.task_id AS task_id, sr.stage AS stage, sr.created_at AS created_at
FROM stage_runs sr JOIN tasks t ON t.id = sr.task_id
WHERE t.state IN ('running', 'blocked') ORDER BY sr.task_id, sr.created_seq;

-- name: DigestOpenGates :many
-- When each task's oldest open gate opened.
SELECT g.task_id AS task_id, CAST(min(g.opened_at) AS TEXT) AS opened_at
FROM gates g WHERE g.state = 'open' GROUP BY g.task_id;

-- name: LastDigestDay :one
-- The local day of the newest digest, empty when none was composed.
SELECT CAST(coalesce(max(json_extract(e.payload_json, '$.day')), '') AS TEXT) AS day
FROM events e WHERE e.kind = 'digest.composed';

-- name: DigestClaims :many
-- When each running task last entered running: a claim from the queue, also
-- after a gate answer put it back there. A stage whose runs began before that
-- was left in between, so the digest never counts the time spent queued or
-- at a gate as time in the stage.
SELECT CAST(e.task_id AS TEXT) AS task_id, CAST(max(e.ts) AS TEXT) AS claimed_at
FROM events e JOIN tasks t ON t.id = e.task_id
WHERE t.state = 'running' AND e.kind = 'task.state_changed' AND json_extract(e.payload_json, '$.to') = 'running'
GROUP BY e.task_id;
