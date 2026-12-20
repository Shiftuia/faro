-- stage_runs.requested_model: the canonical catalog id a task asked its run's model to be (route.requested_model).
-- NULL for a run of a task that asked for none, and for every run recorded before the request existed.
ALTER TABLE stage_runs ADD COLUMN requested_model TEXT CHECK (requested_model IS NULL OR length(requested_model) BETWEEN 1 AND 64);
