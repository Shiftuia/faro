-- faro schema, phase 4 (dev.repo on faro). Generated layout, hand-reviewed; see docs/db.md.
-- phase: F4
-- Rules: one writer (the engine). Every enum column has a CHECK whose `-- enum:` marker names the schema enum it
-- mirrors at this phase (scripts/validate_contracts.py compares them; `local` = a DB-only state set). JSON columns hold
-- schema-validated payloads only, each with a `schema:` comment and json_valid(). No LIKE/GLOB/regex: string checks use
-- length/substr/instr. Ids are UUIDv7 text (36); order is the writer-assigned integer seq (ADR-0001 §2).
-- Widening a CHECK needs a table rebuild in SQLite (no ALTER CONSTRAINT): the documented 12-step procedure with
-- foreign keys off, inside one explicit transaction; goose takes a backup first (FR-82). Forward-only.
-- +goose NO TRANSACTION

-- +goose Up
PRAGMA foreign_keys = OFF;
BEGIN;

-- events: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE events__new (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  id               TEXT NOT NULL UNIQUE CHECK (length(id) = 36),
  ts               TEXT NOT NULL CHECK (substr(ts, -1) = 'Z' AND length(ts) BETWEEN 20 AND 35),
  kind             TEXT NOT NULL CHECK (kind IN ('task.submitted', 'task.edited', 'task.released', 'task.parked', 'task.cancelled', 'task.claimed',
                     'dep.linked', 'dep.unlinked', 'dep.failed', 'comment.added', 'gate.answered', 'switch.set',
                     'switch.cleared', 'stage_run.admitted', 'stage_run.started', 'stage_run.succeeded',
                     'stage_run.failed', 'stage_run.stopped', 'command.completed', 'command.failed', 'timer.fired',
                     'config.applied', 'alert.raised', 'alert.cleared', 'task.state_changed', 'stage_run.created',
                     'stage_run.stop_requested', 'gate.opened', 'gate.reminded', 'gate.resolved', 'gate.cancelled',
                     'switch.expired', 'event.rejected', 'task.held', 'stage_run.session', 'checks.rerun_allowed',
                     'quota.reading', 'self_deploy.verified', 'self_deploy.rolled_back', 'account_block.set',
                     'account_block.cleared')), -- enum: event.v1.json#/$defs/kind
  task_id          TEXT,
  stage_run_id     TEXT,
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  causation_id     TEXT,
  causation_kind   TEXT CHECK (causation_kind IN ('event', 'command')), -- enum: event.v1.json#/properties/causation_kind/anyOf/0
  causation_attempt INTEGER CHECK (causation_attempt >= 1),
  idempotency_key  TEXT,
  payload_json     TEXT NOT NULL CHECK (json_valid(payload_json)), -- schema: faro/event.v1#/$defs/payload/<kind with dots as underscores>
  CHECK ((causation_id IS NULL) = (causation_kind IS NULL)),
  CHECK ((causation_kind = 'command') = (causation_attempt IS NOT NULL)),
  CHECK (causation_id IS NOT NULL OR actor_kind IN ('dima', 'randy', 'external', 'system')) -- enum: local
) STRICT;
INSERT INTO events__new (seq, id, ts, kind, task_id, stage_run_id, actor_kind, actor_id, causation_id, causation_kind, causation_attempt, idempotency_key, payload_json) SELECT seq, id, ts, kind, task_id, stage_run_id, actor_kind, actor_id, causation_id, causation_kind, causation_attempt, idempotency_key, payload_json FROM events;
DROP TABLE events;
ALTER TABLE events__new RENAME TO events;
CREATE UNIQUE INDEX events_actor_idem ON events (actor_kind, actor_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX events_command_result ON events (causation_id, kind, causation_attempt) WHERE causation_kind = 'command';
CREATE INDEX events_task ON events (task_id, seq) WHERE task_id IS NOT NULL;
CREATE INDEX events_stage_run ON events (stage_run_id, seq) WHERE stage_run_id IS NOT NULL;
CREATE INDEX events_kind ON events (kind, seq);

-- outbox: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE outbox__new (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  id               TEXT NOT NULL UNIQUE CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('start_job', 'stop_job', 'remove_workspace', 'run_maintenance', 'send_notification',
                     'fetch_quota', 'self_deploy')), -- enum: command.v1.json#/$defs/kind
  task_id          TEXT REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  caused_by_event  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  payload_json     TEXT NOT NULL CHECK (json_valid(payload_json)), -- schema: faro/command.v1#/$defs/payload/<kind>
  state            TEXT NOT NULL CHECK (state IN ('pending', 'dispatched', 'done', 'failed', 'cancelled')), -- enum: local
  attempts         INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  dispatched_at    TEXT,
  done_at          TEXT,
  result_event_id  TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cancelled_by_event TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state IN ('done', 'failed', 'cancelled')) = (done_at IS NOT NULL)), -- enum: local
  CHECK ((state = 'cancelled') = (cancelled_by_event IS NOT NULL))
) STRICT;
INSERT INTO outbox__new (seq, id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, attempts, created_at, dispatched_at, done_at, result_event_id, cancelled_by_event) SELECT seq, id, kind, task_id, stage_run_id, caused_by_event, payload_json, state, attempts, created_at, dispatched_at, done_at, result_event_id, cancelled_by_event FROM outbox;
DROP TABLE outbox;
ALTER TABLE outbox__new RENAME TO outbox;
CREATE INDEX outbox_open_run ON outbox (stage_run_id, seq) WHERE state IN ('pending', 'dispatched'); -- enum: local
CREATE INDEX outbox_open ON outbox (seq) WHERE state IN ('pending', 'dispatched'); -- enum: local

