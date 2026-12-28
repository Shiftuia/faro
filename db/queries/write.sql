-- Engine writer queries (step 6). Each runs inside the single writer's BEGIN IMMEDIATE transaction.
-- sqlc (engine: sqlite). Timestamps arrive in the canonical 30-char UTC form.

-- name: InsertEvent :one
INSERT INTO events (id, ts, kind, task_id, stage_run_id, actor_kind, actor_id, causation_id, causation_kind,
                    causation_attempt, idempotency_key, payload_json)
VALUES (sqlc.arg(id), CAST(sqlc.arg(ts) AS TEXT), sqlc.arg(kind), sqlc.narg(task_id), sqlc.narg(stage_run_id),
        sqlc.arg(actor_kind), sqlc.arg(actor_id), sqlc.narg(causation_id), sqlc.narg(causation_kind),
        sqlc.narg(causation_attempt), sqlc.narg(idempotency_key), sqlc.arg(payload_json))
RETURNING seq;

-- name: EventPayload :one
SELECT payload_json FROM events WHERE id = sqlc.arg(id);

-- name: LatestConfigApplied :one
SELECT payload_json FROM events WHERE kind = 'config.applied' ORDER BY seq DESC LIMIT 1;

-- name: LatestConfigAppliedEventID :one
-- The config.applied in force: a maintenance trigger's caused_by_event, since
-- no event records the trigger itself.
SELECT id FROM events WHERE kind = 'config.applied' ORDER BY seq DESC LIMIT 1;

-- name: EventCountUpTo :one
-- The live event count up to a backup copy's own maximum seq: its restore
-- check, since a write mid-copy would otherwise go unnoticed.
SELECT count(*) FROM events WHERE seq <= sqlc.arg(max_seq);

-- name: TerminalRunsEndedBefore :many
-- Terminal runs old enough for GC to look at; their own ended_at decides, per
-- retention, whether their raw CLI logs, run dir contents, workspace and temp dir go. The CLI and transcript
-- columns tell whether the run dir may still hold the only copy of a transcript.
SELECT id, run_dir, workspace_path, temp_dir, ended_at, resolved_cli, transcript_path, transcript_sha256 FROM stage_runs
WHERE state IN ('succeeded', 'failed', 'stopped') -- enum: common.v1.json#/$defs/terminal_stage_run_state
  AND ended_at IS NOT NULL AND ended_at < CAST(sqlc.arg(before) AS TEXT)
ORDER BY created_seq;

-- name: RunsOfTasksClosedBefore :many
-- Runs of a task that closed before the given time, for GC's out-ref sweep: a
-- task's own closed_at decides, never a run's own ended_at, since a task
-- closed after its last run's own retention window has already passed still
-- keeps the out ref until its task closes. A run an open resumed task continues from stays, whatever its own
-- task's age: that task's first run checks its output out.
SELECT stage_runs.id FROM stage_runs
JOIN tasks ON tasks.id = stage_runs.task_id
WHERE tasks.closed_at IS NOT NULL AND tasks.closed_at < CAST(sqlc.arg(before) AS TEXT)
  AND NOT EXISTS (SELECT 1 FROM tasks AS resumed
                  WHERE resumed.closed_at IS NULL AND json_extract(resumed.resume_json, '$.run_id') = stage_runs.id)
ORDER BY stage_runs.created_seq;

-- name: TasksClosedBefore :many
-- Tasks that closed before the given time, for GC's input and delivery sweeps: a task's own closed_at decides, as
-- for its out refs. A task without such files has no directory, which the sweep skips.
SELECT tasks.id FROM tasks
WHERE tasks.closed_at IS NOT NULL AND tasks.closed_at < CAST(sqlc.arg(before) AS TEXT)
ORDER BY tasks.seq;

-- name: StageRunInvocationNumbers :many
-- The invocations GC itself recorded for one run: each n names its own raw
-- CLI log pair, inv-<n>.std{out,err}, the only source GC trusts for what a
-- run dir's raw logs may be removed.
SELECT n FROM invocations WHERE stage_run_id = sqlc.arg(stage_run_id) ORDER BY n;

