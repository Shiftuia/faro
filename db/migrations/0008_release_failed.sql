-- stage_runs.release_failed: why releasing an ended run's workspace and temp dir failed for good, within 1000
-- characters. A run that carries it is logged once and left to GC past workspace_retention_days: no later pass,
-- timer or restart reads its run directory or tries it again.
ALTER TABLE stage_runs ADD COLUMN release_failed TEXT CHECK (length(release_failed) BETWEEN 1 AND 1000);