-- tasks: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE tasks__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  seq              INTEGER NOT NULL UNIQUE CHECK (seq >= 1),
  source_kind      TEXT NOT NULL CHECK (source_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  source_id        TEXT NOT NULL,
  idempotency_key  TEXT NOT NULL,
  payload_sha256   TEXT NOT NULL CHECK (length(payload_sha256) = 64),
  spec_json        TEXT NOT NULL CHECK (json_valid(spec_json)), -- schema: faro/task-spec.v1
  title            TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  work_type_sha256 TEXT NOT NULL REFERENCES work_types (sha256),
  priority_class   TEXT NOT NULL CHECK (priority_class IN ('p1', 'p2', 'p3')), -- enum: common.v1.json#/$defs/priority_class
  tier             TEXT NOT NULL CHECK (tier IN ('S', 'M', 'L')), -- enum: common.v1.json#/$defs/tier
  role             TEXT,
  exclusive        INTEGER NOT NULL DEFAULT 0 CHECK (exclusive IN (0, 1)),
  pin_cli          TEXT CHECK (pin_cli IN ('claude', 'codex', 'agy')), -- enum: common.v1.json#/$defs/cli
  pin_model        TEXT,
  pin_effort       TEXT CHECK (pin_effort IN ('low', 'medium', 'high', 'xhigh', 'max', 'minimal')), -- enum: common.v1.json#/$defs/effort
  state            TEXT NOT NULL CHECK (state IN ('draft', 'queued', 'running', 'blocked', 'done', 'cancelled', 'held', 'failed')), -- enum: common.v1.json#/$defs/task_state
  pending_intent   TEXT CHECK (pending_intent IN ('cancel', 'hold')), -- enum: common.v1.json#/$defs/pending_intent
  outcome_code     TEXT CHECK (outcome_code IN ('delivered', 'cancelled', 'landed', 'deployed', 'no_change', 'rolled_back', 'rejected')), -- enum: common.v1.json#/$defs/outcome_code
  outcome_json     TEXT CHECK (json_valid(outcome_json)), -- schema: faro/common.v1#/$defs/outcome
  current_stage    TEXT,
  enqueued_at      TEXT,
  enqueue_seq      INTEGER CHECK (enqueue_seq >= 1),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  updated_at       TEXT NOT NULL CHECK (substr(updated_at, -1) = 'Z' AND length(updated_at) BETWEEN 20 AND 35),
  closed_at        TEXT,
  UNIQUE (source_kind, source_id, idempotency_key),
  CHECK ((state IN ('done', 'cancelled', 'failed')) = (closed_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((state IN ('done', 'cancelled', 'failed')) = (outcome_code IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((outcome_code IS NULL) = (outcome_json IS NULL)),
  CHECK ((enqueued_at IS NULL) = (enqueue_seq IS NULL)),
  CHECK (state IN ('draft', 'cancelled') OR enqueue_seq IS NOT NULL), -- enum: local
  CHECK (pin_model IS NULL OR pin_cli IS NOT NULL)
) STRICT;
INSERT INTO tasks__new (id, seq, source_kind, source_id, idempotency_key, payload_sha256, spec_json, title, work_type_sha256, priority_class, tier, role, state, pending_intent, outcome_code, outcome_json, current_stage, enqueued_at, enqueue_seq, created_at, updated_at, closed_at) SELECT id, seq, source_kind, source_id, idempotency_key, payload_sha256, spec_json, title, work_type_sha256, priority_class, tier, role, state, pending_intent, outcome_code, outcome_json, current_stage, enqueued_at, enqueue_seq, created_at, updated_at, closed_at FROM tasks;
DROP TABLE tasks;
ALTER TABLE tasks__new RENAME TO tasks;
CREATE INDEX tasks_queue ON tasks (priority_class, enqueue_seq) WHERE state = 'queued';
CREATE INDEX tasks_state ON tasks (state, updated_at);
CREATE INDEX tasks_closed ON tasks (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX tasks_work_type ON tasks (work_type_sha256, state);

-- task_comments: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE task_comments__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('note', 'answer', 'steer')), -- enum: common.v1.json#/$defs/comment_kind
  body             TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 16384),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  event_id         TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  delivered_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK (kind <> 'steer' OR actor_kind IN ('dima', 'randy')), -- enum: local
  CHECK (kind = 'steer' OR delivered_event_id IS NULL)
) STRICT;
INSERT INTO task_comments__new (id, task_id, actor_kind, actor_id, kind, body, created_at, event_id) SELECT id, task_id, actor_kind, actor_id, kind, body, created_at, event_id FROM task_comments;
DROP TABLE task_comments;
ALTER TABLE task_comments__new RENAME TO task_comments;
CREATE INDEX task_comments_task ON task_comments (task_id, created_at);
CREATE INDEX task_comments_undelivered ON task_comments (task_id) WHERE kind = 'steer' AND delivered_event_id IS NULL;

-- stage_runs: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE stage_runs__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage            TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('execute', 'deliver', 'plan', 'checks', 'review', 'integrate', 'deploy', 'verify')), -- enum: common.v1.json#/$defs/stage_kind
  attempt          INTEGER NOT NULL CHECK (attempt >= 1),
  state            TEXT NOT NULL CHECK (state IN ('waiting', 'starting', 'running', 'stopping', 'succeeded', 'failed', 'stopped')), -- enum: common.v1.json#/$defs/stage_run_state
  created_seq      INTEGER NOT NULL UNIQUE CHECK (created_seq >= 1),
  failure_class    TEXT CHECK (failure_class IN ('limit', 'auth', 'transient', 'stalled', 'lost', 'spawn_error', 'lease_lost', 'budget_exhausted',
                     'invalid_output', 'protocol_error', 'permission_violation')), -- enum: common.v1.json#/$defs/failure_class
  failure_signature TEXT CHECK (length(failure_signature) = 64),
  stop_cause       TEXT CHECK (stop_cause IN ('cancel', 'stall', 'budget', 'lease_lost', 'hold', 'steer')), -- enum: common.v1.json#/$defs/stop_cause
  stop_reason      TEXT CHECK (stop_reason IN ('cancel', 'hold', 'steer')), -- enum: common.v1.json#/$defs/stop_reason
  resolved_cli     TEXT CHECK (resolved_cli IN ('claude', 'codex', 'agy')), -- enum: common.v1.json#/$defs/cli
  resolved_model   TEXT,
  resolved_effort  TEXT CHECK (resolved_effort IN ('low', 'medium', 'high', 'xhigh', 'max', 'minimal')), -- enum: common.v1.json#/$defs/effort
  account_id       TEXT,
  route_source     TEXT CHECK (route_source IN ('role_default', 'routing_table', 'resume', 'task_pin', 'gate_retry_other')), -- enum: common.v1.json#/$defs/route_source
  role             TEXT,
  prompt_sha256    TEXT CHECK (length(prompt_sha256) = 64),
  agent_skills_commit TEXT CHECK (length(agent_skills_commit) = 40),
  session_id       TEXT,
  cli_version      TEXT,
  cli_version_untested INTEGER NOT NULL DEFAULT 0 CHECK (cli_version_untested IN (0, 1)),
  unit             TEXT UNIQUE,
  run_dir          TEXT UNIQUE,
  pid              INTEGER CHECK (pid > 0),
  pid_start_time   INTEGER CHECK (pid_start_time >= 0),
  boot_id          TEXT CHECK (length(boot_id) = 36),
  hostres_session_id TEXT CHECK (length(hostres_session_id) = 36),
  hostres_request_id TEXT,
  hostres_lease_id TEXT UNIQUE CHECK (length(hostres_lease_id) = 36),
  hostres_lease_seq INTEGER CHECK (hostres_lease_seq >= 1),
  hostres_slice    TEXT,
  repo_lease_repo_id TEXT,
  repo_lease_fencing_token INTEGER CHECK (repo_lease_fencing_token >= 1),
  workspace_id     TEXT REFERENCES workspaces (id),
  resumed_from     TEXT REFERENCES stage_runs (id),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  started_at       TEXT,
  ended_at         TEXT,
  running_s        INTEGER NOT NULL DEFAULT 0 CHECK (running_s >= 0),
  input_tokens     INTEGER CHECK (input_tokens >= 0),
  output_tokens    INTEGER CHECK (output_tokens >= 0),
  cache_read_tokens INTEGER CHECK (cache_read_tokens >= 0),
  cache_write_tokens INTEGER CHECK (cache_write_tokens >= 0),
  reasoning_tokens INTEGER CHECK (reasoning_tokens >= 0),
  cost_usd         REAL CHECK (cost_usd >= 0),
  usage_partial    INTEGER CHECK (usage_partial IN (0, 1)),
  transcript_path  TEXT CHECK (substr(transcript_path, 1, 1) = '/'),
  transcript_sha256 TEXT CHECK (length(transcript_sha256) = 64),
  transcript_offset_start INTEGER CHECK (transcript_offset_start >= 0),
  transcript_offset_end INTEGER CHECK (transcript_offset_end >= transcript_offset_start),
  lease_waited_ms  INTEGER CHECK (lease_waited_ms >= 0),
  lease_held_ms    INTEGER CHECK (lease_held_ms >= 0),
  lease_cpu_usec   INTEGER CHECK (lease_cpu_usec >= 0),
  lease_mem_peak_bytes INTEGER CHECK (lease_mem_peak_bytes >= 0),
  result_schema    TEXT CHECK (result_schema IN ('faro/result.research.v1', 'faro/result.report.v1', 'faro/delivery.v1', 'faro/plan.v1',
                     'faro/result.dev.v1', 'faro/result.adr.v1', 'faro/review.v1', 'faro/checks.v1',
                     'faro/integration.v1', 'faro/deploy.v1', 'faro/verify.v1')), -- enum: common.v1.json#/$defs/output_contract
  result_json      TEXT CHECK (json_valid(result_json)), -- schema: the $id in result_schema
  routing_key      TEXT CHECK (routing_key IN ('done', 'blocked', 'delivered', 'rejected', 'ready', 'no_change', 'green', 'red_in_diff',
                     'red_outside_diff', 'red_unattributed', 'overrun', 'infra', 'pass', 'fix', 'escalate', 'landed',
                     'conflict', 'push_raced', 'push_refused', 'ok', 'failed', 'skipped', 'proven', 'mismatch',
                     'probe_failed')), -- enum: common.v1.json#/$defs/stage_outcome
  tree_sha         TEXT CHECK (length(tree_sha) = 40),
  checkpoint_ref   TEXT,
  checkpoint_sha   TEXT CHECK (length(checkpoint_sha) = 40),
  UNIQUE (task_id, stage, attempt),
  CHECK ((state = 'failed') = (failure_class IS NOT NULL)),
  CHECK ((state = 'stopped') = (stop_reason IS NOT NULL)),
  CHECK ((state = 'succeeded') = (result_json IS NOT NULL AND routing_key IS NOT NULL)),
  CHECK ((result_json IS NULL) = (result_schema IS NULL)),
  CHECK ((state IN ('succeeded', 'failed', 'stopped')) = (ended_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_stage_run_state
  CHECK ((resolved_cli IS NULL) = (account_id IS NULL)),
  CHECK ((repo_lease_repo_id IS NULL) = (repo_lease_fencing_token IS NULL)),
  CHECK ((hostres_lease_id IS NULL) = (hostres_lease_seq IS NULL)),
  CHECK ((checkpoint_ref IS NULL) = (checkpoint_sha IS NULL))
) STRICT;
INSERT INTO stage_runs__new (id, task_id, stage, kind, attempt, state, created_seq, failure_class, failure_signature, stop_cause, stop_reason, resolved_cli, resolved_model, resolved_effort, account_id, route_source, role, prompt_sha256, agent_skills_commit, session_id, cli_version, cli_version_untested, unit, run_dir, pid, pid_start_time, boot_id, hostres_session_id, hostres_request_id, hostres_lease_id, hostres_lease_seq, hostres_slice, repo_lease_repo_id, repo_lease_fencing_token, workspace_id, resumed_from, created_at, started_at, ended_at, running_s, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, cost_usd, usage_partial, transcript_path, transcript_sha256, transcript_offset_start, transcript_offset_end, lease_waited_ms, lease_held_ms, lease_cpu_usec, lease_mem_peak_bytes, result_schema, result_json, routing_key, tree_sha) SELECT id, task_id, stage, kind, attempt, state, created_seq, failure_class, failure_signature, stop_cause, stop_reason, resolved_cli, resolved_model, resolved_effort, account_id, route_source, role, prompt_sha256, agent_skills_commit, session_id, cli_version, cli_version_untested, unit, run_dir, pid, pid_start_time, boot_id, hostres_session_id, hostres_request_id, hostres_lease_id, hostres_lease_seq, hostres_slice, repo_lease_repo_id, repo_lease_fencing_token, workspace_id, resumed_from, created_at, started_at, ended_at, running_s, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, cost_usd, usage_partial, transcript_path, transcript_sha256, transcript_offset_start, transcript_offset_end, lease_waited_ms, lease_held_ms, lease_cpu_usec, lease_mem_peak_bytes, result_schema, result_json, routing_key, tree_sha FROM stage_runs;
DROP TABLE stage_runs;
ALTER TABLE stage_runs__new RENAME TO stage_runs;
CREATE INDEX stage_runs_task ON stage_runs (task_id, created_seq);
CREATE INDEX stage_runs_active ON stage_runs (state, created_seq) WHERE state IN ('waiting', 'starting', 'running', 'stopping'); -- enum: common.v1.json#/$defs/active_stage_run_state
CREATE INDEX stage_runs_account_active ON stage_runs (account_id) WHERE state IN ('starting', 'running', 'stopping'); -- enum: local
CREATE INDEX stage_runs_ended ON stage_runs (kind, ended_at) WHERE ended_at IS NOT NULL;

-- invocations: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE invocations__new (
  stage_run_id     TEXT NOT NULL REFERENCES stage_runs (id),
  n                INTEGER NOT NULL CHECK (n >= 1),
  kind             TEXT NOT NULL CHECK (kind IN ('initial', 'repair', 'resume', 'steer')), -- enum: common.v1.json#/$defs/invocation_kind
  session_id       TEXT,
  started_at       TEXT NOT NULL CHECK (substr(started_at, -1) = 'Z' AND length(started_at) BETWEEN 20 AND 35),
  ended_at         TEXT,
  exit_code        INTEGER,
  terminal_event   INTEGER NOT NULL CHECK (terminal_event IN (0, 1)),
  model_reported   TEXT,
  input_tokens     INTEGER NOT NULL CHECK (input_tokens >= 0),
  output_tokens    INTEGER NOT NULL CHECK (output_tokens >= 0),
  cache_read_tokens INTEGER NOT NULL CHECK (cache_read_tokens >= 0),
  cache_write_tokens INTEGER NOT NULL CHECK (cache_write_tokens >= 0),
  reasoning_tokens INTEGER CHECK (reasoning_tokens >= 0),
  cost_usd         REAL CHECK (cost_usd >= 0),
  usage_partial    INTEGER NOT NULL CHECK (usage_partial IN (0, 1)),
  stdout_artifact_id TEXT NOT NULL REFERENCES artifacts (id),
  stderr_artifact_id TEXT NOT NULL REFERENCES artifacts (id),
  event_id         TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (stage_run_id, n)
) STRICT, WITHOUT ROWID;
INSERT INTO invocations__new (stage_run_id, n, kind, session_id, started_at, ended_at, exit_code, terminal_event, model_reported, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, cost_usd, usage_partial, stdout_artifact_id, stderr_artifact_id, event_id) SELECT stage_run_id, n, kind, session_id, started_at, ended_at, exit_code, terminal_event, model_reported, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, reasoning_tokens, cost_usd, usage_partial, stdout_artifact_id, stderr_artifact_id, event_id FROM invocations;
DROP TABLE invocations;
ALTER TABLE invocations__new RENAME TO invocations;

-- gates: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE gates__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  kind             TEXT NOT NULL CHECK (kind IN ('decision', 'failure', 'dependency_failed', 'approval', 'red_outside_diff', 'loop_exhausted',
                     'deploy_failed')), -- enum: common.v1.json#/$defs/gate_kind
  state            TEXT NOT NULL CHECK (state IN ('open', 'resolved', 'cancelled')), -- enum: common.v1.json#/$defs/gate_state
  question         TEXT NOT NULL CHECK (length(question) BETWEEN 1 AND 4000),
  options_json     TEXT NOT NULL CHECK (json_valid(options_json)), -- schema: faro/gate.v1#/properties/options
  default_option   TEXT NOT NULL,
  deadline         TEXT,
  timeout_policy   TEXT NOT NULL CHECK (timeout_policy IN ('apply_default', 'remind')), -- enum: common.v1.json#/$defs/timeout_policy
  allow_dima       INTEGER NOT NULL CHECK (allow_dima IN (0, 1)),
  allow_randy      INTEGER NOT NULL CHECK (allow_randy IN (0, 1)),
  context_json     TEXT NOT NULL CHECK (json_valid(context_json)), -- schema: faro/gate.v1#/$defs/context
  opened_event_id  TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  opened_at        TEXT NOT NULL CHECK (substr(opened_at, -1) = 'Z' AND length(opened_at) BETWEEN 20 AND 35),
  answer_option    TEXT,
  answer_actor_kind TEXT CHECK (answer_actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  answer_actor_id  TEXT,
  answer_reason    TEXT,
  answer_event_id  TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  closed_at        TEXT,
  CHECK ((state = 'open') = (closed_at IS NULL)),
  CHECK ((state = 'resolved') = (answer_option IS NOT NULL)),
  CHECK (allow_dima = 1 OR allow_randy = 1),
  CHECK (timeout_policy = 'remind' OR default_option IN ('cancel', 'wait', 'reject', 'wait_for_main')), -- enum: common.v1.json#/$defs/auto_default_option
  CHECK (kind <> 'approval' OR (allow_randy = 0 AND default_option = 'reject'))
) STRICT;
INSERT INTO gates__new (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, timeout_policy, allow_dima, allow_randy, context_json, opened_event_id, opened_at, answer_option, answer_actor_kind, answer_actor_id, answer_reason, answer_event_id, closed_at) SELECT id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, timeout_policy, allow_dima, allow_randy, context_json, opened_event_id, opened_at, answer_option, answer_actor_kind, answer_actor_id, answer_reason, answer_event_id, closed_at FROM gates;
DROP TABLE gates;
ALTER TABLE gates__new RENAME TO gates;
CREATE UNIQUE INDEX gates_one_open ON gates (task_id) WHERE state = 'open';
CREATE INDEX gates_open_deadline ON gates (deadline) WHERE state = 'open';

-- switches: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE switches__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('pause', 'agent_slots', 'drain', 'repo_slots', 'account_enabled', 'cli_enabled', 'route_overlay')), -- enum: common.v1.json#/$defs/switch_kind
  scope_kind       TEXT NOT NULL CHECK (scope_kind IN ('global', 'repo', 'work_type', 'account', 'cli')), -- enum: common.v1.json#/$defs/scope_kind
  scope_value      TEXT,
  value_int        INTEGER CHECK (value_int >= 0),
  overlay_json     TEXT CHECK (json_valid(overlay_json)), -- schema: faro/routing.v1#/properties/table/items
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  reason           TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 2000),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  expires_at       TEXT,
  set_event_id     TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((scope_kind = 'global') = (scope_value IS NULL)),
  CHECK ((kind IN ('agent_slots', 'repo_slots', 'account_enabled', 'cli_enabled')) = (value_int IS NOT NULL)), -- enum: local
  CHECK ((kind = 'route_overlay') = (overlay_json IS NOT NULL))
) STRICT;
INSERT INTO switches__new (id, kind, scope_kind, scope_value, value_int, actor_kind, actor_id, reason, created_at, expires_at, set_event_id, cleared_event_id) SELECT id, kind, scope_kind, scope_value, value_int, actor_kind, actor_id, reason, created_at, expires_at, set_event_id, cleared_event_id FROM switches;
DROP TABLE switches;
ALTER TABLE switches__new RENAME TO switches;
CREATE UNIQUE INDEX switches_active ON switches (kind, scope_kind, ifnull(scope_value, '')) WHERE cleared_event_id IS NULL;
CREATE INDEX switches_expiry ON switches (expires_at) WHERE cleared_event_id IS NULL AND expires_at IS NOT NULL;