-- name: TranscriptRuns :many
-- Ended runs with a run dir, for the transcript migration: where each one's transcript
-- is recorded now (NULL for a run without one).
SELECT id, run_dir, transcript_path, transcript_sha256, transcript_bytes FROM stage_runs
WHERE state IN ('succeeded', 'failed', 'stopped') -- enum: common.v1.json#/$defs/terminal_stage_run_state
  AND ended_at IS NOT NULL AND run_dir IS NOT NULL
ORDER BY created_seq;

-- name: StageRunStdouts :many
-- The kind, digest and size of each recorded invocation's raw stdout of one run, by n: its
-- object in the transcript store is named by that digest.
SELECT n, kind, stdout_sha256, stdout_bytes FROM invocations WHERE stage_run_id = sqlc.arg(stage_run_id) ORDER BY n;

-- name: SetStageRunTranscriptPath :execrows
-- Points a run's recorded transcript at its store object once the object is written: only
-- while the run still records the path it was read at, and nothing else of it changes.
UPDATE stage_runs SET transcript_path = sqlc.arg(path)
WHERE id = sqlc.arg(id) AND transcript_path = sqlc.arg(was);

-- name: TranscriptNormalizeCandidates :many
-- Ended agent runs with a run dir and at least one recorded invocation, for normalize_transcripts: the CLI each
-- ran, and the normalizer version its normalized transcript has (NULL for a run without one).
SELECT s.id, s.run_dir, s.resolved_cli, s.transcript_normalizer FROM stage_runs s
WHERE s.state IN ('succeeded', 'failed', 'stopped') -- enum: common.v1.json#/$defs/terminal_stage_run_state
  AND s.ended_at IS NOT NULL AND s.run_dir IS NOT NULL AND s.resolved_cli IS NOT NULL
  AND EXISTS (SELECT 1 FROM invocations i WHERE i.stage_run_id = s.id)
ORDER BY s.created_seq;

-- name: SetNormalizedTranscript :execrows
-- Records a run's normalized transcript once its object is written: only on an ended run, which the three columns
-- are written together on and nothing else of it changes.
UPDATE stage_runs SET normalized_sha256 = sqlc.arg(sha256), normalized_bytes = sqlc.arg(bytes),
  transcript_normalizer = sqlc.arg(normalizer)
WHERE id = sqlc.arg(id)
  AND state IN ('succeeded', 'failed', 'stopped'); -- enum: common.v1.json#/$defs/terminal_stage_run_state

-- name: ActiveStageRunCount :one
-- Stage runs a toolchain cache must not be trimmed under: starting, running or stopping
-- (active_stage_run_state minus waiting, which touches no container yet).
SELECT count(*) FROM stage_runs
WHERE state IN ('starting', 'running', 'stopping'); -- enum: common.v1.json#/$defs/active_stage_run_state

-- name: WorkTypeBySHA :one
SELECT declaration_json FROM work_types WHERE sha256 = sqlc.arg(sha256);

-- name: InsertWorkType :exec
-- a declaration already stored under the same digest stays as the earlier config.applied recorded it; the same name
-- and version under another digest violates the unique pair and fails the write.
INSERT INTO work_types (sha256, name, version, declaration_json, applied_event_id)
VALUES (sqlc.arg(sha256), sqlc.arg(name), sqlc.arg(version), sqlc.arg(declaration_json), sqlc.arg(applied_event_id))
ON CONFLICT (sha256) DO NOTHING;

-- name: InsertTask :exec
INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256,
                   priority_class, tier, role, primary_repo, state, current_stage, enqueued_at, enqueue_seq,
                   created_at, updated_at, rerun_of_task_id, notify_on_end, resume_json, model_data_use)
VALUES (sqlc.arg(id), sqlc.arg(seq), sqlc.arg(source_kind), sqlc.arg(source_id), sqlc.arg(idempotency_key),
        sqlc.arg(submit_sha256), sqlc.arg(spec_json), sqlc.arg(title), sqlc.arg(work_type_sha256),
        sqlc.arg(priority_class), sqlc.arg(tier), sqlc.narg(role), sqlc.narg(primary_repo), sqlc.arg(state),
        sqlc.narg(current_stage), CAST(sqlc.arg(enqueued_at) AS TEXT), sqlc.arg(enqueue_seq),
        CAST(sqlc.arg(created_at) AS TEXT), CAST(sqlc.arg(updated_at) AS TEXT), sqlc.narg(rerun_of_task_id),
        sqlc.arg(notify_on_end), sqlc.narg(resume_json), sqlc.narg(model_data_use));

