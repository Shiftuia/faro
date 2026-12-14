-- Task 15686: when the stranded condition behind no_runnable_account began (every waiting execute run without an account that can take it).
-- At most one row, written when the condition is first seen and deleted when it stops holding, so its delay survives a restart and
-- a task arriving or a quota window re-observed during the outage never moves it.
CREATE TABLE stranded_since (
  id    INTEGER PRIMARY KEY CHECK (id = 1),
  since TEXT NOT NULL CHECK (length(since) = 30 AND substr(since, 11, 1) = 'T' AND substr(since, 20, 1) = '.' AND substr(since, 30, 1) = 'Z')
) STRICT;
