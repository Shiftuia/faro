-- Task 23752: each account's last successful turn is read by every /v1/quota poll and every notification pass; this
-- partial index makes it one seek of the newest ended_at per account instead of a scan of the run history.
CREATE INDEX stage_runs_last_success ON stage_runs (account_id, ended_at) WHERE state = 'succeeded';