-- name: TaskNotifyOnEnd :one
-- The effective notify_on_end intake recorded for a task, read fresh by
-- appendCommands: a task's own end never changes it after intake.
SELECT notify_on_end FROM tasks WHERE id = sqlc.arg(id);

-- name: ClientResultOutcomes :many
-- The outcome codes of one source's newest ended client-result tasks (a result_schema in the spec), newest
-- first: the failure streak the client_failures alert reads. A cancelled task is no done end and never shows.
SELECT CAST(tasks.outcome_code AS TEXT) AS outcome_code FROM tasks
WHERE tasks.source_kind = sqlc.arg(source_kind) AND tasks.source_id = sqlc.arg(source_id) AND tasks.state = 'done'
  AND json_type(tasks.spec_json, '$.result_schema') = 'object'
ORDER BY tasks.closed_at DESC, tasks.seq DESC LIMIT CAST(sqlc.arg(max_rows) AS INTEGER);

-- name: TaskExists :one
SELECT EXISTS (SELECT 1 FROM tasks WHERE id = sqlc.arg(id)) AS found;

-- name: UpdateTask :execrows
UPDATE tasks
SET state = sqlc.arg(state),
    pending_intent = sqlc.narg(pending_intent),
    outcome_code = sqlc.narg(outcome_code),
    outcome_json = sqlc.narg(outcome_json),
    current_stage = sqlc.narg(current_stage),
    enqueued_at = CAST(sqlc.arg(enqueued_at) AS TEXT),
    enqueue_seq = sqlc.arg(enqueue_seq),
    updated_at = CAST(sqlc.arg(updated_at) AS TEXT),
    closed_at = sqlc.narg(closed_at),
    priority_class = sqlc.arg(priority_class),
    work_type_sha256 = sqlc.arg(work_type_sha256),
    model_data_use = sqlc.narg(model_data_use),
    archived_at = CAST(sqlc.narg(archived_at) AS TEXT)
WHERE id = sqlc.arg(id);

-- name: InsertTaskLabel :exec
INSERT INTO task_labels (task_id, label) VALUES (sqlc.arg(task_id), sqlc.arg(label)) ON CONFLICT DO NOTHING;

-- name: DeleteTaskLabel :exec
DELETE FROM task_labels WHERE task_id = sqlc.arg(task_id) AND label = sqlc.arg(label);

-- name: TaskLabels :many
SELECT label FROM task_labels WHERE task_id = sqlc.arg(task_id) ORDER BY label;

-- name: NextArchivableTask :one
-- The oldest closed task still unarchived whose close is at or before the cutoff: the 30-day rule's next input.
SELECT id FROM tasks
WHERE closed_at IS NOT NULL AND archived_at IS NULL AND closed_at <= CAST(sqlc.arg(cutoff) AS TEXT)
ORDER BY closed_at, seq
LIMIT 1;

-- name: InsertStageRun :exec
INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, retry_after, resumed_from, role,
                        created_at)
VALUES (sqlc.arg(id), sqlc.arg(task_id), sqlc.arg(stage), sqlc.arg(kind), sqlc.arg(attempt), sqlc.arg(state),
        sqlc.arg(created_seq), sqlc.narg(retry_after), sqlc.narg(resumed_from), sqlc.narg(role),
        CAST(sqlc.arg(created_at) AS TEXT));

