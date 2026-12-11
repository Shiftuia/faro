-- stage_runs.failure_detail: what an invalid_output, permission_violation or harvest_refused end named for the
-- agent, within 1000 characters; the ladder's retry of the stage carries it as previous_failure_detail.
ALTER TABLE stage_runs ADD COLUMN failure_detail TEXT CHECK (length(failure_detail) BETWEEN 1 AND 1000);