-- timers: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE timers__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('gate_deadline', 'retry_backoff', 'switch_expiry', 'maintenance', 'workspace_gc', 'quota_fetch')), -- enum: common.v1.json#/$defs/timer_kind
  due_at           TEXT NOT NULL CHECK (substr(due_at, -1) = 'Z' AND length(due_at) BETWEEN 20 AND 35),
  task_id          TEXT REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  gate_id          TEXT REFERENCES gates (id),
  switch_id        TEXT REFERENCES switches (id),
  workspace_id     TEXT REFERENCES workspaces (id),
  state            TEXT NOT NULL CHECK (state IN ('pending', 'fired', 'cancelled')), -- enum: local
  fired_event_id   TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state = 'fired') = (fired_event_id IS NOT NULL))
) STRICT;
INSERT INTO timers__new (id, kind, due_at, task_id, stage_run_id, gate_id, switch_id, workspace_id, state, fired_event_id) SELECT id, kind, due_at, task_id, stage_run_id, gate_id, switch_id, workspace_id, state, fired_event_id FROM timers;
DROP TABLE timers;
ALTER TABLE timers__new RENAME TO timers;
CREATE INDEX timers_due ON timers (due_at) WHERE state = 'pending';

-- alerts: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE alerts__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('hostres_unreachable', 'hostres_contract', 'hostres_session_lost', 'hostres_event',
                     'maintenance_failed', 'notification_failed', 'switch_expired', 'liveness_query_failed',
                     'cli_untested_version', 'engine_lag', 'outbox_stuck', 'disk_low', 'snapshot_stale',
                     'pool_missing', 'self_deploy_failed')), -- enum: common.v1.json#/$defs/alert_kind
  subject          TEXT NOT NULL CHECK (length(subject) BETWEEN 1 AND 256),
  severity         TEXT NOT NULL CHECK (severity IN ('warning', 'alert')), -- enum: event.v1.json#/$defs/payload/alert_raised/properties/severity
  raised_event_id  TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
