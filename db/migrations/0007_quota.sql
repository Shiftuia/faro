-- Quota (task 1536): what each ended run's CLI reported about an account's usage windows. quota_observations keeps every
-- observation, observed at the run's ended_at; quota_windows is the newest one per (account, pool, window), kept by the
-- writer in the same transaction. No table lists accounts, pools or windows: a window exists once it was observed.
CREATE TABLE quota_observations (
  id           INTEGER PRIMARY KEY,
  account_id   TEXT NOT NULL CHECK (length(account_id) BETWEEN 1 AND 64),
  pool         TEXT NOT NULL CHECK (length(pool) BETWEEN 1 AND 64),
  window_name  TEXT NOT NULL CHECK (length(window_name) BETWEEN 1 AND 64),
  status       TEXT CHECK (status IN ('allowed', 'allowed_warning', 'rejected')), -- enum: common.v1.json#/$defs/limit_window_status
  used_pct     REAL CHECK (used_pct >= 0),
  resets_at    TEXT CHECK (resets_at IS NULL OR (length(resets_at) = 30 AND substr(resets_at, 11, 1) = 'T' AND substr(resets_at, 20, 1) = '.' AND substr(resets_at, 30, 1) = 'Z')),
  observed_at  TEXT NOT NULL CHECK (length(observed_at) = 30 AND substr(observed_at, 11, 1) = 'T' AND substr(observed_at, 20, 1) = '.' AND substr(observed_at, 30, 1) = 'Z'),
  stage_run_id TEXT NOT NULL REFERENCES stage_runs (id)
) STRICT;
CREATE INDEX quota_observations_window ON quota_observations (account_id, pool, window_name, observed_at);

CREATE TABLE quota_windows (
  account_id   TEXT NOT NULL CHECK (length(account_id) BETWEEN 1 AND 64),
  pool         TEXT NOT NULL CHECK (length(pool) BETWEEN 1 AND 64),
  window_name  TEXT NOT NULL CHECK (length(window_name) BETWEEN 1 AND 64),
  status       TEXT CHECK (status IN ('allowed', 'allowed_warning', 'rejected')), -- enum: common.v1.json#/$defs/limit_window_status
  used_pct     REAL CHECK (used_pct >= 0),
  resets_at    TEXT CHECK (resets_at IS NULL OR (length(resets_at) = 30 AND substr(resets_at, 11, 1) = 'T' AND substr(resets_at, 20, 1) = '.' AND substr(resets_at, 30, 1) = 'Z')),
  observed_at  TEXT NOT NULL CHECK (length(observed_at) = 30 AND substr(observed_at, 11, 1) = 'T' AND substr(observed_at, 20, 1) = '.' AND substr(observed_at, 30, 1) = 'Z'),
  stage_run_id TEXT NOT NULL REFERENCES stage_runs (id),
  PRIMARY KEY (account_id, pool, window_name)
) STRICT;
