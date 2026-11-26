-- faro task store, schema 1 (ADR-0001 §3, ADR-0002, plan §5.7).
-- Rules: one writer (the engine); every enum is a CHECK whose `-- enum:` marker names the schema enum it mirrors
-- (scripts/validate_contracts.py compares them); JSON columns only for schema-validated payloads, each with a
-- `schema:` comment and json_valid(); timestamps are RFC 3339 UTC text ending in Z; booleans are 0/1.
-- Owner of every table and the events that change it: docs/db.md.
-- *_event_id foreign keys are DEFERRABLE because state rows and their event are written in one transaction.

-- +goose Up

-- ------------------------------------------------------------------ append-only log and outbox
CREATE TABLE events (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  ts               TEXT NOT NULL CHECK (ts LIKE '____-__-__T__:__:__%Z'),
  kind             TEXT NOT NULL CHECK (kind IN ('task.submitted', 'task.edited', 'task.released', 'task.parked', 'task.claimed',
                     'task.held', 'task.cancelled', 'task.closed', 'task.blocked', 'task.requeued', 'dep.linked', 'dep.unlinked',
                     'dep.failed', 'comment.added', 'steer.delivered', 'stage_run.created', 'stage_run.admitted', 'runner.started',
                     'runner.session', 'stage_run.stop_requested', 'stage_run.succeeded', 'stage_run.failed', 'stage_run.stopped',
                     'stage_run.lost', 'quota.snapshot', 'cooldown.started', 'cooldown.cleared', 'account.auth_failed',
                     'account.auth_restored', 'repo_lease.acquired', 'repo_lease.released', 'hostres_lease.requested',
                     'hostres_lease.granted', 'hostres_lease.released', 'hostres_lease.lost', 'hostres_lease.yield_requested',
                     'gate.opened', 'gate.reminded', 'gate.resolved', 'gate.cancelled', 'checks.rerun_allowed', 'integration.landed',
                     'integration.partial', 'workspace.created', 'workspace.removed', 'artifact.recorded', 'timer.fired', 'switch.set',
                     'switch.cleared', 'switch.expired', 'config.applied', 'alert.raised', 'alert.cleared', 'notification.sent',
                     'notification.failed', 'gc.completed', 'gc.failed', 'backup.completed', 'backup.failed', 'self_deploy.requested',
                     'self_deploy.started', 'self_deploy.verified', 'self_deploy.rolled_back', 'command.dispatched', 'command.failed',
                     'event.rejected')), -- enum: event.v1.json#/$defs/kind
  task_id          TEXT,
  stage_run_id     TEXT,
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  causation_id     TEXT,
  causation_kind   TEXT CHECK (causation_kind IN ('event', 'command')), -- enum: local
  correlation_id   TEXT,
  idempotency_key  TEXT,
  payload_json     TEXT NOT NULL CHECK (json_valid(payload_json)), -- schema: faro/event.v1#/$defs/payload/<kind>
  CHECK ((causation_id IS NULL) = (causation_kind IS NULL)),
  CHECK (causation_id IS NOT NULL OR actor_kind IN ('dima', 'randy', 'external'))
) STRICT;
CREATE UNIQUE INDEX events_actor_idem ON events (actor_kind, actor_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX events_command_result ON events (causation_id, kind) WHERE causation_kind = 'command';
CREATE INDEX events_task ON events (task_id, id) WHERE task_id IS NOT NULL;
CREATE INDEX events_kind ON events (kind, id);

CREATE TABLE outbox (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  kind             TEXT NOT NULL CHECK (kind IN ('start_job', 'stop_job', 'acquire_lease', 'release_lease', 'deliver_steer',
                     'send_notification', 'post_callback', 'fetch_usage_snapshot', 'run_gc', 'run_backup', 'self_deploy',
                     'remove_workspace')), -- enum: command.v1.json#/$defs/kind
  task_id          TEXT REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  caused_by_event  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  payload_json     TEXT NOT NULL CHECK (json_valid(payload_json)), -- schema: faro/command.v1#/$defs/payload/<kind>
  state            TEXT NOT NULL CHECK (state IN ('pending', 'dispatched', 'done', 'failed')), -- enum: local
  attempts         INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  created_at       TEXT NOT NULL,
  dispatched_at    TEXT,
  done_at          TEXT,
  result_event_id  TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state IN ('done', 'failed')) = (done_at IS NOT NULL))
) STRICT;
CREATE INDEX outbox_open ON outbox (state, created_at) WHERE state IN ('pending', 'dispatched');