INSERT INTO alerts__new (id, kind, subject, severity, raised_event_id, cleared_event_id) SELECT id, kind, subject, severity, raised_event_id, cleared_event_id FROM alerts;
DROP TABLE alerts;
ALTER TABLE alerts__new RENAME TO alerts;
CREATE UNIQUE INDEX alerts_open ON alerts (kind, subject) WHERE cleared_event_id IS NULL;

-- artifacts: rebuilt to widen CHECKs / add columns for F4.
CREATE TABLE artifacts__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  invocation       INTEGER CHECK (invocation >= 1),
  kind             TEXT NOT NULL CHECK (kind IN ('cli_stdout', 'cli_stderr', 'prompt', 'result', 'document', 'manifest', 'step_log', 'junit',
                     'diff', 'checkpoint')), -- enum: common.v1.json#/$defs/artifact_kind
  path             TEXT NOT NULL UNIQUE CHECK (substr(path, 1, 1) <> '/' AND instr(path, '..') = 0),
  sha256           TEXT NOT NULL CHECK (length(sha256) = 64),
  bytes            INTEGER NOT NULL CHECK (bytes >= 0),
  retained         INTEGER NOT NULL DEFAULT 1 CHECK (retained IN (0, 1)),
  event_id         TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
INSERT INTO artifacts__new (id, task_id, stage_run_id, invocation, kind, path, sha256, bytes, retained, event_id) SELECT id, task_id, stage_run_id, invocation, kind, path, sha256, bytes, retained, event_id FROM artifacts;
DROP TABLE artifacts;
ALTER TABLE artifacts__new RENAME TO artifacts;
CREATE INDEX artifacts_task ON artifacts (task_id, stage_run_id);

