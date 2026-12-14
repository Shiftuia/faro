-- A check whose grant-now request for host capacity the broker declined ends `stopped` with stop_cause `not_placed`
-- (task 24524). SQLite cannot widen a CHECK list in place, so stage_runs is rebuilt as 0005 did for `halted`: copy,
-- drop, rename. store.Migrate runs a migration with foreign keys off and checks them before the commit. The columns
-- 0006 and 0008 appended keep their place at the end, so the copy by position holds.
CREATE TABLE stage_runs_new (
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
  stop_cause       TEXT CHECK (stop_cause IN ('cancel', 'capacity_lost', 'halted', 'not_placed')), -- enum: common.v1.json#/$defs/stop_cause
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
  output_json      TEXT CHECK (json_valid(output_json)), -- schema: faro/common.v1#/$defs/stage_output
  failure_detail   TEXT CHECK (length(failure_detail) BETWEEN 1 AND 1000),
  release_failed   TEXT CHECK (length(release_failed) BETWEEN 1 AND 1000),
  UNIQUE (task_id, stage, attempt),
  CHECK ((state = 'failed') = (failure_class IS NOT NULL)),
  CHECK (state <> 'stopped' OR stop_cause IN ('cancel', 'halted', 'not_placed')), -- enum: local
  CHECK ((state = 'succeeded') = (result_json IS NOT NULL AND routing_key IS NOT NULL)),
  CHECK ((result_json IS NULL) = (result_schema IS NULL)),
  CHECK ((state IN ('succeeded', 'failed', 'stopped')) = (ended_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_stage_run_state
  CHECK ((resolved_cli IS NULL) = (account_id IS NULL)),
  CHECK ((repo_lease_repo_id IS NULL) = (repo_lease_fencing_token IS NULL)),
  CHECK (broker_status IS NULL OR (broker_ref IS NOT NULL AND broker_version IS NOT NULL)),
  CHECK (broker_reason IS NULL OR broker_status IS NOT NULL),
  FOREIGN KEY (result_schema, routing_key) REFERENCES result_routing_keys (schema_id, key)
) STRICT;
INSERT INTO stage_runs_new SELECT * FROM stage_runs;
DROP TABLE stage_runs;
ALTER TABLE stage_runs_new RENAME TO stage_runs;
CREATE INDEX stage_runs_task ON stage_runs (task_id, created_seq);
CREATE INDEX stage_runs_active ON stage_runs (state, created_seq) WHERE state IN ('waiting', 'starting', 'running', 'stopping'); -- enum: common.v1.json#/$defs/active_stage_run_state
CREATE UNIQUE INDEX stage_runs_repo_lease ON stage_runs (repo_lease_repo_id) WHERE repo_lease_repo_id IS NOT NULL AND state IN ('starting', 'running', 'stopping'); -- enum: local
CREATE INDEX stage_runs_open_broker ON stage_runs (created_seq) WHERE broker_ref IS NOT NULL AND broker_settled = 0;
CREATE INDEX stage_runs_broker_work ON stage_runs (created_seq) WHERE broker_settled = 0 AND (broker_ref IS NOT NULL OR broker_pending = 1 OR state IN ('starting', 'running')); -- enum: local
