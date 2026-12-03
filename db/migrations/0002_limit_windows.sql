-- stage_runs gains limit_windows_json, the usage windows a run's CLI stream
-- reported, verbatim from stage_run.ended.
-- phase: F3

-- +goose Up
ALTER TABLE stage_runs ADD COLUMN limit_windows_json TEXT CHECK (json_valid(limit_windows_json)); -- schema: faro/event.v1#/$defs/payload/stage_run_ended/properties/limit_windows

-- +goose Down
ALTER TABLE stage_runs DROP COLUMN limit_windows_json;
