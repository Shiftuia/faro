-- faro schema, phase 6 (extensions). Generated layout, hand-reviewed; see docs/db.md.
-- phase: F6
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

-- outbox: rebuilt to widen CHECKs / add columns for F6.
CREATE TABLE outbox__new (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  id               TEXT NOT NULL UNIQUE CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('start_job', 'stop_job', 'remove_workspace', 'run_maintenance', 'send_notification',
                     'fetch_quota', 'self_deploy', 'post_callback')), -- enum: command.v1.json#/$defs/kind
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

-- tasks: rebuilt to widen CHECKs / add columns for F6.
CREATE TABLE tasks__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  seq              INTEGER NOT NULL UNIQUE CHECK (seq >= 1),
  source_kind      TEXT NOT NULL CHECK (source_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  source_id        TEXT NOT NULL,
  idempotency_key  TEXT NOT NULL,
  submit_sha256   TEXT NOT NULL CHECK (length(submit_sha256) = 64),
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
  deadline         TEXT CHECK (substr(deadline, -1) = 'Z' AND length(deadline) BETWEEN 20 AND 35),
  state            TEXT NOT NULL CHECK (state IN ('draft', 'queued', 'running', 'blocked', 'done', 'cancelled', 'held', 'failed')), -- enum: common.v1.json#/$defs/task_state
  pending_intent   TEXT CHECK (pending_intent IN ('cancel', 'hold')), -- enum: common.v1.json#/$defs/pending_intent
  outcome_code     TEXT CHECK (outcome_code IN ('delivered', 'cancelled', 'landed', 'deployed', 'no_change', 'rolled_back', 'rejected',
                     'answered', 'applied', 'not_applied', 'partially_landed', 'deadline_exceeded', 'invalid_output',
                     'limit', 'retry_exhausted')), -- enum: common.v1.json#/$defs/outcome_code
  outcome_json     TEXT CHECK (json_valid(outcome_json)), -- schema: faro/common.v1#/$defs/outcome
  current_stage    TEXT,
  enqueued_at      TEXT,
  enqueue_seq      INTEGER CHECK (enqueue_seq >= 1),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  updated_at       TEXT NOT NULL CHECK (substr(updated_at, -1) = 'Z' AND length(updated_at) BETWEEN 20 AND 35),
  closed_at        TEXT,
  legacy_ref       TEXT UNIQUE,
  needs_rewrite    INTEGER NOT NULL DEFAULT 0 CHECK (needs_rewrite IN (0, 1)),
  UNIQUE (source_kind, source_id, idempotency_key),
  CHECK ((state IN ('done', 'cancelled', 'failed')) = (closed_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((state IN ('done', 'cancelled', 'failed')) = (outcome_code IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((outcome_code IS NULL) = (outcome_json IS NULL)),
  CHECK ((enqueued_at IS NULL) = (enqueue_seq IS NULL)),
  CHECK (state IN ('draft', 'cancelled') OR enqueue_seq IS NOT NULL), -- enum: local
  CHECK (pin_model IS NULL OR pin_cli IS NOT NULL)
) STRICT;
INSERT INTO tasks__new (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256, priority_class, tier, role, exclusive, pin_cli, pin_model, pin_effort, state, pending_intent, outcome_code, outcome_json, current_stage, enqueued_at, enqueue_seq, created_at, updated_at, closed_at, legacy_ref, needs_rewrite) SELECT id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256, priority_class, tier, role, exclusive, pin_cli, pin_model, pin_effort, state, pending_intent, outcome_code, outcome_json, current_stage, enqueued_at, enqueue_seq, created_at, updated_at, closed_at, legacy_ref, needs_rewrite FROM tasks;
DROP TABLE tasks;
ALTER TABLE tasks__new RENAME TO tasks;
CREATE INDEX tasks_queue ON tasks (priority_class, enqueue_seq) WHERE state = 'queued';
CREATE INDEX tasks_state ON tasks (state, updated_at);
CREATE INDEX tasks_closed ON tasks (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX tasks_work_type ON tasks (work_type_sha256, state);

-- workspaces: rebuilt to widen CHECKs / add columns for F6.
CREATE TABLE workspaces__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  kind             TEXT NOT NULL CHECK (kind IN ('worktree', 'ro-main', 'ro-main-set', 'dir', 'host-ro', 'none', 'worktree-set')), -- enum: common.v1.json#/$defs/workspace_kind
  repo_ids_json    TEXT NOT NULL CHECK (json_valid(repo_ids_json)), -- schema: array of faro/common.v1#/$defs/repo_id
  path             TEXT NOT NULL UNIQUE CHECK (substr(path, 1, 1) = '/'),
  base_sha         TEXT CHECK (length(base_sha) = 40),
  branch           TEXT,
  state            TEXT NOT NULL CHECK (state IN ('ready', 'removed')), -- enum: common.v1.json#/$defs/workspace_state
  created_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  removed_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state = 'removed') = (removed_event_id IS NOT NULL))
) STRICT;
INSERT INTO workspaces__new (id, task_id, kind, repo_ids_json, path, base_sha, branch, state, created_event_id, removed_event_id) SELECT id, task_id, kind, repo_ids_json, path, base_sha, branch, state, created_event_id, removed_event_id FROM workspaces;
DROP TABLE workspaces;
ALTER TABLE workspaces__new RENAME TO workspaces;
CREATE INDEX workspaces_task ON workspaces (task_id);
CREATE INDEX workspaces_live ON workspaces (state) WHERE state <> 'removed';

-- stage_runs: rebuilt to widen CHECKs / add columns for F6.
CREATE TABLE stage_runs__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage            TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('execute', 'deliver', 'plan', 'checks', 'review', 'integrate', 'deploy', 'verify')), -- enum: common.v1.json#/$defs/stage_kind
  attempt          INTEGER NOT NULL CHECK (attempt >= 1),
  state            TEXT NOT NULL CHECK (state IN ('waiting', 'starting', 'running', 'stopping', 'succeeded', 'failed', 'stopped')), -- enum: common.v1.json#/$defs/stage_run_state
  created_seq      INTEGER NOT NULL UNIQUE CHECK (created_seq >= 1),
  failure_class    TEXT CHECK (failure_class IN ('limit', 'auth', 'transient', 'stalled', 'lost', 'spawn_error', 'lease_lost', 'budget_exhausted',
                     'invalid_output', 'protocol_error', 'permission_violation', 'unreconciled')), -- enum: common.v1.json#/$defs/failure_class
  failure_signature TEXT CHECK (length(failure_signature) = 64),
  stop_cause       TEXT CHECK (stop_cause IN ('cancel', 'lease_lost', 'hold', 'steer', 'deadline')), -- enum: common.v1.json#/$defs/stop_cause
  stop_reason      TEXT CHECK (stop_reason IN ('cancel', 'hold', 'steer', 'deadline')), -- enum: common.v1.json#/$defs/stop_reason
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
  temp_dir         TEXT UNIQUE CHECK (substr(temp_dir, 1, 1) = '/'),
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
  transcript_path  TEXT CHECK (substr(transcript_path, 1, 1) = '/'),
  transcript_sha256 TEXT CHECK (length(transcript_sha256) = 64),
  transcript_offset_start INTEGER CHECK (transcript_offset_start >= 0),
  transcript_offset_end INTEGER CHECK (transcript_offset_end >= transcript_offset_start),
  lease_receipt_json TEXT CHECK (json_valid(lease_receipt_json)), -- schema: faro/common.v1#/$defs/hostres_receipt
  result_schema    TEXT CHECK (result_schema IN ('faro/result.research.v1', 'faro/result.report.v1', 'faro/delivery.v1', 'faro/plan.v1',
                     'faro/result.dev.v1', 'faro/result.adr.v1', 'faro/review.v1', 'faro/checks.v1',
                     'faro/integration.v1', 'faro/deploy.v1', 'faro/verify.v1', 'faro/micro-result.v1')), -- enum: common.v1.json#/$defs/output_contract
  result_json      TEXT CHECK (json_valid(result_json)), -- schema: the $id in result_schema
  routing_key      TEXT CHECK (routing_key IN ('done', 'blocked', 'delivered', 'rejected', 'ready', 'no_change', 'green', 'red_in_diff',
                     'red_outside_diff', 'red_unattributed', 'overrun', 'infra', 'pass', 'fix', 'escalate', 'landed',
                     'conflict', 'push_raced', 'push_refused', 'ok', 'failed', 'skipped', 'proven', 'mismatch',
                     'probe_failed', 'on_main', 'not_on_main', 'partial', 'answered', 'declined')), -- enum: common.v1.json#/$defs/stage_outcome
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
INSERT INTO stage_runs__new (id, task_id, stage, kind, attempt, state, created_seq, failure_class, failure_signature, stop_cause, stop_reason, resolved_cli, resolved_model, resolved_effort, account_id, route_source, role, prompt_sha256, agent_skills_commit, session_id, cli_version, cli_version_untested, unit, run_dir, temp_dir, pid, pid_start_time, boot_id, hostres_session_id, hostres_request_id, hostres_lease_id, hostres_lease_seq, hostres_slice, repo_lease_repo_id, repo_lease_fencing_token, workspace_id, resumed_from, created_at, started_at, ended_at, running_s, transcript_path, transcript_sha256, transcript_offset_start, transcript_offset_end, lease_receipt_json, result_schema, result_json, routing_key, tree_sha, checkpoint_ref, checkpoint_sha) SELECT id, task_id, stage, kind, attempt, state, created_seq, failure_class, failure_signature, stop_cause, stop_reason, resolved_cli, resolved_model, resolved_effort, account_id, route_source, role, prompt_sha256, agent_skills_commit, session_id, cli_version, cli_version_untested, unit, run_dir, temp_dir, pid, pid_start_time, boot_id, hostres_session_id, hostres_request_id, hostres_lease_id, hostres_lease_seq, hostres_slice, repo_lease_repo_id, repo_lease_fencing_token, workspace_id, resumed_from, created_at, started_at, ended_at, running_s, transcript_path, transcript_sha256, transcript_offset_start, transcript_offset_end, lease_receipt_json, result_schema, result_json, routing_key, tree_sha, checkpoint_ref, checkpoint_sha FROM stage_runs;
DROP TABLE stage_runs;
ALTER TABLE stage_runs__new RENAME TO stage_runs;
CREATE INDEX stage_runs_task ON stage_runs (task_id, created_seq);
CREATE INDEX stage_runs_active ON stage_runs (state, created_seq) WHERE state IN ('waiting', 'starting', 'running', 'stopping'); -- enum: common.v1.json#/$defs/active_stage_run_state
CREATE INDEX stage_runs_account_active ON stage_runs (account_id) WHERE state IN ('starting', 'running', 'stopping'); -- enum: local
CREATE INDEX stage_runs_ended ON stage_runs (kind, ended_at) WHERE ended_at IS NOT NULL;

-- gates: rebuilt to widen CHECKs / add columns for F6.
CREATE TABLE gates__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  kind             TEXT NOT NULL CHECK (kind IN ('decision', 'failure', 'dependency_failed', 'approval', 'red_outside_diff', 'loop_exhausted',
                     'deploy_failed', 'host_action', 'partial_land')), -- enum: common.v1.json#/$defs/gate_kind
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
  CHECK (timeout_policy = 'remind' OR default_option IN ('cancel', 'wait', 'reject', 'wait_for_main', 'not_applied')), -- enum: common.v1.json#/$defs/auto_default_option
  CHECK (kind <> 'approval' OR (allow_randy = 0 AND default_option = 'reject')),
  CHECK (kind <> 'host_action' OR (allow_randy = 0 AND default_option = 'not_applied'))
) STRICT;
INSERT INTO gates__new (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, timeout_policy, allow_dima, allow_randy, context_json, opened_event_id, opened_at, answer_option, answer_actor_kind, answer_actor_id, answer_reason, answer_event_id, closed_at) SELECT id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline, timeout_policy, allow_dima, allow_randy, context_json, opened_event_id, opened_at, answer_option, answer_actor_kind, answer_actor_id, answer_reason, answer_event_id, closed_at FROM gates;
DROP TABLE gates;
ALTER TABLE gates__new RENAME TO gates;
CREATE UNIQUE INDEX gates_one_open ON gates (task_id) WHERE state = 'open';
CREATE INDEX gates_open_deadline ON gates (deadline) WHERE state = 'open';

