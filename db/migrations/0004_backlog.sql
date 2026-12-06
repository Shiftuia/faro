-- backlog (task 979): the task state `backlog`, labels and the archive mark. SQLite cannot widen a CHECK, so tasks is
-- rebuilt (the documented 12-step form); store.Migrate runs this file with foreign keys off and checks them again
-- before it commits. Every row and every released column is copied as it is.
CREATE TABLE tasks_new (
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
  state            TEXT NOT NULL CHECK (state IN ('backlog', 'queued', 'running', 'blocked', 'done', 'cancelled')), -- enum: common.v1.json#/$defs/task_state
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
  notify_on_end    INTEGER NOT NULL DEFAULT 0 CHECK (notify_on_end IN (0, 1)),
  -- archived_at: set once on a done or cancelled task, by task.archived; archive is no state.
  archived_at      TEXT CHECK (archived_at IS NULL OR (length(archived_at) = 30 AND substr(archived_at, 11, 1) = 'T' AND substr(archived_at, 20, 1) = '.' AND substr(archived_at, 30, 1) = 'Z')),
  UNIQUE (source_kind, source_id, idempotency_key),
  CHECK ((state IN ('done', 'cancelled')) = (closed_at IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((state IN ('done', 'cancelled')) = (outcome_code IS NOT NULL)), -- enum: common.v1.json#/$defs/terminal_task_state
  CHECK ((outcome_code IS NULL) = (outcome_json IS NULL)),
  CHECK (archived_at IS NULL OR state IN ('done', 'cancelled')) -- enum: common.v1.json#/$defs/terminal_task_state
) STRICT;
INSERT INTO tasks_new (id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256,
                       priority_class, tier, role, primary_repo, state, pending_intent, outcome_code, outcome_json,
                       current_stage, enqueued_at, enqueue_seq, created_at, updated_at, closed_at, rerun_of_task_id,
                       notify_on_end)
SELECT id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title, work_type_sha256,
       priority_class, tier, role, primary_repo, state, pending_intent, outcome_code, outcome_json,
       current_stage, enqueued_at, enqueue_seq, created_at, updated_at, closed_at, rerun_of_task_id,
       notify_on_end
FROM tasks ORDER BY rowid;
DROP TABLE tasks;
ALTER TABLE tasks_new RENAME TO tasks;
CREATE INDEX tasks_queue ON tasks (priority_class, enqueue_seq) WHERE state = 'queued';
CREATE INDEX tasks_backlog ON tasks (priority_class, seq) WHERE state = 'backlog';
CREATE INDEX tasks_unarchived ON tasks (closed_at) WHERE closed_at IS NOT NULL AND archived_at IS NULL;

-- task_labels: a task's current labels, the spec's as edited since by task.labelled. A project is a label.
CREATE TABLE task_labels (
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  label            TEXT NOT NULL CHECK (length(label) BETWEEN 1 AND 64),
  PRIMARY KEY (task_id, label)
) STRICT, WITHOUT ROWID;
CREATE INDEX task_labels_label ON task_labels (label, task_id);
