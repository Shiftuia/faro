-- stage_runs.landing_batch: the merge-queue batch a landing run rides, the task id of the batch's first member. NULL for
-- a run that rides none, and for every run recorded before batches existed.
ALTER TABLE stage_runs ADD COLUMN landing_batch TEXT CHECK (landing_batch IS NULL OR length(landing_batch) = 36);
