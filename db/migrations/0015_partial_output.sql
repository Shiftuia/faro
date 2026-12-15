-- stage_runs.partial_output_json: what an rw-main run that ended failed(limit) left behind, a partial commit on its own
-- out ref (faro/common.v1#/$defs/partial_output); the stage's next attempt continues from it. NULL on every other run,
-- every existing one included. SQLite keeps a column definition's own text, so the schema marker sits inside it.
ALTER TABLE stage_runs ADD COLUMN partial_output_json TEXT /* schema: faro/common.v1#/$defs/partial_output */ CHECK (json_valid(partial_output_json));
