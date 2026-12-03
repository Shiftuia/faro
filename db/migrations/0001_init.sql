-- faro schema, epoch 2 (ADR 0028): plain forward SQL, applied by store.Migrate. Every closed state machine keeps
-- its CHECK with an `-- enum:` marker naming the schema enum it mirrors (`local` = a DB-only set). An open
-- vocabulary column is a foreign key to its reference table, marked `-- ref: <schema def>`; engine.ApplyConfig
-- registers its rows. JSON columns hold schema-validated documents, each with a `schema:`
-- comment and json_valid(). No LIKE/GLOB/regex. Ids are UUIDv7 text (36); order is the writer's integer seq.
-- Deadlines live on their owners (gates.deadline, switches.expires_at, stage_runs.retry_after,
-- outbox.not_before); there is no timer table.

-- events: append-only. seq orders everything (cursor, FIFO ties, fencing); id is identity only. kind is closed
-- (the event.v1 enum) but also names its reference table, registered at every start, so a later change can turn it
-- open without another schema break; DEFERRABLE because the registering transaction may insert both the row and
-- its own config.applied event of that kind.
CREATE TABLE events (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  id               TEXT NOT NULL UNIQUE CHECK (length(id) = 36),
  ts               TEXT NOT NULL CHECK (length(ts) = 30 AND substr(ts, 11, 1) = 'T' AND substr(ts, 20, 1) = '.' AND substr(ts, 30, 1) = 'Z'),
  kind             TEXT NOT NULL REFERENCES ref_event_kinds (value) DEFERRABLE INITIALLY DEFERRED, -- ref: event.v1.json#/$defs/kind
  task_id          TEXT,
  stage_run_id     TEXT,
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('human', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  causation_id     TEXT,
  causation_kind   TEXT CHECK (causation_kind IN ('event', 'command')), -- enum: event.v1.json#/properties/causation_kind/anyOf/0
  causation_attempt INTEGER CHECK (causation_attempt >= 1),
  idempotency_key  TEXT,
  payload_json     TEXT NOT NULL CHECK (json_valid(payload_json)), -- schema: faro/event.v1#/$defs/payload/<kind with dots as underscores>
  CHECK ((causation_id IS NULL) = (causation_kind IS NULL)),
  CHECK ((causation_kind = 'command') = (causation_attempt IS NOT NULL))
) STRICT;
CREATE UNIQUE INDEX events_actor_idem ON events (actor_kind, actor_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX events_command_result ON events (causation_id, kind, causation_attempt) WHERE causation_kind = 'command';
CREATE INDEX events_task ON events (task_id, seq) WHERE task_id IS NOT NULL;
CREATE INDEX events_kind ON events (kind, seq);
-- A start report may name any reference its run was observed under.
CREATE INDEX events_run_capacity ON events (stage_run_id, seq) WHERE kind = 'stage_run.capacity_observed';
-- Capacity is given back, and a stop completes, only after this fact.
CREATE INDEX events_run_quiesced ON events (stage_run_id) WHERE kind = 'stage_run.unit_quiesced';

-- Reference data (INV-23): one row per open vocabulary value, inserted once in the config.applied transaction and
-- never updated or deleted. value is the key itself; added_seq is that event's seq (fixtures use origin 'fixture'
-- and an added_seq of their choosing; origin otherwise names what registered the row).
CREATE TABLE ref_event_kinds (
  value            TEXT PRIMARY KEY,
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT, WITHOUT ROWID;
CREATE TABLE ref_alert_kinds (
  value            TEXT PRIMARY KEY,
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT, WITHOUT ROWID;
CREATE TABLE ref_stage_kinds (
  value            TEXT PRIMARY KEY,
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT, WITHOUT ROWID;
CREATE TABLE ref_failure_classes (
  value            TEXT PRIMARY KEY,
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT, WITHOUT ROWID;
CREATE TABLE ref_clis (
  value            TEXT PRIMARY KEY,
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT, WITHOUT ROWID;
CREATE TABLE ref_efforts (
  value            TEXT PRIMARY KEY,
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT, WITHOUT ROWID;
CREATE TABLE ref_outcome_codes (
  value            TEXT PRIMARY KEY,
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT, WITHOUT ROWID;

-- result_schemas: one row per output_contract id, pinned to the SHA-256 of its schema's canonical JSON (JCS); a
-- registered id with other bytes refuses startup. result_routing_keys is the schema's status enum, scoped to its
-- schema so a routing key registered for one schema never validates another's stage_runs.routing_key.
CREATE TABLE result_schemas (
  id               TEXT PRIMARY KEY,
  sha256           TEXT NOT NULL CHECK (length(sha256) = 64),
  schema_json      TEXT NOT NULL CHECK (json_valid(schema_json)), -- schema: the registered result schema's own document
  origin           TEXT NOT NULL,
  added_seq        INTEGER NOT NULL CHECK (added_seq >= 1)
) STRICT;
CREATE TABLE result_routing_keys (
  schema_id        TEXT NOT NULL REFERENCES result_schemas (id),
  key              TEXT NOT NULL,
  PRIMARY KEY (schema_id, key)
) STRICT, WITHOUT ROWID;

-- outbox: serial per stage_run_id in seq order, except stop_job (X-2); each attempt is claimed through the writer
-- before IO (X-1). A run's stage_run.ended closes every open row of that run: the reporting one done, the others
-- cancelled by that event (G-1). not_before: send_notification is not dispatched earlier (the backoff lives on the
-- command, no timer rows).
CREATE TABLE outbox (
  seq              INTEGER PRIMARY KEY AUTOINCREMENT,
  id               TEXT NOT NULL UNIQUE CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('start_job', 'stop_job', 'run_maintenance', 'send_notification')), -- enum: command.v1.json#/$defs/kind
  task_id          TEXT REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  caused_by_event  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  payload_json     TEXT NOT NULL CHECK (json_valid(payload_json)), -- schema: faro/command.v1#/$defs/payload/<kind>
  state            TEXT NOT NULL CHECK (state IN ('pending', 'dispatched', 'done', 'failed', 'cancelled')), -- enum: local
  attempts         INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  created_at       TEXT NOT NULL CHECK (length(created_at) = 30 AND substr(created_at, 11, 1) = 'T' AND substr(created_at, 20, 1) = '.' AND substr(created_at, 30, 1) = 'Z'),
  not_before       TEXT CHECK (not_before IS NULL OR (length(not_before) = 30 AND substr(not_before, 11, 1) = 'T' AND substr(not_before, 20, 1) = '.' AND substr(not_before, 30, 1) = 'Z')),
  dispatched_at    TEXT CHECK (dispatched_at IS NULL OR (length(dispatched_at) = 30 AND substr(dispatched_at, 11, 1) = 'T' AND substr(dispatched_at, 20, 1) = '.' AND substr(dispatched_at, 30, 1) = 'Z')),
  done_at          TEXT CHECK (done_at IS NULL OR (length(done_at) = 30 AND substr(done_at, 11, 1) = 'T' AND substr(done_at, 20, 1) = '.' AND substr(done_at, 30, 1) = 'Z')),
  result_event_id  TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cancelled_by_event TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state IN ('done', 'failed', 'cancelled')) = (done_at IS NOT NULL)), -- enum: local
  CHECK ((state = 'cancelled') = (cancelled_by_event IS NOT NULL)),
  CHECK (not_before IS NULL OR kind = 'send_notification')
) STRICT;
CREATE INDEX outbox_open ON outbox (stage_run_id, seq) WHERE state IN ('pending', 'dispatched'); -- enum: local

-- work_types: tasks pin a declaration by sha (FR-12). Accounts and repos stay in memory (config.applied).
CREATE TABLE work_types (
  sha256           TEXT PRIMARY KEY CHECK (length(sha256) = 64),
  name             TEXT NOT NULL,
  version          INTEGER NOT NULL CHECK (version >= 1 AND version <= 9007199254740991),
  declaration_json TEXT NOT NULL CHECK (json_valid(declaration_json)), -- schema: faro/work-type.v1
  applied_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  UNIQUE (name, version)
) STRICT;

-- tasks: spec_json is immutable; submit_sha256 is compared on intake replay (X-13). Typed columns only for what
-- queries decide or filter on. Queued at intake; created_at = ts of task.submitted (G-14).
CREATE TABLE tasks (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  seq              INTEGER NOT NULL UNIQUE CHECK (seq >= 1),
  source_kind      TEXT NOT NULL CHECK (source_kind IN ('human', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  source_id        TEXT NOT NULL,
  idempotency_key  TEXT NOT NULL,
  submit_sha256    TEXT NOT NULL CHECK (length(submit_sha256) = 64),
  spec_json        TEXT NOT NULL CHECK (json_valid(spec_json)), -- schema: faro/task-spec.v1
  title            TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 200 AND instr(title, char(0)) = 0),
  work_type_sha256 TEXT NOT NULL REFERENCES work_types (sha256),
  priority_class   TEXT NOT NULL CHECK (priority_class IN ('p1', 'p2', 'p3')), -- enum: common.v1.json#/$defs/priority_class
  tier             TEXT NOT NULL CHECK (tier IN ('S', 'M', 'L')), -- enum: common.v1.json#/$defs/tier
  role             TEXT,
  primary_repo     TEXT CHECK (length(primary_repo) BETWEEN 1 AND 64),
  state            TEXT NOT NULL CHECK (state IN ('queued', 'running', 'blocked', 'done', 'cancelled')), -- enum: common.v1.json#/$defs/task_state
  pending_intent   TEXT CHECK (pending_intent IN ('cancel')), -- enum: common.v1.json#/$defs/pending_intent
  outcome_code     TEXT REFERENCES ref_outcome_codes (value), -- ref: common.v1.json#/$defs/outcome_code
  outcome_json     TEXT CHECK (json_valid(outcome_json)), -- schema: faro/common.v1#/$defs/outcome
  current_stage    TEXT,
  enqueued_at      TEXT NOT NULL CHECK (length(enqueued_at) = 30 AND substr(enqueued_at, 11, 1) = 'T' AND substr(enqueued_at, 20, 1) = '.' AND substr(enqueued_at, 30, 1) = 'Z'),
  enqueue_seq      INTEGER NOT NULL CHECK (enqueue_seq >= 1),
  created_at       TEXT NOT NULL CHECK (length(created_at) = 30 AND substr(created_at, 11, 1) = 'T' AND substr(created_at, 20, 1) = '.' AND substr(created_at, 30, 1) = 'Z'),
  updated_at       TEXT NOT NULL CHECK (length(updated_at) = 30 AND substr(updated_at, 11, 1) = 'T' AND substr(updated_at, 20, 1) = '.' AND substr(updated_at, 30, 1) = 'Z'),
  closed_at        TEXT CHECK (closed_at IS NULL OR (length(closed_at) = 30 AND substr(closed_at, 11, 1) = 'T' AND substr(closed_at, 20, 1) = '.' AND substr(closed_at, 30, 1) = 'Z')),
  -- rerun_of_task_id: the task an explicit rerun repeats.
  rerun_of_task_id TEXT REFERENCES tasks (id),
  UNIQUE (source_kind, source_id, idempotency_key),
  CHECK ((state IN ('done', 'cancelled')) = (closed_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((state IN ('done', 'cancelled')) = (outcome_code IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((outcome_code IS NULL) = (outcome_json IS NULL))
) STRICT;
CREATE INDEX tasks_queue ON tasks (priority_class, enqueue_seq) WHERE state = 'queued';

-- stage_runs: one attempt of one stage; the stage-run.v1 read model. Usage lives only in invocations (X-19). The
-- repo lease is two columns plus a partial unique index: one active holder per repo, freed by the terminal state,
-- which is reported only once the unit is inactive (F-7). Fencing token = seq of the admitting event (G-8).
CREATE TABLE stage_runs (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage            TEXT NOT NULL,
  kind             TEXT NOT NULL REFERENCES ref_stage_kinds (value), -- ref: common.v1.json#/$defs/stage_kind
  attempt          INTEGER NOT NULL CHECK (attempt >= 1),
  state            TEXT NOT NULL CHECK (state IN ('waiting', 'starting', 'running', 'stopping', 'succeeded', 'failed', 'stopped')), -- enum: common.v1.json#/$defs/stage_run_state
  created_seq      INTEGER NOT NULL UNIQUE CHECK (created_seq >= 1),
  retry_after      TEXT CHECK (retry_after IS NULL OR (length(retry_after) = 30 AND substr(retry_after, 11, 1) = 'T' AND substr(retry_after, 20, 1) = '.' AND substr(retry_after, 30, 1) = 'Z')),
  failure_class    TEXT REFERENCES ref_failure_classes (value), -- ref: common.v1.json#/$defs/failure_class
  failure_signature TEXT CHECK (length(failure_signature) = 64),
  stop_cause       TEXT CHECK (stop_cause IN ('cancel', 'capacity_lost')), -- enum: common.v1.json#/$defs/stop_cause
  resolved_cli     TEXT REFERENCES ref_clis (value), -- ref: common.v1.json#/$defs/cli
  resolved_model   TEXT,
  resolved_effort  TEXT REFERENCES ref_efforts (value), -- ref: common.v1.json#/$defs/effort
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
  workspace_path   TEXT UNIQUE CHECK (substr(workspace_path, 1, 1) = '/'),
  temp_dir         TEXT UNIQUE CHECK (substr(temp_dir, 1, 1) = '/'),
  pid              INTEGER CHECK (pid > 0),
  pid_start_time   INTEGER CHECK (pid_start_time >= 0),
  boot_id          TEXT CHECK (length(boot_id) = 36),
  -- Capacity from the resource broker. broker_ref is the adapter's own reference, never interpreted here; the other
  -- columns are the latest accepted observation. broker_pending is set before a request is sent and cleared once a
  -- reference is stored or the request is settled, so an unanswered request is repeated, never forgotten. The
  -- broker history generation is always 0 and is never stored (INV-21); a regression halts the import instead.
  broker_ref       TEXT CHECK (json_valid(broker_ref)), -- schema: faro/common.v1#/$defs/broker_ref
  broker_pending   INTEGER NOT NULL DEFAULT 0 CHECK (broker_pending IN (0, 1)),
  broker_status    TEXT CHECK (broker_status IN ('waiting', 'held', 'lost', 'ended')), -- enum: common.v1.json#/$defs/broker_status
  broker_reason    TEXT CHECK (broker_reason IN ('released', 'cancelled', 'expired', 'timeout', 'revoked', 'denied', 'unknown')), -- enum: common.v1.json#/$defs/broker_reason
  broker_version   INTEGER CHECK (broker_version >= 0),
  broker_settled   INTEGER NOT NULL DEFAULT 0 CHECK (broker_settled IN (0, 1)),
  broker_waited_ms INTEGER CHECK (broker_waited_ms >= 0),
  broker_usage     TEXT CHECK (json_valid(broker_usage)), -- schema: faro/common.v1#/$defs/broker_usage
  repo_lease_repo_id TEXT,
  repo_lease_fencing_token INTEGER CHECK (repo_lease_fencing_token >= 1),
  resumed_from     TEXT REFERENCES stage_runs (id),
  created_at       TEXT NOT NULL CHECK (length(created_at) = 30 AND substr(created_at, 11, 1) = 'T' AND substr(created_at, 20, 1) = '.' AND substr(created_at, 30, 1) = 'Z'),
  started_at       TEXT CHECK (started_at IS NULL OR (length(started_at) = 30 AND substr(started_at, 11, 1) = 'T' AND substr(started_at, 20, 1) = '.' AND substr(started_at, 30, 1) = 'Z')),
  ended_at         TEXT CHECK (ended_at IS NULL OR (length(ended_at) = 30 AND substr(ended_at, 11, 1) = 'T' AND substr(ended_at, 20, 1) = '.' AND substr(ended_at, 30, 1) = 'Z')),
  running_s        INTEGER NOT NULL DEFAULT 0 CHECK (running_s >= 0),
  transcript_path  TEXT CHECK (substr(transcript_path, 1, 1) = '/'),
  transcript_sha256 TEXT CHECK (length(transcript_sha256) = 64),
  transcript_bytes INTEGER CHECK (transcript_bytes >= 0),
  transcript_offset_start INTEGER CHECK (transcript_offset_start >= 0),
  transcript_offset_end INTEGER CHECK (transcript_offset_end >= transcript_offset_start),
  result_schema    TEXT REFERENCES result_schemas (id), -- ref: common.v1.json#/$defs/output_contract
  result_json      TEXT CHECK (json_valid(result_json)), -- schema: the $id in result_schema
  routing_key      TEXT, -- ref: common.v1.json#/$defs/stage_outcome
  tree_sha         TEXT CHECK (length(tree_sha) = 40),
  limit_windows_json TEXT CHECK (json_valid(limit_windows_json)), -- schema: faro/event.v1#/$defs/payload/stage_run_ended/properties/limit_windows
  UNIQUE (task_id, stage, attempt),
  CHECK ((state = 'failed') = (failure_class IS NOT NULL)),
  CHECK (state <> 'stopped' OR stop_cause = 'cancel'),
  CHECK ((state = 'succeeded') = (result_json IS NOT NULL AND routing_key IS NOT NULL)),
  CHECK ((result_json IS NULL) = (result_schema IS NULL)),
  CHECK ((state IN ('succeeded', 'failed', 'stopped')) = (ended_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_stage_run_state
  CHECK ((resolved_cli IS NULL) = (account_id IS NULL)),
  CHECK ((repo_lease_repo_id IS NULL) = (repo_lease_fencing_token IS NULL)),
  CHECK (broker_status IS NULL OR (broker_ref IS NOT NULL AND broker_version IS NOT NULL)),
  CHECK (broker_reason IS NULL OR broker_status IS NOT NULL),
  FOREIGN KEY (result_schema, routing_key) REFERENCES result_routing_keys (schema_id, key)
) STRICT;
CREATE INDEX stage_runs_task ON stage_runs (task_id, created_seq);
CREATE INDEX stage_runs_active ON stage_runs (state, created_seq) WHERE state IN ('waiting', 'starting', 'running', 'stopping'); -- enum: common.v1.json#/$defs/active_stage_run_state
CREATE UNIQUE INDEX stage_runs_repo_lease ON stage_runs (repo_lease_repo_id) WHERE repo_lease_repo_id IS NOT NULL AND state IN ('starting', 'running', 'stopping'); -- enum: local
CREATE INDEX stage_runs_open_broker ON stage_runs (created_seq) WHERE broker_ref IS NOT NULL AND broker_settled = 0;

-- invocations: one CLI process per row: usage and the raw stdout/stderr refs (runs/<hex>/inv-<n>.std{out,err}).
CREATE TABLE invocations (
  stage_run_id     TEXT NOT NULL REFERENCES stage_runs (id),
  n                INTEGER NOT NULL CHECK (n >= 1),
  kind             TEXT NOT NULL CHECK (kind IN ('initial', 'repair', 'resume')), -- enum: common.v1.json#/$defs/invocation_kind
  session_id       TEXT,
  started_at       TEXT NOT NULL CHECK (length(started_at) = 30 AND substr(started_at, 11, 1) = 'T' AND substr(started_at, 20, 1) = '.' AND substr(started_at, 30, 1) = 'Z'),
  ended_at         TEXT CHECK (ended_at IS NULL OR (length(ended_at) = 30 AND substr(ended_at, 11, 1) = 'T' AND substr(ended_at, 20, 1) = '.' AND substr(ended_at, 30, 1) = 'Z')),
  exit_code        INTEGER,
  terminal_event   INTEGER NOT NULL CHECK (terminal_event IN (0, 1)),
  model_reported   TEXT,
  input_tokens     INTEGER NOT NULL CHECK (input_tokens >= 0),
  output_tokens    INTEGER NOT NULL CHECK (output_tokens >= 0),
  cache_read_tokens INTEGER NOT NULL CHECK (cache_read_tokens >= 0),
  cache_write_tokens INTEGER NOT NULL CHECK (cache_write_tokens >= 0),
  reasoning_tokens INTEGER CHECK (reasoning_tokens >= 0),
  cost_usd         TEXT CHECK (cost_usd IS NULL OR (length(cost_usd) BETWEEN 1 AND 32 AND substr(cost_usd, 1, 1) <> '-')),
  reported_total_cost_usd TEXT CHECK (reported_total_cost_usd IS NULL OR (length(reported_total_cost_usd) BETWEEN 1 AND 32 AND substr(reported_total_cost_usd, 1, 1) <> '-')),
  usage_partial    INTEGER NOT NULL CHECK (usage_partial IN (0, 1)),
  stdout_sha256    TEXT NOT NULL CHECK (length(stdout_sha256) = 64),
  stdout_bytes     INTEGER NOT NULL CHECK (stdout_bytes >= 0),
  stderr_sha256    TEXT NOT NULL CHECK (length(stderr_sha256) = 64),
  stderr_bytes     INTEGER NOT NULL CHECK (stderr_bytes >= 0),
  event_id         TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (stage_run_id, n)
) STRICT, WITHOUT ROWID;

-- gates: options_json holds gate.v1 option objects; their meaning comes from x-faro-gate-kinds (F-19). A deadline
-- exists only when the default may apply by itself (Q3).
CREATE TABLE gates (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  kind             TEXT NOT NULL CHECK (kind IN ('decision', 'failure')), -- enum: common.v1.json#/$defs/gate_kind
  state            TEXT NOT NULL CHECK (state IN ('open', 'resolved', 'cancelled')), -- enum: common.v1.json#/$defs/gate_state
  question         TEXT NOT NULL CHECK (length(question) BETWEEN 1 AND 4000 AND instr(question, char(0)) = 0),
  options_json     TEXT NOT NULL CHECK (json_valid(options_json)), -- schema: faro/gate.v1#/properties/options
  default_option   TEXT NOT NULL,
  deadline         TEXT CHECK (deadline IS NULL OR (length(deadline) = 30 AND substr(deadline, 11, 1) = 'T' AND substr(deadline, 20, 1) = '.' AND substr(deadline, 30, 1) = 'Z')),
  allowed_actors_json TEXT NOT NULL CHECK (json_valid(allowed_actors_json) AND json_array_length(allowed_actors_json) >= 1), -- schema: faro/gate.v1#/properties/allowed_actors
  context_json     TEXT NOT NULL CHECK (json_valid(context_json)), -- schema: faro/gate.v1#/$defs/context
  opened_event_id  TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  opened_at        TEXT NOT NULL CHECK (length(opened_at) = 30 AND substr(opened_at, 11, 1) = 'T' AND substr(opened_at, 20, 1) = '.' AND substr(opened_at, 30, 1) = 'Z'),
  answer_option    TEXT,
  answer_actor_kind TEXT CHECK (answer_actor_kind IN ('human', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  answer_actor_id  TEXT,
  answer_reason    TEXT,
  answer_event_id  TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  closed_at        TEXT CHECK (closed_at IS NULL OR (length(closed_at) = 30 AND substr(closed_at, 11, 1) = 'T' AND substr(closed_at, 20, 1) = '.' AND substr(closed_at, 30, 1) = 'Z')),
  CHECK ((state = 'open') = (closed_at IS NULL)),
  CHECK ((state = 'resolved') = (answer_option IS NOT NULL)),
  CHECK (deadline IS NULL OR default_option IN ('cancel')) -- enum: common.v1.json#/$defs/auto_default_option
) STRICT;
CREATE UNIQUE INDEX gates_one_open ON gates (task_id) WHERE state = 'open';
CREATE INDEX gates_deadline ON gates (deadline) WHERE state = 'open' AND deadline IS NOT NULL;

-- switches: one row per switch.set; the active row of a kind has superseded_at NULL. Pause history (rows with
-- value 1) gives the paused share of a wait (G-14).
CREATE TABLE switches (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL CHECK (kind IN ('pause', 'agent_slots')), -- enum: common.v1.json#/$defs/switch_kind
  value_int        INTEGER CHECK (value_int BETWEEN 0 AND 64),
  cause            TEXT NOT NULL CHECK (cause IN ('operator', 'expired')), -- enum: event.v1.json#/$defs/payload/switch_set/properties/cause
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('human', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  reason           TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 2000 AND instr(reason, char(0)) = 0),
  created_at       TEXT NOT NULL CHECK (length(created_at) = 30 AND substr(created_at, 11, 1) = 'T' AND substr(created_at, 20, 1) = '.' AND substr(created_at, 30, 1) = 'Z'),
  expires_at       TEXT CHECK (expires_at IS NULL OR (length(expires_at) = 30 AND substr(expires_at, 11, 1) = 'T' AND substr(expires_at, 20, 1) = '.' AND substr(expires_at, 30, 1) = 'Z')),
  superseded_at    TEXT CHECK (superseded_at IS NULL OR (length(superseded_at) = 30 AND substr(superseded_at, 11, 1) = 'T' AND substr(superseded_at, 20, 1) = '.' AND substr(superseded_at, 30, 1) = 'Z')),
  set_event_id     TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK (kind <> 'pause' OR value_int BETWEEN 0 AND 1)
) STRICT;
CREATE UNIQUE INDEX switches_active ON switches (kind) WHERE superseded_at IS NULL;

-- alerts: stateful conditions of the health checker and of the broker adapter, each raised and cleared (G-13).
CREATE TABLE alerts (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  kind             TEXT NOT NULL REFERENCES ref_alert_kinds (value), -- ref: common.v1.json#/$defs/alert_kind
  subject          TEXT NOT NULL CHECK (length(subject) BETWEEN 1 AND 256 AND instr(subject, char(0)) = 0),
  severity         TEXT NOT NULL CHECK (severity IN ('warning', 'alert')), -- enum: event.v1.json#/$defs/payload/alert_raised/properties/severity
  raised_event_id  TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE UNIQUE INDEX alerts_open ON alerts (kind, subject) WHERE cleared_event_id IS NULL;

-- broker_cursor: a broker adapter's event resume point (G-13), owned by the engine; set in the transaction of each
-- import (broker.event_imported) and by informational events without one.
CREATE TABLE broker_cursor (
  host_id          TEXT PRIMARY KEY CHECK (length(host_id) BETWEEN 1 AND 63),
  instance_id      TEXT NOT NULL CHECK (length(instance_id) = 36),
  seq              INTEGER NOT NULL CHECK (seq >= 0),
  updated_at       TEXT NOT NULL CHECK (length(updated_at) = 30 AND substr(updated_at, 11, 1) = 'T' AND substr(updated_at, 20, 1) = '.' AND substr(updated_at, 30, 1) = 'Z')
) STRICT;