-- name: UpdateStageRun :execrows
-- The broker reference and the repo lease repo are kept when the aggregate does not carry them: an unresolved
-- request's reference is its adapter's own and the repo id is set only by the admission.
UPDATE stage_runs
SET state = sqlc.arg(state),
    failure_class = sqlc.narg(failure_class),
    failure_signature = sqlc.narg(failure_signature),
    failure_detail = sqlc.narg(failure_detail),
    stop_cause = sqlc.narg(stop_cause),
    resolved_cli = sqlc.narg(resolved_cli),
    resolved_model = sqlc.narg(resolved_model),
    resolved_effort = sqlc.narg(resolved_effort),
    requested_model = sqlc.narg(requested_model),
    account_id = sqlc.narg(account_id),
    route_source = sqlc.narg(route_source),
    repo_lease_repo_id = coalesce(sqlc.narg(repo_lease_repo_id), repo_lease_repo_id),
    repo_lease_fencing_token = sqlc.narg(repo_lease_fencing_token),
    prompt_sha256 = sqlc.narg(prompt_sha256),
    agent_skills_commit = sqlc.narg(agent_skills_commit),
    session_id = sqlc.narg(session_id),
    cli_version = sqlc.narg(cli_version),
    cli_version_untested = sqlc.arg(cli_version_untested),
    faro_version = sqlc.narg(faro_version),
    faro_commit = sqlc.narg(faro_commit),
    unit = sqlc.narg(unit),
    run_dir = sqlc.narg(run_dir),
    workspace_path = sqlc.narg(workspace_path),
    temp_dir = sqlc.narg(temp_dir),
    broker_ref = coalesce(sqlc.narg(broker_ref), broker_ref),
    started_at = sqlc.narg(started_at),
    ended_at = sqlc.narg(ended_at),
    running_s = sqlc.arg(running_s),
    transcript_path = sqlc.narg(transcript_path),
    transcript_sha256 = sqlc.narg(transcript_sha256),
    transcript_bytes = sqlc.narg(transcript_bytes),
    transcript_offset_start = sqlc.narg(transcript_offset_start),
    transcript_offset_end = sqlc.narg(transcript_offset_end),
    result_schema = sqlc.narg(result_schema),
    result_json = sqlc.narg(result_json),
    routing_key = sqlc.narg(routing_key),
    tree_sha = sqlc.narg(tree_sha),
    output_json = sqlc.narg(output_json),
    partial_output_json = sqlc.narg(partial_output_json),
    limit_windows_json = coalesce(sqlc.narg(limit_windows_json), limit_windows_json),
    landing_batch = sqlc.narg(landing_batch)
WHERE id = sqlc.arg(id);

-- name: SetStageRunProcess :execrows
UPDATE stage_runs
SET pid = sqlc.narg(pid), pid_start_time = sqlc.narg(pid_start_time), boot_id = sqlc.narg(boot_id)
WHERE id = sqlc.arg(id);

-- name: InsertInvocation :exec
INSERT INTO invocations (stage_run_id, n, kind, session_id, started_at, ended_at, exit_code, terminal_event,
                         model_reported, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
                         reasoning_tokens, cost_usd, reported_total_cost_usd, usage_partial, stdout_sha256,
                         stdout_bytes, stderr_sha256, stderr_bytes, event_id)
VALUES (sqlc.arg(stage_run_id), sqlc.arg(n), sqlc.arg(kind), sqlc.narg(session_id),
        CAST(sqlc.arg(started_at) AS TEXT), sqlc.narg(ended_at), sqlc.narg(exit_code), sqlc.arg(terminal_event),
        sqlc.narg(model_reported), sqlc.arg(input_tokens), sqlc.arg(output_tokens), sqlc.arg(cache_read_tokens),
        sqlc.arg(cache_write_tokens), sqlc.narg(reasoning_tokens), sqlc.narg(cost_usd),
        sqlc.narg(reported_total_cost_usd), sqlc.arg(usage_partial),
        sqlc.arg(stdout_sha256), sqlc.arg(stdout_bytes), sqlc.arg(stderr_sha256), sqlc.arg(stderr_bytes),
        sqlc.arg(event_id));

-- name: InsertGate :exec
INSERT INTO gates (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline,
                   allowed_actors_json, context_json, opened_event_id, opened_at, notes_json)
VALUES (sqlc.arg(id), sqlc.arg(task_id), sqlc.narg(stage_run_id), sqlc.arg(kind), sqlc.arg(state),
        sqlc.arg(question), sqlc.arg(options_json), sqlc.arg(default_option), sqlc.narg(deadline),
        sqlc.arg(allowed_actors_json), sqlc.arg(context_json), sqlc.arg(opened_event_id),
        CAST(sqlc.arg(opened_at) AS TEXT), sqlc.arg(notes_json));