-- checks (new): The red-tree fact (FR-51): a tree is red iff a red row exists with no rerun_grants row pointing at it (F-28). Land evidence uses phase=land (F-26).
CREATE TABLE checks (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  stage_run_id     TEXT NOT NULL REFERENCES stage_runs (id),
  repo_id          TEXT NOT NULL,
  tree_sha         TEXT NOT NULL CHECK (length(tree_sha) = 40),
  main_sha         TEXT NOT NULL CHECK (length(main_sha) = 40),
  phase            TEXT NOT NULL CHECK (phase IN ('card', 'land')), -- enum: local
  step             TEXT NOT NULL,
  status           TEXT NOT NULL CHECK (status IN ('green', 'red', 'overrun', 'infra', 'skipped_by_paths')), -- enum: checks.v1.json#/$defs/step_result/properties/status
  red_reason       TEXT CHECK (red_reason IN ('exit_code', 'junit_failures', 'skipped_tests')), -- enum: checks.v1.json#/$defs/step_result/properties/red_reason
  exit_code        INTEGER,
  duration_s       REAL NOT NULL CHECK (duration_s >= 0),
  timeout_s        INTEGER NOT NULL CHECK (timeout_s >= 1),
  junit_tests      INTEGER CHECK (junit_tests >= 0),
  junit_failures   INTEGER CHECK (junit_failures >= 0),
  failing_json     TEXT NOT NULL CHECK (json_valid(failing_json)), -- schema: faro/checks.v1#/$defs/step_result/properties/failing
  reused_from      TEXT REFERENCES stage_runs (id),
  event_id         TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  UNIQUE (stage_run_id, repo_id, phase, step),
  CHECK ((status = 'red') = (red_reason IS NOT NULL))
) STRICT;
CREATE INDEX checks_red_tree ON checks (repo_id, tree_sha, step) WHERE status = 'red';

