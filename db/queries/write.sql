-- Engine writer queries (step 6). Each runs inside the single writer's BEGIN IMMEDIATE transaction (NFR-9, D-114).
-- sqlc (engine: sqlite). Timestamps arrive in the canonical 30-char UTC form (D-116).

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

-- name: WorkTypeBySHA :one
SELECT declaration_json FROM work_types WHERE sha256 = sqlc.arg(sha256);

-- name: InsertTask :exec
INSERT INTO tasks (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256,
                   priority_class, tier, role, primary_repo, state, current_stage, enqueued_at, enqueue_seq,
                   created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(seq), sqlc.arg(source_kind), sqlc.arg(source_id), sqlc.arg(idempotency_key),
        sqlc.arg(submit_sha256), sqlc.arg(spec_json), sqlc.arg(title), sqlc.arg(work_type_sha256),
        sqlc.arg(priority_class), sqlc.arg(tier), sqlc.narg(role), sqlc.narg(primary_repo), sqlc.arg(state),
        sqlc.narg(current_stage), CAST(sqlc.arg(enqueued_at) AS TEXT), sqlc.arg(enqueue_seq),
        CAST(sqlc.arg(created_at) AS TEXT), CAST(sqlc.arg(updated_at) AS TEXT));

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
    closed_at = sqlc.narg(closed_at)
WHERE id = sqlc.arg(id);

-- name: InsertStageRun :exec
INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, retry_after, resumed_from, role,
                        created_at)
VALUES (sqlc.arg(id), sqlc.arg(task_id), sqlc.arg(stage), sqlc.arg(kind), sqlc.arg(attempt), sqlc.arg(state),
        sqlc.arg(created_seq), sqlc.narg(retry_after), sqlc.narg(resumed_from), sqlc.narg(role),
        CAST(sqlc.arg(created_at) AS TEXT));

-- name: UpdateStageRun :execrows
-- The hostres identity and the repo lease repo are kept when the aggregate does not carry them: the submit intent is
-- the engine's own column group and the repo id is set only by the admission.
UPDATE stage_runs
SET state = sqlc.arg(state),
    failure_class = sqlc.narg(failure_class),
    failure_signature = sqlc.narg(failure_signature),
    stop_cause = sqlc.narg(stop_cause),
    resolved_cli = sqlc.narg(resolved_cli),
    resolved_model = sqlc.narg(resolved_model),
    resolved_effort = sqlc.narg(resolved_effort),
    account_id = sqlc.narg(account_id),
    route_source = sqlc.narg(route_source),
    repo_lease_repo_id = coalesce(sqlc.narg(repo_lease_repo_id), repo_lease_repo_id),
    repo_lease_fencing_token = sqlc.narg(repo_lease_fencing_token),
    prompt_sha256 = sqlc.narg(prompt_sha256),
    agent_skills_commit = sqlc.narg(agent_skills_commit),
    session_id = sqlc.narg(session_id),
    cli_version = sqlc.narg(cli_version),
    cli_version_untested = sqlc.arg(cli_version_untested),
    unit = sqlc.narg(unit),
    run_dir = sqlc.narg(run_dir),
    workspace_path = sqlc.narg(workspace_path),
    temp_dir = sqlc.narg(temp_dir),
    hostres_session_id = coalesce(sqlc.narg(hostres_session_id), hostres_session_id),
    hostres_request_id = coalesce(sqlc.narg(hostres_request_id), hostres_request_id),
    hostres_lease_id = coalesce(sqlc.narg(hostres_lease_id), hostres_lease_id),
    hostres_lease_seq = coalesce(sqlc.narg(hostres_lease_seq), hostres_lease_seq),
    hostres_slice = coalesce(sqlc.narg(hostres_slice), hostres_slice),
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
    tree_sha = sqlc.narg(tree_sha)
WHERE id = sqlc.arg(id);

-- name: SetStageRunProcess :execrows
UPDATE stage_runs
SET pid = sqlc.narg(pid), pid_start_time = sqlc.narg(pid_start_time), boot_id = sqlc.narg(boot_id)
WHERE id = sqlc.arg(id);

-- name: InsertInvocation :exec
INSERT INTO invocations (stage_run_id, n, kind, session_id, started_at, ended_at, exit_code, terminal_event,
                         model_reported, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
                         reasoning_tokens, cost_usd, usage_partial, stdout_sha256, stdout_bytes, stderr_sha256,
                         stderr_bytes, event_id)
VALUES (sqlc.arg(stage_run_id), sqlc.arg(n), sqlc.arg(kind), sqlc.narg(session_id),
        CAST(sqlc.arg(started_at) AS TEXT), sqlc.narg(ended_at), sqlc.narg(exit_code), sqlc.arg(terminal_event),
        sqlc.narg(model_reported), sqlc.arg(input_tokens), sqlc.arg(output_tokens), sqlc.arg(cache_read_tokens),
        sqlc.arg(cache_write_tokens), sqlc.narg(reasoning_tokens), sqlc.narg(cost_usd), sqlc.arg(usage_partial),
        sqlc.arg(stdout_sha256), sqlc.arg(stdout_bytes), sqlc.arg(stderr_sha256), sqlc.arg(stderr_bytes),
        sqlc.arg(event_id));

-- name: InsertGate :exec
INSERT INTO gates (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline,
                   allow_dima, allow_randy, context_json, opened_event_id, opened_at)