-- name: UpdateGate :execrows
UPDATE gates
SET state = sqlc.arg(state),
    answer_option = sqlc.narg(answer_option),
    answer_actor_kind = sqlc.narg(answer_actor_kind),
    answer_actor_id = sqlc.narg(answer_actor_id),
    answer_reason = sqlc.narg(answer_reason),
    answer_event_id = sqlc.narg(answer_event_id),
    closed_at = sqlc.narg(closed_at),
    notes_json = sqlc.arg(notes_json)
WHERE id = sqlc.arg(id);

-- name: GateTaskID :one
SELECT task_id FROM gates WHERE id = sqlc.arg(id);

-- name: InsertCommand :exec
INSERT INTO outbox (id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, created_at, not_before)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.narg(task_id), sqlc.narg(stage_run_id), sqlc.arg(caused_by_event),
        sqlc.arg(payload_json), 'pending', CAST(sqlc.arg(created_at) AS TEXT), sqlc.narg(not_before));

-- name: GetCommand :one
SELECT kind, state, attempts, task_id, stage_run_id, payload_json FROM outbox WHERE id = sqlc.arg(id);

-- name: OpenOperatorMaintenanceCommand :one
-- The oldest open (pending or dispatched) run_maintenance row an operator
-- queued of kind: a trigger reuses it instead of queuing another while it
-- stays open. A row an older binary's scheduler left (trigger schedule) is
-- never returned.
SELECT id, state, created_at FROM outbox
WHERE kind = 'run_maintenance' AND state IN ('pending', 'dispatched') -- enum: local
  AND json_extract(payload_json, '$.kind') = sqlc.arg(kind)
  AND json_extract(payload_json, '$.trigger') = 'operator'
ORDER BY seq LIMIT 1;

-- name: FinishCommand :execrows
-- Fenced on the reported attempt: only the current open attempt can close its command.
UPDATE outbox
SET state = sqlc.arg(state), done_at = CAST(sqlc.arg(now) AS TEXT), result_event_id = sqlc.arg(result_event_id)
WHERE id = sqlc.arg(id) AND attempts = sqlc.arg(attempts) AND state IN ('pending', 'dispatched'); -- enum: local

-- name: InsertSwitch :exec
INSERT INTO switches (id, kind, subject, value_int, cause, actor_kind, actor_id, reason, created_at, expires_at, set_event_id)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.arg(subject), sqlc.narg(value_int), sqlc.arg(cause), sqlc.arg(actor_kind),
        sqlc.arg(actor_id), sqlc.arg(reason), CAST(sqlc.arg(created_at) AS TEXT), sqlc.narg(expires_at),
        sqlc.arg(set_event_id));

-- name: SupersedeSwitch :execrows
UPDATE switches SET superseded_at = CAST(sqlc.arg(now) AS TEXT) WHERE id = sqlc.arg(id) AND superseded_at IS NULL;