-- ------------------------------------------------------------------ registries from config (config.applied)
CREATE TABLE repos (
  id               TEXT PRIMARY KEY CHECK (id GLOB '[a-z0-9]*' AND length(id) <= 64),
  path             TEXT NOT NULL UNIQUE CHECK (path LIKE '/%'),
  remote           TEXT NOT NULL,
  main_branch      TEXT NOT NULL,
  live_path        TEXT CHECK (live_path LIKE '/%'),
  fencing_seq      INTEGER NOT NULL DEFAULT 0 CHECK (fencing_seq >= 0),
  config_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;

CREATE TABLE work_types (
  sha256           TEXT PRIMARY KEY CHECK (length(sha256) = 64),
  name             TEXT NOT NULL,
  version          INTEGER NOT NULL CHECK (version >= 1),
  phase            TEXT NOT NULL CHECK (phase IN ('F3', 'F4', 'F5', 'F6')), -- enum: work-type.v1.json#/properties/phase
  declaration_json TEXT NOT NULL CHECK (json_valid(declaration_json)), -- schema: faro/work-type.v1
  config_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  UNIQUE (name, version, sha256)
) STRICT;

CREATE TABLE accounts (
  id               TEXT PRIMARY KEY,
  cli              TEXT NOT NULL CHECK (cli IN ('claude', 'codex', 'agy')), -- enum: common.v1.json#/$defs/cli
  credential_home  TEXT NOT NULL CHECK (credential_home LIKE '/%'),
  max_concurrent   INTEGER NOT NULL CHECK (max_concurrent BETWEEN 1 AND 16),
  enabled          INTEGER NOT NULL CHECK (enabled IN (0, 1)),
  auth_state       TEXT NOT NULL DEFAULT 'ok' CHECK (auth_state IN ('ok', 'auth_failed')), -- enum: api-read.v1.json#/$defs/routing_status/properties/accounts/items/properties/auth_state
  auth_failed_credential_sha256 TEXT CHECK (length(auth_failed_credential_sha256) = 64),
  config_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((auth_state = 'auth_failed') = (auth_failed_credential_sha256 IS NOT NULL))
) STRICT;

CREATE TABLE pools (
  id               TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 128),
  session_min_pct  REAL NOT NULL CHECK (session_min_pct BETWEEN 0 AND 100),
  weekly_min_pct   REAL NOT NULL CHECK (weekly_min_pct BETWEEN 0 AND 100),
  max_age_s        INTEGER NOT NULL CHECK (max_age_s >= 60),
  config_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;

CREATE TABLE account_pools (
  account_id       TEXT NOT NULL REFERENCES accounts (id),
  pool_id          TEXT NOT NULL REFERENCES pools (id),
  PRIMARY KEY (account_id, pool_id)
) STRICT, WITHOUT ROWID;

-- ------------------------------------------------------------------ routing facts
CREATE TABLE quota_snapshots (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  collected_at     TEXT NOT NULL CHECK (collected_at LIKE '%Z'),
  event_id         TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX quota_snapshots_collected ON quota_snapshots (collected_at);

CREATE TABLE quota_snapshot_pools (
  snapshot_id            TEXT NOT NULL REFERENCES quota_snapshots (id),
  pool_id                TEXT NOT NULL REFERENCES pools (id),
  session_remaining_pct  REAL CHECK (session_remaining_pct BETWEEN 0 AND 100),
  weekly_remaining_pct   REAL CHECK (weekly_remaining_pct BETWEEN 0 AND 100),
  session_resets_at      TEXT,
  weekly_resets_at       TEXT,
  PRIMARY KEY (snapshot_id, pool_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX quota_snapshot_pools_pool ON quota_snapshot_pools (pool_id, snapshot_id);

CREATE TABLE cooldowns (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  account_id       TEXT NOT NULL REFERENCES accounts (id),
  pool_id          TEXT NOT NULL REFERENCES pools (id),
  until            TEXT NOT NULL CHECK (until LIKE '%Z'),
  source_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  started_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_cause    TEXT CHECK (cleared_cause IN ('reset_passed', 'fresh_snapshot')), -- enum: event.v1.json#/$defs/payload/cooldown.cleared/properties/cause
  cleared_snapshot_id TEXT REFERENCES quota_snapshots (id),
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((cleared_cause IS NULL) = (cleared_event_id IS NULL))
) STRICT;
CREATE UNIQUE INDEX cooldowns_active ON cooldowns (account_id, pool_id) WHERE cleared_event_id IS NULL;

-- ------------------------------------------------------------------ tasks
CREATE TABLE tasks (
  id               TEXT PRIMARY KEY CHECK (id GLOB 'f_[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
  source_kind      TEXT NOT NULL CHECK (source_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  source_id        TEXT NOT NULL,
  idempotency_key  TEXT NOT NULL,
  payload_sha256   TEXT NOT NULL CHECK (length(payload_sha256) = 64),
  title            TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  brief_md         TEXT NOT NULL,
  work_type_sha256 TEXT NOT NULL REFERENCES work_types (sha256),
  priority_class   TEXT NOT NULL CHECK (priority_class IN ('p1', 'p2', 'p3')), -- enum: common.v1.json#/$defs/priority_class
  tier             TEXT NOT NULL CHECK (tier IN ('S', 'M', 'L')), -- enum: common.v1.json#/$defs/tier
  role             TEXT,
  pin_cli          TEXT CHECK (pin_cli IN ('claude', 'codex', 'agy')), -- enum: common.v1.json#/$defs/cli
  pin_model        TEXT,
  pin_effort       TEXT CHECK (pin_effort IN ('minimal', 'low', 'medium', 'high', 'xhigh', 'max')), -- enum: common.v1.json#/$defs/effort
  exclusive        INTEGER NOT NULL CHECK (exclusive IN (0, 1)),
  commit_policy    TEXT NOT NULL CHECK (commit_policy IN ('required', 'optional')), -- enum: common.v1.json#/$defs/commit_policy
  notify_adapter   TEXT CHECK (notify_adapter IN ('discord')), -- enum: common.v1.json#/$defs/notify_target/properties/adapter
  notify_target    TEXT,
  opt_plan         INTEGER NOT NULL CHECK (opt_plan IN (0, 1)),
  opt_web          INTEGER NOT NULL CHECK (opt_web IN (0, 1)),
  opt_workspace    TEXT CHECK (opt_workspace IN ('ro-main', 'ro-main-set', 'dir')), -- enum: task-spec.v1.json#/properties/workspace
  opt_deliver      TEXT CHECK (opt_deliver IN ('vault', 'callback', 'none')), -- enum: common.v1.json#/$defs/deliver_target
  target_sha       TEXT CHECK (length(target_sha) = 40),
  reject_if_paused INTEGER NOT NULL CHECK (reject_if_paused IN (0, 1)),
  micro_contract   TEXT,
  micro_input_json TEXT CHECK (json_valid(micro_input_json)), -- schema: the caller's registered input schema for micro_contract
  deadline         TEXT CHECK (deadline LIKE '%Z'),
  callback_url     TEXT,
  state            TEXT NOT NULL CHECK (state IN ('draft', 'queued', 'running', 'held', 'blocked', 'partially_landed', 'done', 'failed',
                     'cancelled')), -- enum: common.v1.json#/$defs/task_state
  outcome_code     TEXT CHECK (outcome_code IN ('landed', 'deployed', 'delivered', 'answered', 'applied', 'no_change', 'partially_landed',
                     'rejected', 'not_applied', 'deadline_exceeded', 'invalid_output', 'limit', 'retry_exhausted', 'gate_failed',
                     'cancelled')), -- enum: common.v1.json#/$defs/outcome_code
  outcome_failure_class TEXT CHECK (outcome_failure_class IN ('limit', 'auth', 'transient', 'stalled', 'lost', 'spawn_error', 'lease_lost',
                     'budget_exhausted', 'invalid_output', 'protocol_error', 'permission_violation')), -- enum: common.v1.json#/$defs/failure_class
  outcome_delivery_ref TEXT,
  outcome_gate_id  TEXT,
  current_stage    TEXT,
  enqueued_at      TEXT,
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL,
  closed_at        TEXT,
  legacy_ref       TEXT UNIQUE CHECK (legacy_ref GLOB 't_*'),
  needs_rewrite    INTEGER NOT NULL DEFAULT 0 CHECK (needs_rewrite IN (0, 1)),
  UNIQUE (source_kind, source_id, idempotency_key),
  CHECK ((state IN ('done', 'failed', 'cancelled')) = (closed_at IS NOT NULL)),
  CHECK ((state IN ('done', 'failed', 'cancelled')) = (outcome_code IS NOT NULL)),
  CHECK (state = 'draft' OR enqueued_at IS NOT NULL OR state = 'cancelled'),
  CHECK ((micro_contract IS NULL) = (micro_input_json IS NULL)),
  CHECK (pin_model IS NULL OR pin_cli IS NOT NULL)
) STRICT;
CREATE INDEX tasks_queue ON tasks (priority_class, enqueued_at, id) WHERE state = 'queued';
CREATE INDEX tasks_state ON tasks (state, updated_at);
CREATE INDEX tasks_closed ON tasks (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX tasks_work_type ON tasks (work_type_sha256, state);

CREATE TABLE task_repos (
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  repo_id          TEXT NOT NULL REFERENCES repos (id),
  kind             TEXT NOT NULL CHECK (kind IN ('primary', 'extra')), -- enum: common.v1.json#/$defs/repo_kind
  position         INTEGER NOT NULL CHECK (position >= 0),
  PRIMARY KEY (task_id, repo_id),
  UNIQUE (task_id, position)
) STRICT, WITHOUT ROWID;
CREATE UNIQUE INDEX task_repos_one_primary ON task_repos (task_id) WHERE kind = 'primary';
CREATE INDEX task_repos_repo ON task_repos (repo_id, task_id);

CREATE TABLE task_acceptance (
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  ac_id            TEXT NOT NULL CHECK (ac_id GLOB 'AC-[1-9]*'),
  text             TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 2000),
  position         INTEGER NOT NULL CHECK (position >= 0),
  PRIMARY KEY (task_id, ac_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE task_grants (
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  kind             TEXT NOT NULL CHECK (kind IN ('deploy')), -- enum: local
  repo_id          TEXT NOT NULL REFERENCES repos (id),
  PRIMARY KEY (task_id, kind, repo_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE task_deps (
  parent           TEXT NOT NULL REFERENCES tasks (id),
  child            TEXT NOT NULL REFERENCES tasks (id),
  linked_event_id  TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  PRIMARY KEY (parent, child),
  CHECK (parent <> child)
) STRICT, WITHOUT ROWID;
CREATE INDEX task_deps_child ON task_deps (child, parent);

CREATE TABLE task_comments (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('note', 'steer', 'answer')), -- enum: common.v1.json#/$defs/comment_kind
  body             TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 16384),
  created_at       TEXT NOT NULL,
  event_id         TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  delivered_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK (kind <> 'steer' OR actor_kind IN ('dima', 'randy')),
  CHECK (kind = 'steer' OR delivered_event_id IS NULL)
) STRICT;
CREATE INDEX task_comments_task ON task_comments (task_id, created_at);
CREATE INDEX task_comments_undelivered ON task_comments (task_id) WHERE kind = 'steer' AND delivered_event_id IS NULL;

-- Full-text search over title, brief and comments (ADR-0002 Consequences). Rows written by the engine with the
-- task.submitted / task.edited / comment.added event; not a source of truth.
CREATE VIRTUAL TABLE task_search USING fts5 (task_id UNINDEXED, field UNINDEXED, body, tokenize = 'unicode61');

-- ------------------------------------------------------------------ workspaces, stage runs
CREATE TABLE workspaces (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  kind             TEXT NOT NULL CHECK (kind IN ('worktree', 'worktree-set', 'ro-main', 'ro-main-set', 'dir', 'host-ro', 'none')), -- enum: common.v1.json#/$defs/workspace_kind
  repo_id          TEXT REFERENCES repos (id),
  path             TEXT NOT NULL UNIQUE CHECK (path LIKE '/%'),
  base_sha         TEXT CHECK (length(base_sha) = 40),
  branch           TEXT CHECK (branch GLOB 'faro/f_*'),
  state            TEXT NOT NULL CHECK (state IN ('creating', 'ready', 'removed')), -- enum: common.v1.json#/$defs/workspace_state
  created_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  removed_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state = 'removed') = (removed_event_id IS NOT NULL))
) STRICT;
CREATE INDEX workspaces_task ON workspaces (task_id);
CREATE INDEX workspaces_live ON workspaces (state) WHERE state <> 'removed';

CREATE TABLE stage_runs (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage            TEXT NOT NULL,
  kind             TEXT NOT NULL CHECK (kind IN ('plan', 'execute', 'checks', 'review', 'gate', 'integrate', 'deploy', 'verify', 'deliver')), -- enum: common.v1.json#/$defs/stage_kind
  attempt          INTEGER NOT NULL CHECK (attempt >= 1),
  state            TEXT NOT NULL CHECK (state IN ('waiting', 'starting', 'running', 'stopping', 'succeeded', 'failed', 'stopped', 'lost')), -- enum: common.v1.json#/$defs/stage_run_state
  failure_class    TEXT CHECK (failure_class IN ('limit', 'auth', 'transient', 'stalled', 'lost', 'spawn_error', 'lease_lost', 'budget_exhausted',
                     'invalid_output', 'protocol_error', 'permission_violation')), -- enum: common.v1.json#/$defs/failure_class
  failure_signature TEXT CHECK (length(failure_signature) = 64),
  stop_cause       TEXT CHECK (stop_cause IN ('hold', 'cancel', 'yield', 'deadline', 'stall', 'budget', 'lease_lost')), -- enum: common.v1.json#/$defs/stop_cause
  stop_reason      TEXT CHECK (stop_reason IN ('hold', 'cancel', 'yield', 'deadline')), -- enum: common.v1.json#/$defs/stop_reason
  resolved_cli     TEXT CHECK (resolved_cli IN ('claude', 'codex', 'agy')), -- enum: common.v1.json#/$defs/cli
  resolved_model   TEXT,
  resolved_effort  TEXT CHECK (resolved_effort IN ('minimal', 'low', 'medium', 'high', 'xhigh', 'max')), -- enum: common.v1.json#/$defs/effort
  account_id       TEXT REFERENCES accounts (id),
  route_source     TEXT CHECK (route_source IN ('task_pin', 'role_default', 'routing_table', 'resume')), -- enum: event.v1.json#/$defs/payload/stage_run.admitted/properties/resolved/anyOf/0/properties/source
  role             TEXT,
  prompt_sha256    TEXT CHECK (length(prompt_sha256) = 64),
  agent_skills_commit TEXT CHECK (length(agent_skills_commit) = 40),
  session_id       TEXT,
  cli_version      TEXT,
  cli_version_untested INTEGER NOT NULL DEFAULT 0 CHECK (cli_version_untested IN (0, 1)),
  unit             TEXT UNIQUE,
  pid              INTEGER CHECK (pid > 0),
  pid_start_time   INTEGER CHECK (pid_start_time >= 0),
  boot_id          TEXT CHECK (length(boot_id) = 32),
  hostres_client_request_id TEXT UNIQUE,
  hostres_lease_state TEXT CHECK (hostres_lease_state IN ('requested', 'granted', 'released', 'lost')), -- enum: local
  hostres_lease_id TEXT,
  hostres_slice    TEXT,
  hostres_fencing_token INTEGER,
  repo_lease_fencing_token INTEGER CHECK (repo_lease_fencing_token >= 1),
  workspace_id     TEXT REFERENCES workspaces (id),
  resumed_from     TEXT REFERENCES stage_runs (id),
  enqueued_at      TEXT NOT NULL,
  created_at       TEXT NOT NULL,
  started_at       TEXT,
  ended_at         TEXT,
  running_s        INTEGER NOT NULL DEFAULT 0 CHECK (running_s >= 0),
  input_tokens     INTEGER CHECK (input_tokens >= 0),
  output_tokens    INTEGER CHECK (output_tokens >= 0),
  cache_read_tokens INTEGER CHECK (cache_read_tokens >= 0),
  cache_write_tokens INTEGER CHECK (cache_write_tokens >= 0),
  cost_usd         REAL CHECK (cost_usd >= 0),
  result_schema    TEXT,
  result_json      TEXT CHECK (json_valid(result_json)), -- schema: named by result_schema (plan.v1, result.*.v1, review.v1, checks.v1, integration.v1, deploy.v1, verify.v1, delivery.v1, micro-result.v1)
  routing_key      TEXT CHECK (routing_key IN ('ready', 'blocked', 'done', 'no_change', 'green', 'red_in_diff', 'red_outside_diff',
                     'red_unattributed', 'overrun', 'infra', 'pass', 'fix', 'escalate', 'landed', 'partial', 'conflict', 'push_rejected',
                     'on_main', 'not_on_main', 'answered', 'declined', 'ok', 'failed', 'proven', 'mismatch', 'probe_failed', 'delivered',
                     'rejected', 'skipped', 'approve', 'reject', 'applied', 'not_applied')), -- enum: common.v1.json#/$defs/stage_outcome
  tree_sha         TEXT CHECK (length(tree_sha) = 40),
  UNIQUE (task_id, stage, attempt),
  CHECK ((state = 'failed') = (failure_class IS NOT NULL)),
  CHECK ((state = 'stopped') = (stop_reason IS NOT NULL)),
  CHECK ((state = 'succeeded') = (result_json IS NOT NULL AND routing_key IS NOT NULL)),
  CHECK ((result_json IS NULL) = (result_schema IS NULL)),
  CHECK ((state IN ('succeeded', 'failed', 'stopped', 'lost')) = (ended_at IS NOT NULL)),
  CHECK ((resolved_cli IS NULL) = (account_id IS NULL))
) STRICT;
CREATE INDEX stage_runs_task ON stage_runs (task_id, created_at);
CREATE INDEX stage_runs_active ON stage_runs (state, created_at) WHERE state IN ('waiting', 'starting', 'running', 'stopping');
CREATE INDEX stage_runs_account_active ON stage_runs (account_id) WHERE state IN ('starting', 'running', 'stopping');
CREATE INDEX stage_runs_insights ON stage_runs (kind, ended_at) WHERE ended_at IS NOT NULL;

CREATE TABLE repo_leases (
  repo_id          TEXT PRIMARY KEY REFERENCES repos (id),
  stage_run_id     TEXT NOT NULL UNIQUE REFERENCES stage_runs (id),
  fencing_token    INTEGER NOT NULL CHECK (fencing_token >= 1),
  acquired_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;

-- ------------------------------------------------------------------ verification and integration
CREATE TABLE checks (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  stage_run_id     TEXT NOT NULL REFERENCES stage_runs (id),
  repo_id          TEXT NOT NULL REFERENCES repos (id),
  tree_sha         TEXT NOT NULL CHECK (length(tree_sha) = 40),
  main_sha         TEXT NOT NULL CHECK (length(main_sha) = 40),
  phase            TEXT NOT NULL CHECK (phase IN ('card', 'land')), -- enum: local
  step             TEXT NOT NULL,
  status           TEXT NOT NULL CHECK (status IN ('green', 'red', 'overrun', 'infra', 'skipped_by_paths')), -- enum: checks.v1.json#/properties/steps/items/properties/status
  red_reason       TEXT CHECK (red_reason IN ('exit_code', 'junit_failures', 'skipped_tests')), -- enum: checks.v1.json#/properties/steps/items/properties/red_reason
  exit_code        INTEGER,
  duration_s       REAL NOT NULL CHECK (duration_s >= 0),
  timeout_s        INTEGER NOT NULL CHECK (timeout_s >= 1),
  junit_tests      INTEGER CHECK (junit_tests >= 0),
  junit_failures   INTEGER CHECK (junit_failures >= 0),
  junit_errors     INTEGER CHECK (junit_errors >= 0),
  junit_skipped    INTEGER CHECK (junit_skipped >= 0),
  reused_from      TEXT REFERENCES stage_runs (id),
  rerun_grant_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  UNIQUE (stage_run_id, repo_id, step),
  CHECK ((status = 'red') = (red_reason IS NOT NULL))
) STRICT;
-- The red-tree fact (FR-51) lives only here: (repo, tree, step) is red iff a red row exists with no later rerun grant.
CREATE INDEX checks_red_tree ON checks (repo_id, tree_sha, step) WHERE status = 'red';

CREATE TABLE check_failures (
  check_id         TEXT NOT NULL REFERENCES checks (id),
  test_id          TEXT NOT NULL,
  file             TEXT,
  kind             TEXT NOT NULL CHECK (kind IN ('failure', 'error', 'skipped')), -- enum: checks.v1.json#/properties/steps/items/properties/failing/items/properties/kind
  in_diff          INTEGER CHECK (in_diff IN (0, 1)),
  PRIMARY KEY (check_id, test_id, kind),
  CHECK ((file IS NULL) = (in_diff IS NULL))
) STRICT, WITHOUT ROWID;

CREATE TABLE rerun_grants (
  event_id         TEXT PRIMARY KEY REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  repo_id          TEXT NOT NULL REFERENCES repos (id),
  tree_sha         TEXT NOT NULL CHECK (length(tree_sha) = 40),
  step             TEXT NOT NULL,
  consumed_by      TEXT REFERENCES stage_runs (id)
) STRICT;
CREATE INDEX rerun_grants_open ON rerun_grants (repo_id, tree_sha, step) WHERE consumed_by IS NULL;

CREATE TABLE integrations (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT NOT NULL REFERENCES stage_runs (id),
  repo_id          TEXT NOT NULL REFERENCES repos (id),
  mode             TEXT NOT NULL CHECK (mode IN ('full', 'docs_only', 'check_only')), -- enum: integration.v1.json#/properties/mode
  status           TEXT NOT NULL CHECK (status IN ('landed', 'conflict', 'red', 'push_rejected', 'infra', 'on_main', 'not_on_main', 'not_attempted')), -- enum: integration.v1.json#/properties/repos/items/properties/status
  fencing_token    INTEGER NOT NULL CHECK (fencing_token >= 1),
  main_sha         TEXT NOT NULL CHECK (length(main_sha) = 40),
  merged_sha       TEXT CHECK (length(merged_sha) = 40),
  pushed_sha       TEXT CHECK (length(pushed_sha) = 40),
  push_flag        TEXT CHECK (push_flag IN ('fast_forward', 'new_ref', 'up_to_date', 'rejected', 'remote_rejected', 'error')), -- enum: integration.v1.json#/properties/repos/items/properties/push_flag
  landed_event_id  TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  deployed_revision TEXT CHECK (length(deployed_revision) = 40),
  deploy_stage_run_id TEXT REFERENCES stage_runs (id),
  verified_stage_run_id TEXT REFERENCES stage_runs (id),
  UNIQUE (stage_run_id, repo_id),
  CHECK ((status = 'landed') = (pushed_sha IS NOT NULL)),
  CHECK ((status = 'landed') = (landed_event_id IS NOT NULL))
) STRICT;
-- Landed is final (FR-61): at most one landed row per (task, repo).
CREATE UNIQUE INDEX integrations_landed ON integrations (task_id, repo_id) WHERE status = 'landed';
CREATE INDEX integrations_repo ON integrations (repo_id, stage_run_id);

-- ------------------------------------------------------------------ gates
CREATE TABLE gates (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  kind             TEXT NOT NULL CHECK (kind IN ('approval', 'decision', 'dependency_failed', 'red_outside_diff', 'loop_exhausted', 'failure',
                     'deploy_failed', 'host_action', 'partial_land')), -- enum: common.v1.json#/$defs/gate_kind
  state            TEXT NOT NULL CHECK (state IN ('open', 'resolved', 'cancelled')), -- enum: common.v1.json#/$defs/gate_state
  question         TEXT NOT NULL CHECK (length(question) BETWEEN 1 AND 4000),
  default_option   TEXT NOT NULL,
  deadline         TEXT CHECK (deadline LIKE '%Z'),
  timeout_policy   TEXT NOT NULL CHECK (timeout_policy IN ('apply_default', 'remind')), -- enum: common.v1.json#/$defs/timeout_policy
  allow_dima       INTEGER NOT NULL CHECK (allow_dima IN (0, 1)),
  allow_randy      INTEGER NOT NULL CHECK (allow_randy IN (0, 1)),
  context_json     TEXT NOT NULL CHECK (json_valid(context_json)), -- schema: faro/gate.v1#/$defs/context
  opened_event_id  TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  opened_at        TEXT NOT NULL,
  answer_option    TEXT,
  answer_actor_kind TEXT CHECK (answer_actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  answer_actor_id  TEXT,
  answer_reason    TEXT,
  answer_event_id  TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  closed_at        TEXT,
  FOREIGN KEY (id, default_option) REFERENCES gate_options (gate_id, id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state = 'open') = (closed_at IS NULL)),
  CHECK ((state = 'resolved') = (answer_option IS NOT NULL)),
  CHECK (allow_dima = 1 OR allow_randy = 1),
  CHECK (kind NOT IN ('approval', 'host_action') OR allow_randy = 0),
  CHECK (kind <> 'approval' OR default_option = 'reject'),
  CHECK (timeout_policy = 'remind' OR default_option IN ('reject', 'cancel', 'wait', 'wait_for_main', 'not_applied'))
) STRICT;
CREATE UNIQUE INDEX gates_one_open ON gates (task_id) WHERE state = 'open';
CREATE INDEX gates_open_deadline ON gates (deadline) WHERE state = 'open';

CREATE TABLE gate_options (
  gate_id          TEXT NOT NULL REFERENCES gates (id) DEFERRABLE INITIALLY DEFERRED,
  id               TEXT NOT NULL CHECK (id GLOB '[a-z]*'),
  label            TEXT NOT NULL,
  effect           TEXT NOT NULL CHECK (effect IN ('resume', 'accept', 'fail', 'cancel', 'park')), -- enum: common.v1.json#/$defs/gate_effect
  resume_stage     TEXT,
  outcome          TEXT CHECK (outcome IN ('landed', 'deployed', 'delivered', 'answered', 'applied', 'no_change', 'partially_landed',
                     'rejected', 'not_applied', 'deadline_exceeded', 'invalid_output', 'limit', 'retry_exhausted', 'gate_failed',
                     'cancelled')), -- enum: common.v1.json#/$defs/outcome_code
  position         INTEGER NOT NULL CHECK (position >= 0),
  PRIMARY KEY (gate_id, id),
  CHECK ((effect = 'resume') = (resume_stage IS NOT NULL)),
  CHECK ((effect IN ('accept', 'fail')) = (outcome IS NOT NULL))
) STRICT, WITHOUT ROWID;

-- ------------------------------------------------------------------ operations
CREATE TABLE switches (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  kind             TEXT NOT NULL CHECK (kind IN ('pause', 'drain', 'agent_slots', 'repo_slots', 'account_enabled', 'cli_enabled', 'route_overlay')), -- enum: common.v1.json#/$defs/switch_kind
  scope_kind       TEXT NOT NULL CHECK (scope_kind IN ('global', 'repo', 'work_type', 'account', 'cli')), -- enum: common.v1.json#/$defs/scope_kind
  scope_value      TEXT,
  value_int        INTEGER CHECK (value_int >= 0),
  overlay_json     TEXT CHECK (json_valid(overlay_json)), -- schema: faro/switch.v1#/$defs/value/properties/overlay
  actor_kind       TEXT NOT NULL CHECK (actor_kind IN ('dima', 'randy', 'agent', 'system', 'external')), -- enum: common.v1.json#/$defs/actor_kind
  actor_id         TEXT NOT NULL,
  reason           TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 2000),
  created_at       TEXT NOT NULL,
  expires_at       TEXT CHECK (expires_at LIKE '%Z'),
  set_event_id     TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((scope_kind = 'global') = (scope_value IS NULL)),
  CHECK ((kind = 'route_overlay') = (overlay_json IS NOT NULL)),
  CHECK ((kind IN ('agent_slots', 'repo_slots', 'account_enabled', 'cli_enabled')) = (value_int IS NOT NULL)),
  CHECK (kind NOT IN ('account_enabled', 'cli_enabled') OR value_int IN (0, 1))
) STRICT;
CREATE UNIQUE INDEX switches_active ON switches (kind, scope_kind, ifnull(scope_value, ''), ifnull(overlay_json, '')) WHERE cleared_event_id IS NULL;
CREATE INDEX switches_expiry ON switches (expires_at) WHERE cleared_event_id IS NULL AND expires_at IS NOT NULL;

CREATE TABLE timers (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  kind             TEXT NOT NULL CHECK (kind IN ('task_deadline', 'gate_deadline', 'retry_backoff', 'stall_check', 'lease_heartbeat',
                     'switch_expiry', 'usage_fetch', 'gc', 'backup', 'workspace_gc')), -- enum: event.v1.json#/$defs/timer_kind
  due_at           TEXT NOT NULL CHECK (due_at LIKE '%Z'),
  task_id          TEXT REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  gate_id          TEXT REFERENCES gates (id),
  switch_id        TEXT REFERENCES switches (id),
  state            TEXT NOT NULL CHECK (state IN ('pending', 'fired', 'cancelled')), -- enum: local
  fired_event_id   TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state = 'fired') = (fired_event_id IS NOT NULL))
) STRICT;
CREATE INDEX timers_due ON timers (due_at) WHERE state = 'pending';

CREATE TABLE alerts (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  kind             TEXT NOT NULL CHECK (kind IN ('snapshot_stale', 'pool_missing', 'hostres_down', 'hostres_version', 'gc_failed', 'backup_failed',
                     'notification_failed', 'switch_expired', 'liveness_query_failed', 'cli_untested_version', 'engine_lag')), -- enum: common.v1.json#/$defs/alert_kind
  subject          TEXT NOT NULL CHECK (length(subject) <= 256),
  raised_event_id  TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  cleared_event_id TEXT REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE UNIQUE INDEX alerts_open ON alerts (kind, subject) WHERE cleared_event_id IS NULL;

CREATE TABLE artifacts (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  kind             TEXT NOT NULL CHECK (kind IN ('cli_log', 'step_log', 'junit', 'result', 'prompt', 'document', 'diff', 'checkpoint')), -- enum: task.v1.json#/$defs/artifact_kind
  path             TEXT NOT NULL UNIQUE CHECK (path NOT LIKE '/%' AND path NOT LIKE '%..%'),
  sha256           TEXT NOT NULL CHECK (length(sha256) = 64),
  bytes            INTEGER NOT NULL CHECK (bytes >= 0),
  event_id         TEXT NOT NULL UNIQUE REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED
) STRICT;
CREATE INDEX artifacts_task ON artifacts (task_id, stage_run_id);

CREATE TABLE self_deploys (
  id               TEXT PRIMARY KEY CHECK (length(id) = 26),
  sha              TEXT NOT NULL CHECK (length(sha) = 40),
  stage_run_id     TEXT NOT NULL UNIQUE REFERENCES stage_runs (id),
  state            TEXT NOT NULL CHECK (state IN ('requested', 'started', 'verified', 'rolled_back')), -- enum: local
  rollback_cause   TEXT CHECK (rollback_cause IN ('health_failed', 'revision_mismatch', 'migration_failed', 'start_failed')), -- enum: event.v1.json#/$defs/payload/self_deploy.rolled_back/properties/cause
  requested_event_id TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  last_event_id    TEXT NOT NULL REFERENCES events (id) DEFERRABLE INITIALLY DEFERRED,
  CHECK ((state = 'rolled_back') = (rollback_cause IS NOT NULL))
) STRICT;
CREATE UNIQUE INDEX self_deploys_one_active ON self_deploys (state) WHERE state IN ('requested', 'started');

-- +goose Down
DROP TABLE self_deploys;
DROP TABLE artifacts;
DROP TABLE alerts;
DROP TABLE timers;
DROP TABLE switches;
DROP TABLE gate_options;
DROP TABLE gates;
DROP TABLE integrations;
DROP TABLE rerun_grants;
DROP TABLE check_failures;
DROP TABLE checks;
DROP TABLE repo_leases;
DROP TABLE stage_runs;
DROP TABLE workspaces;
DROP TABLE task_search;
DROP TABLE task_comments;
DROP TABLE task_deps;
DROP TABLE task_grants;
DROP TABLE task_acceptance;
DROP TABLE task_repos;
DROP TABLE tasks;
DROP TABLE cooldowns;
DROP TABLE quota_snapshot_pools;
DROP TABLE quota_snapshots;
DROP TABLE account_pools;
DROP TABLE pools;
DROP TABLE accounts;
DROP TABLE work_types;
DROP TABLE repos;
DROP TABLE outbox;
DROP TABLE events;
