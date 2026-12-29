-- Task 113168: the owner's screen reads these once per 10 s poll. Without them its cost grows with the history: each
-- account's latest windows, the next retry, the task list of one state, the 7-day usage window and health's three
-- history probes.
CREATE INDEX stage_runs_windows ON stage_runs (account_id, created_seq) WHERE limit_windows_json IS NOT NULL;
CREATE INDEX stage_runs_retry ON stage_runs (retry_after) WHERE state = 'waiting'; -- enum: local
CREATE INDEX tasks_state_seq ON tasks (state, seq, archived_at);
CREATE INDEX invocations_ended ON invocations (ended_at) WHERE ended_at IS NOT NULL;
CREATE INDEX events_rejected ON events (causation_id) WHERE kind = 'event.rejected';
CREATE INDEX events_command_finished ON events (kind, json_extract(payload_json, '$.kind'), seq) WHERE kind = 'command.finished';
CREATE INDEX events_broker_imported ON events (kind, ts) WHERE kind = 'broker.event_imported';
