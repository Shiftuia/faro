-- Action gates of human stages: gates take the kind 'action' and keep the notes a note-effect answer appends while
-- the gate stays open. SQLite cannot widen a CHECK list in place, so the table is rebuilt: copy, drop, rename.
CREATE TABLE gates_new (
  id               TEXT PRIMARY KEY CHECK (length(id) = 36),
  task_id          TEXT NOT NULL REFERENCES tasks (id),
  stage_run_id     TEXT REFERENCES stage_runs (id),
  kind             TEXT NOT NULL CHECK (kind IN ('decision', 'failure', 'action')), -- enum: common.v1.json#/$defs/gate_kind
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
  notes_json       TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(notes_json)), -- schema: faro/gate.v1#/properties/notes
  CHECK ((state = 'open') = (closed_at IS NULL)),
  CHECK ((state = 'resolved') = (answer_option IS NOT NULL)),
  CHECK (deadline IS NULL OR default_option IN ('cancel')) -- enum: common.v1.json#/$defs/auto_default_option
) STRICT;
INSERT INTO gates_new (id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline,
                       allowed_actors_json, context_json, opened_event_id, opened_at, answer_option, answer_actor_kind,
                       answer_actor_id, answer_reason, answer_event_id, closed_at)
  SELECT id, task_id, stage_run_id, kind, state, question, options_json, default_option, deadline,
         allowed_actors_json, context_json, opened_event_id, opened_at, answer_option, answer_actor_kind,
         answer_actor_id, answer_reason, answer_event_id, closed_at
  FROM gates;
DROP TABLE gates;
ALTER TABLE gates_new RENAME TO gates;
CREATE UNIQUE INDEX gates_one_open ON gates (task_id) WHERE state = 'open';
CREATE INDEX gates_deadline ON gates (deadline) WHERE state = 'open' AND deadline IS NOT NULL;