-- name: BrokerRun :one
-- One run's capacity columns, its task seq, its start_job (id, attempts, payload), whether a stop was requested and
-- whether its unit was recorded quiet.
SELECT s.id, s.task_id, t.seq AS task_seq, s.state, s.started_at, s.broker_ref, s.broker_pending, s.broker_status, s.broker_reason,
       s.broker_version, s.broker_settled, s.broker_waited_ms, s.broker_usage,
       o.id AS start_command_id, o.attempts AS start_attempts, o.payload_json AS start_payload_json,
       EXISTS (SELECT 1 FROM outbox x WHERE x.stage_run_id = s.id AND x.kind = 'stop_job') AS stop_requested,
       EXISTS (SELECT 1 FROM events q WHERE q.stage_run_id = s.id AND q.kind = 'stage_run.unit_quiesced'
               AND NOT EXISTS (SELECT 1 FROM events r
                               WHERE r.causation_id = q.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected')
       ) AS quiesced
FROM stage_runs s JOIN tasks t ON t.id = s.task_id
LEFT JOIN outbox o ON o.stage_run_id = s.id AND o.kind = 'start_job'
WHERE s.id = sqlc.arg(id);

-- name: BrokerWork :many
-- Runs a capacity pass has to look at: a claimed start whose reservation is unsettled and either known, possibly
-- requested, or still to be requested.
-- Driven from the stage_runs_broker_work partial index, whose predicate this repeats, so the pass reads the open runs
-- and never the outbox's history.
SELECT s.id FROM stage_runs s
WHERE s.broker_settled = 0
  AND (s.broker_ref IS NOT NULL OR s.broker_pending = 1 OR s.state IN ('starting', 'running')) -- enum: local
  AND EXISTS (SELECT 1 FROM outbox o WHERE o.stage_run_id = s.id AND o.kind = 'start_job' AND o.attempts > 0)
ORDER BY s.created_seq;

-- name: EndedJobRuns :many
-- Runs that are over and had a start_job, so may have a run directory: those a restart checks for a manifest that
-- never reached their end.
SELECT s.id FROM stage_runs s JOIN outbox o ON o.stage_run_id = s.id AND o.kind = 'start_job'
WHERE s.state IN ('succeeded', 'failed', 'stopped') -- enum: local
ORDER BY s.created_seq;

-- name: EndedRwMainWorkspaces :many
-- Ended runs whose start_job asked for a read-write main workspace and whose release has not failed for good, with the
-- paths a release removes: the run's own recorded workspace and temp dir (a run that ended before it started
-- recorded none, so its workspace is the one its start_job assigned). Only these fields are read from the stored
-- document: it is frozen evidence of the version that wrote it, never validated again. A path it lacks is empty.
SELECT s.id AS id,
  CAST(COALESCE(s.workspace_path, json_extract(o.payload_json, '$.job.paths.workspace'), '') AS TEXT) AS workspace,
  s.temp_dir AS temp_dir,
  CAST(COALESCE(json_extract(o.payload_json, '$.job.paths.temp_root'), '') AS TEXT) AS temp_root
FROM stage_runs s JOIN outbox o ON o.stage_run_id = s.id AND o.kind = 'start_job'
WHERE s.state IN ('succeeded', 'failed', 'stopped') -- enum: local
  AND s.release_failed IS NULL
  AND json_extract(o.payload_json, '$.job.workspace_kind') = 'rw-main'
ORDER BY s.created_seq;

-- name: SetReleaseFailed :exec
-- The run's release failed for good: it is not offered again, and its directories are left to GC.
UPDATE stage_runs SET release_failed = sqlc.arg(error)
WHERE id = sqlc.arg(id) AND release_failed IS NULL;

-- name: ObservedBrokerRefs :many
-- This run's capacity observations that were not rejected, oldest first, each with its (generation, version) and
-- reference. One that is not newer than every one before it was ignored.
SELECT CAST(json_extract(e.payload_json, '$.generation') AS INTEGER) AS generation,
       CAST(json_extract(e.payload_json, '$.capacity.version') AS INTEGER) AS version,
       CAST(json_extract(e.payload_json, '$.capacity.ref') AS TEXT) AS broker_ref
FROM events e
WHERE e.stage_run_id = sqlc.arg(stage_run_id) AND e.kind = 'stage_run.capacity_observed'
  AND NOT EXISTS (SELECT 1 FROM events r
                  WHERE r.causation_id = e.id AND r.causation_kind = 'event' AND r.kind = 'event.rejected')
ORDER BY e.seq;

-- name: SettleRefusedRequest :execrows
-- the broker refused the run's request for good and holds nothing: the reference stays as it was sent, and no
-- capacity pass looks at the run again.
UPDATE stage_runs SET broker_pending = 0, broker_settled = 1
WHERE id = sqlc.arg(id) AND broker_status IS NULL;

-- name: SetBrokerPending :execrows
-- marks, before the request is sent, that a run may hold a reservation faro has no reference to; or clears the mark.
UPDATE stage_runs SET broker_pending = sqlc.arg(pending) WHERE id = sqlc.arg(id);

-- name: SwapBrokerRef :execrows
-- an adapter binds, moves or clears its reference while no observation of the run has been accepted, fenced on the
-- reference it read.
UPDATE stage_runs SET broker_ref = sqlc.narg(broker_ref)
WHERE id = sqlc.arg(id) AND broker_ref IS sqlc.narg(previous);