-- timers: rebuilt to widen CHECKs / add columns for F6.
CREATE TABLE timers__new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('gate_deadline', 'retry_backoff', 'switch_expiry', 'maintenance', 'workspace_gc', 'quota_fetch',
                     'task_deadline')), -- enum: common.v1.json#/$defs/timer_kind
  due_at           TEXT NOT NULL CHECK (substr(due_at, -1) = 'Z' AND length(due_at) BETWEEN 20 AND 35),
  task_id          TEXT REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  gate_id          TEXT REFERENCES gates (id),
  switch_id        TEXT REFERENCES switches (id),
  workspace_id     TEXT REFERENCES workspaces (id),
  state            TEXT NOT NULL CHECK (state IN ('pending', 'fired', 'cancelled')), -- enum: local
  fired_event_id   TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  created_seq      INTEGER NOT NULL CHECK (created_seq >= 1),
  ordinal          INTEGER NOT NULL CHECK (ordinal >= 0),
  UNIQUE (created_seq, ordinal),
  CHECK ((state = 'fired') = (fired_event_id IS NOT NULL))
) STRICT;
INSERT INTO timers__new (id, kind, due_at, task_id, stage_run_id, gate_id, switch_id, workspace_id, state, fired_event_id, created_seq, ordinal) SELECT id, kind, due_at, task_id, stage_run_id, gate_id, switch_id, workspace_id, state, fired_event_id, created_seq, ordinal FROM timers;
DROP TABLE timers;
ALTER TABLE timers__new RENAME TO timers;
CREATE INDEX timers_due ON timers (due_at, created_seq, ordinal) WHERE state = 'pending';

