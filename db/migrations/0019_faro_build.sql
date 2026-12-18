-- stage_runs.faro_version and faro_commit: the faro build that recorded the run's start (stage_run.started's
-- faro_build). NULL for a run started before builds were recorded or not started yet; nothing is backfilled.
ALTER TABLE stage_runs ADD COLUMN faro_version TEXT CHECK (faro_version IS NULL OR length(faro_version) BETWEEN 1 AND 128);
ALTER TABLE stage_runs ADD COLUMN faro_commit TEXT CHECK (faro_commit IS NULL OR length(faro_commit) = 40);
