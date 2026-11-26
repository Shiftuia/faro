-- faro schema, phase 3 (walking skeleton). Generated layout, hand-reviewed; see docs/db.md.
-- phase: F3
-- Rules: one writer (the engine). Every enum column has a CHECK whose `-- enum:` marker names the schema enum it
-- mirrors at this phase (scripts/validate_contracts.py compares them; `local` = a DB-only state set). JSON columns hold
-- schema-validated payloads only, each with a `schema:` comment and json_valid(). No LIKE/GLOB/regex: string checks use
-- length/substr/instr. Ids are UUIDv7 text (36); order is the writer-assigned integer seq (ADR-0001 §2).

-- +goose Up

-- events: Append-only log. seq orders everything (cursor, SSE id, FIFO ties, fencing); id is identity only (ADR-0001 §2).
CREATE TABLE events (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  id               TEXT NOT NULL UNIQUE CHECK (length(id) = 36),
  ts               TEXT NOT NULL CHECK (substr(ts, -1) = 'Z' AND length(ts) BETWEEN 20 AND 35),
  kind             TEXT NOT NULL CHECK (kind IN ('task.submitted', 'task.edited', 'task.released', 'task.parked', 'task.cancelled', 'task.claimed',
                     'dep.linked', 'dep.unlinked', 'dep.failed', 'comment.added', 'gate.answered', 'switch.set',
                     'switch.cleared', 'stage_run.admitted', 'stage_run.started', 'stage_run.succeeded',
                     'stage_run.failed', 'stage_run.stopped', 'stage_run.lease_observed', 'command.completed', 'command.failed', 'timer.fired',
                     'config.applied', 'alert.raised', 'alert.cleared', 'task.state_changed', 'stage_run.created',
                     'stage_run.stop_requested', 'gate.opened', 'gate.reminded', 'gate.resolved', 'gate.cancelled',
                     'switch.expired', 'event.rejected')), -- enum: event.v1.json#/$defs/kind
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
CREATE UNIQUE INDEX events_actor_idem ON events (actor_kind, actor_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX events_command_result ON events (causation_id, kind, causation_attempt) WHERE causation_kind = 'command';
CREATE INDEX events_task ON events (task_id, seq) WHERE task_id IS NOT NULL;
CREATE INDEX events_stage_run ON events (stage_run_id, seq) WHERE stage_run_id IS NOT NULL;
CREATE INDEX events_kind ON events (kind, seq);

-- outbox: Dispatch is serial per stage_run_id in seq order, except stop_job (X-2); each attempt is claimed through the writer (attempts + 1) before IO, and older attempts' results are rejected (X-1). A pending start_job is set cancelled when core emits stop_job for its run (F-13).
CREATE TABLE outbox (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  id               TEXT NOT NULL UNIQUE CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('start_job', 'stop_job', 'remove_workspace', 'run_maintenance', 'send_notification')), -- enum: command.v1.json#/$defs/kind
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
CREATE INDEX outbox_open_run ON outbox (stage_run_id, seq) WHERE state IN ('pending', 'dispatched'); -- enum: local
CREATE INDEX outbox_open ON outbox (seq) WHERE state IN ('pending', 'dispatched'); -- enum: local

-- work_types: Kept because tasks pin a declaration by sha (FR-12). Accounts, pools and repos stay in memory (F-1).
CREATE TABLE work_types (
  sha256           TEXT PRIMARY KEY CHECK (length(sha256) = 64),
  name             TEXT NOT NULL,
  version          INTEGER NOT NULL CHECK (version >= 1),
  phase            TEXT NOT NULL CHECK (phase IN ('F3', 'F4', 'F5', 'F6')), -- enum: work-type.v1.json#/properties/phase
  declaration_json TEXT NOT NULL CHECK (json_valid(declaration_json)), -- schema: faro/work-type.v1
  applied_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  UNIQUE (name, version, sha256)
) STRICT;

-- tasks: The spec is spec_json (F-5; edited only while draft); submit_sha256 is the hash of the original submission, never changed, so an intake replay compares it (X-13). Typed columns only for what queries decide on.
CREATE TABLE tasks (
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
  state            TEXT NOT NULL CHECK (state IN ('draft', 'queued', 'running', 'blocked', 'done', 'cancelled')), -- enum: common.v1.json#/$defs/task_state
  pending_intent   TEXT CHECK (pending_intent IN ('cancel')), -- enum: common.v1.json#/$defs/pending_intent
  outcome_code     TEXT CHECK (outcome_code IN ('delivered', 'cancelled')), -- enum: common.v1.json#/$defs/outcome_code
  outcome_json     TEXT CHECK (json_valid(outcome_json)), -- schema: faro/common.v1#/$defs/outcome
  current_stage    TEXT,
  enqueued_at      TEXT,
  enqueue_seq      INTEGER CHECK (enqueue_seq >= 1),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  updated_at       TEXT NOT NULL CHECK (substr(updated_at, -1) = 'Z' AND length(updated_at) BETWEEN 20 AND 35),
  closed_at        TEXT,
  UNIQUE (source_kind, source_id, idempotency_key),
  CHECK ((state IN ('done', 'cancelled')) = (closed_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((state IN ('done', 'cancelled')) = (outcome_code IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((outcome_code IS NULL) = (outcome_json IS NULL)),
  CHECK ((enqueued_at IS NULL) = (enqueue_seq IS NULL)),
  CHECK (state IN ('draft', 'cancelled') OR enqueue_seq IS NOT NULL) -- enum: local
) STRICT;
CREATE INDEX tasks_queue ON tasks (priority_class, enqueue_seq) WHERE state = 'queued';
CREATE INDEX tasks_state ON tasks (state, updated_at);
CREATE INDEX tasks_closed ON tasks (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX tasks_work_type ON tasks (work_type_sha256, state);

CREATE TABLE task_repos (
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  repo_id          TEXT NOT NULL CHECK (length(repo_id) BETWEEN 1 AND 64),
  kind             TEXT NOT NULL CHECK (kind IN ('primary', 'extra')), -- enum: common.v1.json#/$defs/repo_kind
  position         INTEGER NOT NULL CHECK (position >= 0),
  PRIMARY KEY (task_id, repo_id),
  UNIQUE (task_id, position)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX task_repos_one_primary ON task_repos (task_id) WHERE kind = 'primary';
CREATE INDEX task_repos_repo ON task_repos (repo_id, task_id);

CREATE TABLE task_deps (
  parent           TEXT NOT NULL REFERENCES tasks (id),
  child            TEXT NOT NULL REFERENCES tasks (id),
  linked_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (parent, child),
  CHECK (parent <> child)
) STRICT, WITHOUT ROWID;
CREATE INDEX task_deps_child ON task_deps (child, parent);

CREATE TABLE task_comments (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('note', 'answer')), -- enum: common.v1.json#/$defs/comment_kind
  body             TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 16384),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  event_id         TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX task_comments_task ON task_comments (task_id, created_at);

-- workspaces: Created by the worker in Prepare and reported in stage_run.started; removed by remove_workspace (F-18).
CREATE TABLE workspaces (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  kind             TEXT NOT NULL CHECK (kind IN ('worktree', 'ro-main', 'ro-main-set', 'dir')), -- enum: common.v1.json#/$defs/workspace_kind
  repo_ids_json    TEXT NOT NULL CHECK (json_valid(repo_ids_json)), -- schema: array of faro/common.v1#/$defs/repo_id
  path             TEXT NOT NULL UNIQUE CHECK (substr(path, 1, 1) = '/'),
  base_sha         TEXT CHECK (length(base_sha) = 40),
  branch           TEXT,
  state            TEXT NOT NULL CHECK (state IN ('ready', 'removed')), -- enum: common.v1.json#/$defs/workspace_state
  created_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  removed_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state = 'removed') = (removed_event_id IS NOT NULL))
) STRICT;
CREATE INDEX workspaces_task ON workspaces (task_id);
CREATE INDEX workspaces_live ON workspaces (state) WHERE state <> 'removed';

-- stage_runs: One attempt of one stage. Columns are the stage-run.v1 read model. Agent usage lives only in invocations (X-19); the hostres receipt is one projected document (X-10).
CREATE TABLE stage_runs (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage            TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('execute', 'deliver')), -- enum: common.v1.json#/$defs/stage_kind
  attempt          INTEGER NOT NULL CHECK (attempt >= 1),
  state            TEXT NOT NULL CHECK (state IN ('waiting', 'starting', 'running', 'stopping', 'succeeded', 'failed', 'stopped')), -- enum: common.v1.json#/$defs/stage_run_state
  created_seq      INTEGER NOT NULL UNIQUE CHECK (created_seq >= 1),
  failure_class    TEXT CHECK (failure_class IN ('limit', 'auth', 'transient', 'stalled', 'lost', 'spawn_error', 'lease_lost', 'budget_exhausted',
                     'invalid_output', 'protocol_error', 'permission_violation', 'unreconciled')), -- enum: common.v1.json#/$defs/failure_class
  failure_signature TEXT CHECK (length(failure_signature) = 64),
  stop_cause       TEXT CHECK (stop_cause IN ('cancel', 'lease_lost')), -- enum: common.v1.json#/$defs/stop_cause
  stop_reason      TEXT CHECK (stop_reason IN ('cancel')), -- enum: common.v1.json#/$defs/stop_reason
  resolved_cli     TEXT CHECK (resolved_cli IN ('claude')), -- enum: common.v1.json#/$defs/cli
  resolved_model   TEXT,
  resolved_effort  TEXT CHECK (resolved_effort IN ('low', 'medium', 'high', 'xhigh', 'max')), -- enum: common.v1.json#/$defs/effort
  account_id       TEXT,
  route_source     TEXT CHECK (route_source IN ('role_default', 'routing_table', 'resume')), -- enum: common.v1.json#/$defs/route_source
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
  result_schema    TEXT CHECK (result_schema IN ('faro/result.research.v1', 'faro/result.report.v1', 'faro/delivery.v1')), -- enum: common.v1.json#/$defs/output_contract
  result_json      TEXT CHECK (json_valid(result_json)), -- schema: the $id in result_schema
  routing_key      TEXT CHECK (routing_key IN ('done', 'blocked', 'delivered', 'rejected')), -- enum: common.v1.json#/$defs/stage_outcome
  tree_sha         TEXT CHECK (length(tree_sha) = 40),
  UNIQUE (task_id, stage, attempt),
  CHECK ((state = 'failed') = (failure_class IS NOT NULL)),
  CHECK ((state = 'stopped') = (stop_reason IS NOT NULL)),
  CHECK ((state = 'succeeded') = (result_json IS NOT NULL AND routing_key IS NOT NULL)),
  CHECK ((result_json IS NULL) = (result_schema IS NULL)),
  CHECK ((state IN ('succeeded', 'failed', 'stopped')) = (ended_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_stage_run_state
  CHECK ((resolved_cli IS NULL) = (account_id IS NULL)),
  CHECK ((repo_lease_repo_id IS NULL) = (repo_lease_fencing_token IS NULL)),
  CHECK ((hostres_lease_id IS NULL) = (hostres_lease_seq IS NULL))
) STRICT;
CREATE INDEX stage_runs_task ON stage_runs (task_id, created_seq);
CREATE INDEX stage_runs_active ON stage_runs (state, created_seq) WHERE state IN ('waiting', 'starting', 'running', 'stopping'); -- enum: common.v1.json#/$defs/active_stage_run_state
CREATE INDEX stage_runs_account_active ON stage_runs (account_id) WHERE state IN ('starting', 'running', 'stopping'); -- enum: local
CREATE INDEX stage_runs_ended ON stage_runs (kind, ended_at) WHERE ended_at IS NOT NULL;

-- invocations: One CLI process per row (decision 6): usage per invocation, raw stdout/stderr byte for byte.
CREATE TABLE invocations (
  stage_run_id     TEXT NOT NULL REFERENCES stage_runs (id),
  n                INTEGER NOT NULL CHECK (n >= 1),
  kind             TEXT NOT NULL CHECK (kind IN ('initial', 'repair', 'resume')), -- enum: common.v1.json#/$defs/invocation_kind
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

-- repo_leases: One row per repo, holder nullable (F-1). fencing_token = seq of the admitting event; released only when the holder unit is confirmed inactive (F-7).
CREATE TABLE repo_leases (
  repo_id          TEXT PRIMARY KEY CHECK (length(repo_id) BETWEEN 1 AND 64),
  holder_stage_run_id TEXT UNIQUE REFERENCES stage_runs (id),
  fencing_token    INTEGER CHECK (fencing_token >= 1),
  acquired_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((holder_stage_run_id IS NULL) = (acquired_event_id IS NULL)),
  CHECK (holder_stage_run_id IS NULL OR fencing_token IS NOT NULL)
) STRICT;

-- gates: Options are options_json (gate.v1 option objects, F-5); their meaning comes from gate.v1 x-faro-gate-kinds (F-19).
CREATE TABLE gates (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  kind             TEXT NOT NULL CHECK (kind IN ('decision', 'failure', 'dependency_failed')), -- enum: common.v1.json#/$defs/gate_kind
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
  CHECK (timeout_policy = 'remind' OR default_option IN ('cancel', 'wait')) -- enum: common.v1.json#/$defs/auto_default_option
) STRICT;
CREATE UNIQUE INDEX gates_one_open ON gates (task_id) WHERE state = 'open';
CREATE INDEX gates_open_deadline ON gates (deadline) WHERE state = 'open';

CREATE TABLE switches (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('pause', 'agent_slots')), -- enum: common.v1.json#/$defs/switch_kind
  scope_kind       TEXT NOT NULL CHECK (scope_kind IN ('global')), -- enum: common.v1.json#/$defs/scope_kind
  scope_value      TEXT,
  value_int        INTEGER CHECK (value_int >= 0),
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  reason           TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 2000),
  created_at       TEXT NOT NULL CHECK (substr(created_at, -1) = 'Z' AND length(created_at) BETWEEN 20 AND 35),
  expires_at       TEXT,
  set_event_id     TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((scope_kind = 'global') = (scope_value IS NULL)),
  CHECK ((kind = 'agent_slots') = (value_int IS NOT NULL))
) STRICT;
CREATE UNIQUE INDEX switches_active ON switches (kind, scope_kind, ifnull(scope_value, '')) WHERE cleared_event_id IS NULL;
CREATE INDEX switches_expiry ON switches (expires_at) WHERE cleared_event_id IS NULL AND expires_at IS NOT NULL;

CREATE TABLE timers (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('gate_deadline', 'retry_backoff', 'switch_expiry', 'maintenance', 'workspace_gc')), -- enum: common.v1.json#/$defs/timer_kind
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
CREATE INDEX timers_due ON timers (due_at, created_seq, ordinal) WHERE state = 'pending';

CREATE TABLE alerts (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('hostres_unreachable', 'hostres_contract', 'hostres_session_lost', 'hostres_event',
                     'maintenance_failed', 'notification_failed', 'switch_expired', 'liveness_query_failed',
                     'cli_untested_version', 'engine_lag', 'outbox_stuck', 'disk_low')), -- enum: common.v1.json#/$defs/alert_kind
  subject          TEXT NOT NULL CHECK (length(subject) BETWEEN 1 AND 256),
  severity         TEXT NOT NULL CHECK (severity IN ('warning', 'alert')), -- enum: event.v1.json#/$defs/payload/alert_raised/properties/severity
  raised_event_id  TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE UNIQUE INDEX alerts_open ON alerts (kind, subject) WHERE cleared_event_id IS NULL;

-- artifacts: Paths are relative to the run root. Native transcripts are not artifacts: stage_runs.transcript_* point at them (decision 6).
CREATE TABLE artifacts (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  invocation       INTEGER CHECK (invocation >= 1),
  kind             TEXT NOT NULL CHECK (kind IN ('cli_stdout', 'cli_stderr', 'prompt', 'result', 'document', 'manifest')), -- enum: common.v1.json#/$defs/artifact_kind
  path             TEXT NOT NULL UNIQUE CHECK (substr(path, 1, 1) <> '/' AND instr(path, '..') = 0),
  sha256           TEXT NOT NULL CHECK (length(sha256) = 64),
  bytes            INTEGER NOT NULL CHECK (bytes >= 0),
  retained         INTEGER NOT NULL DEFAULT 1 CHECK (retained IN (0, 1)),
  event_id         TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX artifacts_task ON artifacts (task_id, stage_run_id);

-- +goose Down
DROP TABLE artifacts;
DROP TABLE alerts;
DROP TABLE timers;
DROP TABLE switches;
DROP TABLE gates;
DROP TABLE repo_leases;
DROP TABLE invocations;
DROP TABLE stage_runs;
DROP TABLE workspaces;
DROP TABLE task_comments;
DROP TABLE task_deps;
DROP TABLE task_repos;
DROP TABLE tasks;
DROP TABLE work_types;
DROP TABLE outbox;
DROP TABLE events;