-- repo_leases: rebuilt for F6 (X-15): one integrate run of dev.multi holds several repo rows, so the holder is no longer
-- UNIQUE; repo_id stays the key (one holder per repo). The whole set is acquired in one writer transaction.
CREATE TABLE repo_leases__new (
  repo_id          TEXT PRIMARY KEY CHECK (length(repo_id) BETWEEN 1 AND 64),
  holder_stage_run_id TEXT REFERENCES stage_runs (id),
  fencing_token    INTEGER CHECK (fencing_token >= 1),
  acquired_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((holder_stage_run_id IS NULL) = (acquired_event_id IS NULL)),
  CHECK (holder_stage_run_id IS NULL OR fencing_token IS NOT NULL)
) STRICT;
INSERT INTO repo_leases__new (repo_id, holder_stage_run_id, fencing_token, acquired_event_id) SELECT repo_id, holder_stage_run_id, fencing_token, acquired_event_id FROM repo_leases;
DROP TABLE repo_leases;
ALTER TABLE repo_leases__new RENAME TO repo_leases;
CREATE INDEX repo_leases_holder ON repo_leases (holder_stage_run_id) WHERE holder_stage_run_id IS NOT NULL;

COMMIT;
PRAGMA foreign_keys = ON;

-- +goose Down
-- Forward-only (ADR-0001 §13): restore the pre-migration backup instead.