-- name: RebindBrokerInstance :execrows
-- a restarted broker writes later events under a new instance. Runs before every AdvanceBrokerCursor, in its
-- transaction, fenced on the whole (instance, seq) pair the subscriber observed.
UPDATE broker_cursor
SET instance_id = sqlc.arg(instance_id)
WHERE host_id = sqlc.arg(host_id)
  AND instance_id = sqlc.arg(previous_instance_id)
  AND seq = sqlc.arg(previous_seq);

-- name: InsertAlert :exec
INSERT INTO alerts (id, kind, subject, severity, raised_event_id)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.arg(subject), sqlc.arg(severity), sqlc.arg(raised_event_id));

-- name: ClearAlert :execrows
UPDATE alerts SET cleared_event_id = sqlc.arg(cleared_event_id) WHERE id = sqlc.arg(id) AND cleared_event_id IS NULL;

-- name: InsertQuotaObservation :exec
-- One window of an account as its CLI reported it: observed at an ended run's end (source turn, with the run) or
-- at a usage probe's answer (source probe, no run).
INSERT INTO quota_observations (account_id, pool, window_name, status, used_pct, resets_at, observed_at, source, stage_run_id)
VALUES (sqlc.arg(account_id), sqlc.arg(pool), sqlc.arg(window_name), sqlc.narg(status), sqlc.narg(used_pct),
        sqlc.narg(resets_at), sqlc.arg(observed_at), sqlc.arg(source), sqlc.narg(stage_run_id));

-- name: UpsertQuotaWindow :exec
-- The window's current state is its newest observation: an older one (a run that ended earlier but is imported
-- later) leaves it alone.
INSERT INTO quota_windows (account_id, pool, window_name, status, used_pct, resets_at, observed_at, source, stage_run_id)
VALUES (sqlc.arg(account_id), sqlc.arg(pool), sqlc.arg(window_name), sqlc.narg(status), sqlc.narg(used_pct),
        sqlc.narg(resets_at), sqlc.arg(observed_at), sqlc.arg(source), sqlc.narg(stage_run_id))
ON CONFLICT (account_id, pool, window_name) DO UPDATE SET
  status = excluded.status, used_pct = excluded.used_pct, resets_at = excluded.resets_at,
  observed_at = excluded.observed_at, source = excluded.source, stage_run_id = excluded.stage_run_id
WHERE excluded.observed_at >= quota_windows.observed_at;

-- name: StrandedSince :one
-- When the stranded condition began, empty while it does not hold.
SELECT CAST(coalesce(min(since), '') AS TEXT) AS since FROM stranded_since;

-- name: SetStrandedSince :exec
-- The start is written once: a later call while the condition holds leaves it.
INSERT INTO stranded_since (id, since) VALUES (1, sqlc.arg(since)) ON CONFLICT (id) DO NOTHING;

-- name: ClearStrandedSince :exec
DELETE FROM stranded_since;

-- name: HasOpenGateOnRun :one
-- Whether the run's task holds an open gate on this run: the owner may still inspect its workspace.
SELECT EXISTS (SELECT 1 FROM gates WHERE stage_run_id = sqlc.arg(stage_run_id) AND state = 'open') AS has_open; -- enum: local

-- name: AccountObservedAt :one
-- When the newest usage window of an account was observed, empty when none ever was.
SELECT CAST(coalesce(max(observed_at), '') AS TEXT) AS observed_at FROM quota_windows WHERE account_id = sqlc.arg(account_id);

-- name: FirstConfigAppliedAt :one
-- When faro first applied a config: the moment an account never observed became unknown to it.
SELECT CAST(coalesce(min(ts), '') AS TEXT) AS applied_at FROM events WHERE kind = 'config.applied';

-- name: AccountProbes :one
-- The probes an account's label names: when the newest was submitted (empty when none) and whether one is still open.
SELECT CAST(coalesce(max(t.created_at), '') AS TEXT) AS last_at,
       CAST(coalesce(max(t.state NOT IN ('done', 'cancelled')), 0) AS INTEGER) AS open
FROM tasks t JOIN task_labels l ON l.task_id = t.id
WHERE l.label = sqlc.arg(label);
