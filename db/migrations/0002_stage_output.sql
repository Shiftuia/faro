-- stage_runs.output_json: what an rw-main run's stage_run.ended recorded (faro/common.v1#/$defs/stage_output);
-- null for every other run. A later run of a stage listing it in input_from starts its checkout from it.
ALTER TABLE stage_runs ADD COLUMN output_json TEXT CHECK (json_valid(output_json)); -- schema: faro/common.v1#/$defs/stage_output
