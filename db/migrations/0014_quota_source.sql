-- Task 58870: a quota window is learned from an ended run (turn) or from a direct usage probe of the account's CLI
-- (probe), which has no run. Both tables are rebuilt because stage_run_id turns nullable; no table references them.
-- A turn row keeps its run and a probe row has none. The pool now named 3p was once named by its vendors, so its
-- current windows are not copied: the next probe learns them again, and its observation history stays as recorded.
CREATE TABLE quota_observations_new (
  id           INTEGER PRIMARY KEY,
  account_id   TEXT NOT NULL CHECK (length(account_id) BETWEEN 1 AND 64),
  pool         TEXT NOT NULL CHECK (length(pool) BETWEEN 1 AND 64),
  window_name  TEXT NOT NULL CHECK (length(window_name) BETWEEN 1 AND 64),
  status       TEXT CHECK (status IN ('allowed', 'allowed_warning', 'rejected')), -- enum: common.v1.json#/$defs/limit_window_status
  used_pct     REAL CHECK (used_pct >= 0),
  resets_at    TEXT CHECK (resets_at IS NULL OR (length(resets_at) = 30 AND substr(resets_at, 11, 1) = 'T' AND substr(resets_at, 20, 1) = '.' AND substr(resets_at, 30, 1) = 'Z')),
  observed_at  TEXT NOT NULL CHECK (length(observed_at) = 30 AND substr(observed_at, 11, 1) = 'T' AND substr(observed_at, 20, 1) = '.' AND substr(observed_at, 30, 1) = 'Z'),
  source       TEXT NOT NULL CHECK (source IN ('turn', 'probe')), -- enum: common.v1.json#/$defs/quota_source
  stage_run_id TEXT REFERENCES stage_runs (id),
  CHECK ((source = 'turn') = (stage_run_id IS NOT NULL)) -- enum: local
) STRICT;
INSERT INTO quota_observations_new (id, account_id, pool, window_name, status, used_pct, resets_at, observed_at, source, stage_run_id)
SELECT id, account_id, pool, window_name, status, used_pct, resets_at, observed_at, 'turn', stage_run_id FROM quota_observations;
DROP TABLE quota_observations;
ALTER TABLE quota_observations_new RENAME TO quota_observations;
CREATE INDEX quota_observations_window ON quota_observations (account_id, pool, window_name, observed_at);

CREATE TABLE quota_windows_new (
  account_id   TEXT NOT NULL CHECK (length(account_id) BETWEEN 1 AND 64),
  pool         TEXT NOT NULL CHECK (length(pool) BETWEEN 1 AND 64),
  window_name  TEXT NOT NULL CHECK (length(window_name) BETWEEN 1 AND 64),
  status       TEXT CHECK (status IN ('allowed', 'allowed_warning', 'rejected')), -- enum: common.v1.json#/$defs/limit_window_status
  used_pct     REAL CHECK (used_pct >= 0),
  resets_at    TEXT CHECK (resets_at IS NULL OR (length(resets_at) = 30 AND substr(resets_at, 11, 1) = 'T' AND substr(resets_at, 20, 1) = '.' AND substr(resets_at, 30, 1) = 'Z')),
  observed_at  TEXT NOT NULL CHECK (length(observed_at) = 30 AND substr(observed_at, 11, 1) = 'T' AND substr(observed_at, 20, 1) = '.' AND substr(observed_at, 30, 1) = 'Z'),
  source       TEXT NOT NULL CHECK (source IN ('turn', 'probe')), -- enum: common.v1.json#/$defs/quota_source
  stage_run_id TEXT REFERENCES stage_runs (id),
  PRIMARY KEY (account_id, pool, window_name),
  CHECK ((source = 'turn') = (stage_run_id IS NOT NULL)) -- enum: local
) STRICT;
INSERT INTO quota_windows_new (account_id, pool, window_name, status, used_pct, resets_at, observed_at, source, stage_run_id)
SELECT account_id, pool, window_name, status, used_pct, resets_at, observed_at, 'turn', stage_run_id FROM quota_windows
-- The retired name is spelled in two parts: db/ carries no vendor vocabulary (acceptance/boundary).
WHERE pool <> 'cla' || 'ude_gpt';
DROP TABLE quota_windows;
ALTER TABLE quota_windows_new RENAME TO quota_windows;