VALUES (sqlc.arg(id), sqlc.arg(task_id), sqlc.narg(stage_run_id), sqlc.arg(kind), sqlc.arg(state),
        sqlc.arg(question), sqlc.arg(options_json), sqlc.arg(default_option), sqlc.narg(deadline),
        sqlc.arg(allow_dima), sqlc.arg(allow_randy), sqlc.arg(context_json), sqlc.arg(opened_event_id),
        CAST(sqlc.arg(opened_at) AS TEXT));

-- name: UpdateGate :execrows
UPDATE gates
SET state = sqlc.arg(state),
    answer_option = sqlc.narg(answer_option),
    answer_actor_kind = sqlc.narg(answer_actor_kind),
    answer_actor_id = sqlc.narg(answer_actor_id),
    answer_reason = sqlc.narg(answer_reason),
    answer_event_id = sqlc.narg(answer_event_id),
    closed_at = sqlc.narg(closed_at)
WHERE id = sqlc.arg(id);

-- name: GateTaskID :one
SELECT task_id FROM gates WHERE id = sqlc.arg(id);

-- name: InsertCommand :exec
INSERT INTO outbox (id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, created_at, not_before)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.narg(task_id), sqlc.narg(stage_run_id), sqlc.arg(caused_by_event),
        sqlc.arg(payload_json), 'pending', CAST(sqlc.arg(created_at) AS TEXT), sqlc.narg(not_before));

-- name: GetCommand :one
SELECT kind, state, attempts, task_id, stage_run_id, payload_json FROM outbox WHERE id = sqlc.arg(id);

-- name: FinishCommand :execrows
-- Fenced on the reported attempt: only the current open attempt can close its command.
UPDATE outbox
SET state = sqlc.arg(state), done_at = CAST(sqlc.arg(now) AS TEXT), result_event_id = sqlc.arg(result_event_id)
WHERE id = sqlc.arg(id) AND attempts = sqlc.arg(attempts) AND state IN ('pending', 'dispatched'); -- enum: local

-- name: InsertSwitch :exec
INSERT INTO switches (id, kind, value_int, cause, actor_kind, actor_id, reason, created_at, expires_at, set_event_id)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.narg(value_int), sqlc.arg(cause), sqlc.arg(actor_kind),
        sqlc.arg(actor_id), sqlc.arg(reason), CAST(sqlc.arg(created_at) AS TEXT), sqlc.narg(expires_at),
        sqlc.arg(set_event_id));

-- name: SupersedeSwitch :execrows
UPDATE switches SET superseded_at = CAST(sqlc.arg(now) AS TEXT) WHERE id = sqlc.arg(id) AND superseded_at IS NULL;

-- name: HostresRun :one
-- Step 7: one run's hostres identity and stored view, its start_job payload, and whether a stop was requested.
SELECT s.id, s.task_id, s.state, s.hostres_session_id, s.hostres_request_id, s.hostres_lease_id, s.lease_json,
       s.lease_gen, o.payload_json AS start_payload_json,
       EXISTS (SELECT 1 FROM outbox x WHERE x.stage_run_id = s.id AND x.kind = 'stop_job') AS stop_requested
FROM stage_runs s LEFT JOIN outbox o ON o.stage_run_id = s.id AND o.kind = 'start_job'
WHERE s.id = sqlc.arg(id);

-- name: UnresolvedHostresRuns :many
-- FR-108: persisted submit intents whose lease is not yet recorded.
SELECT id FROM stage_runs WHERE hostres_request_id IS NOT NULL AND hostres_lease_id IS NULL ORDER BY created_seq;

-- name: HostresRunByLease :one
SELECT id FROM stage_runs WHERE hostres_lease_id = sqlc.arg(lease_id) ORDER BY created_seq DESC LIMIT 1;

-- name: SetHostresIntent :execrows
-- FR-99: binds, rebinds or clears the submit intent of a run with no recorded lease.
UPDATE stage_runs
SET hostres_session_id = sqlc.narg(session_id), hostres_request_id = sqlc.narg(request_id)
WHERE id = sqlc.arg(id) AND hostres_lease_id IS NULL;

-- name: RebindHostresInstance :execrows
-- G-13: a restarted daemon writes later events under a new instance. Runs before every AdvanceHostresCursor, in its
-- transaction, fenced on the whole (instance, seq) pair the subscriber observed.
UPDATE hostres_cursor
SET instance_id = sqlc.arg(instance_id)
WHERE host_id = sqlc.arg(host_id)
  AND history_gen = sqlc.arg(history_gen)
  AND instance_id = sqlc.arg(previous_instance_id)
  AND seq = sqlc.arg(previous_seq);

-- name: ReferencedHostresSessions :many
-- FR-108: sessions whose secret is still needed: an unreconciled intent, an open lease (the OpenLeases predicate), or
-- a view not yet re-read in the history being rescanned.
SELECT DISTINCT s.hostres_session_id FROM stage_runs s
WHERE s.hostres_session_id IS NOT NULL
  AND ((s.hostres_request_id IS NOT NULL AND s.hostres_lease_id IS NULL)
    OR (s.hostres_lease_id IS NOT NULL
        AND (s.lease_json IS NULL OR json_extract(s.lease_json, '$.state') IN ('queued', 'granted', 'draining'))) -- enum: local
    OR EXISTS (SELECT 1 FROM hostres_cursor c WHERE c.rescan_needed = 1 AND s.lease_gen < c.history_gen));

-- name: InsertAlert :exec
INSERT INTO alerts (id, kind, subject, severity, raised_event_id)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.arg(subject), sqlc.arg(severity), sqlc.arg(raised_event_id));

-- name: ClearAlert :execrows
UPDATE alerts SET cleared_event_id = sqlc.arg(cleared_event_id) WHERE id = sqlc.arg(id) AND cleared_event_id IS NULL;