CREATE TABLE rerun_grants (
  event_id         TEXT PRIMARY KEY REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  check_id         TEXT NOT NULL UNIQUE REFERENCES checks (id),
  why              TEXT NOT NULL CHECK (length(why) BETWEEN 1 AND 2000),
  consumed_by      TEXT REFERENCES stage_runs (id)
) STRICT;

-- integrations (new): Landed is final (FR-61): one landed row per (task, repo), and core/task refuses an agent stage run for a landed (task, repo) (F-7).
CREATE TABLE integrations (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT NOT NULL REFERENCES stage_runs (id),
  repo_id          TEXT NOT NULL,
  mode             TEXT NOT NULL CHECK (mode IN ('full', 'docs_only', 'check_only')), -- enum: integration.v1.json#/properties/mode
  status           TEXT NOT NULL CHECK (status IN ('landed', 'conflict', 'red', 'push_raced', 'push_refused', 'infra', 'on_main', 'not_on_main',
                     'not_attempted')), -- enum: integration.v1.json#/properties/repos/items/properties/status
  fencing_token    INTEGER NOT NULL CHECK (fencing_token >= 1),
  main_sha         TEXT NOT NULL CHECK (length(main_sha) = 40),
  merged_sha       TEXT CHECK (length(merged_sha) = 40),
  pushed_sha       TEXT CHECK (length(pushed_sha) = 40),
  push_flag        TEXT CHECK (push_flag IN ('fast_forward', 'new_ref', 'up_to_date', 'rejected', 'remote_rejected', 'error')), -- enum: integration.v1.json#/properties/repos/items/properties/push_flag
  event_id         TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  deployed_revision TEXT CHECK (length(deployed_revision) = 40),
  deploy_stage_run_id TEXT REFERENCES stage_runs (id),
  verified_stage_run_id TEXT REFERENCES stage_runs (id),
  UNIQUE (stage_run_id, repo_id),
  CHECK ((status = 'landed') = (pushed_sha IS NOT NULL))
) STRICT;
CREATE UNIQUE INDEX integrations_landed ON integrations (task_id, repo_id) WHERE status = 'landed';
CREATE INDEX integrations_repo ON integrations (repo_id, stage_run_id);

-- quota_readings (new): Time series of pool readings (decision 5: quota consumption per pool over time). Merges the two snapshot tables (F-5).
CREATE TABLE quota_readings (
  event_id         TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  pool_id          TEXT NOT NULL CHECK (length(pool_id) BETWEEN 1 AND 128),
  account_id       TEXT NOT NULL,
  collected_at     TEXT NOT NULL CHECK (substr(collected_at, -1) = 'Z' AND length(collected_at) BETWEEN 20 AND 35),
  remaining_pct    REAL NOT NULL CHECK (remaining_pct BETWEEN 0 AND 100),
  resets_at        TEXT,
  PRIMARY KEY (event_id, pool_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX quota_readings_pool ON quota_readings (pool_id, collected_at);

-- account_blocks (new): Cooldowns per (account, pool) and auth failures per account (F-1); a cooldown blocks only the models its pool applies to (decision 4).
CREATE TABLE account_blocks (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  account_id       TEXT NOT NULL,
  pool_id          TEXT,
  kind             TEXT NOT NULL CHECK (kind IN ('cooldown', 'auth_failed')), -- enum: event.v1.json#/$defs/payload/account_block_set/properties/kind
  until            TEXT,
  credential_sha256 TEXT CHECK (length(credential_sha256) = 64),
  source_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  set_event_id     TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_cause    TEXT CHECK (cleared_cause IN ('reset_passed', 'fresh_reading', 'credential_changed')), -- enum: event.v1.json#/$defs/payload/account_block_cleared/properties/cause
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((kind = 'auth_failed') = (pool_id IS NULL)),
  CHECK ((kind = 'auth_failed') = (credential_sha256 IS NOT NULL)),
  CHECK ((cleared_event_id IS NULL) = (cleared_cause IS NULL))
) STRICT;
CREATE UNIQUE INDEX account_blocks_active ON account_blocks (account_id, ifnull(pool_id, ''), kind) WHERE cleared_event_id IS NULL;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
-- Forward-only (ADR-0001 §13): restore the pre-migration backup instead.
