-- Queries of later phases; compiled against the schema after all migrations (Ф6). They move to db/queries/ with
-- their phase. sqlc (engine: sqlite).

-- name: RedTree :one
-- FR-51 (Ф4): for the run being admitted, a (repo, tree, step) is red iff a red checks row exists with no rerun grant
-- that is unused or already claimed by this same run (F-28, X-16). A grant authorises one run: the admit decision
-- claims it (ClaimRerunGrant) in its transaction; a redispatch of that run reuses the claim, any new run sees it consumed.
SELECT EXISTS (
  SELECT 1 FROM checks c
  WHERE c.repo_id = sqlc.arg(repo_id) AND c.tree_sha = sqlc.arg(tree_sha) AND c.step = sqlc.arg(step) AND c.status = 'red'
    AND NOT EXISTS (SELECT 1 FROM rerun_grants g WHERE g.check_id = c.id
                    AND (g.consumed_by IS NULL OR g.consumed_by = sqlc.arg(stage_run_id)))
) AS red;

-- name: ClaimRerunGrant :execrows
-- X-16: atomic claim inside stage_run.admitted; 0 rows = no unused grant, so the run is not admitted.
UPDATE rerun_grants SET consumed_by = sqlc.arg(stage_run_id)
WHERE check_id = sqlc.arg(check_id) AND consumed_by IS NULL;

-- name: LandedRepos :many
-- F-7 (Ф4): core/task refuses an agent stage run for a (task, repo) with a landed integration.
SELECT repo_id, pushed_sha FROM integrations WHERE task_id = sqlc.arg(task_id) AND status = 'landed' ORDER BY repo_id;

-- name: LatestQuotaReadings :many
-- FR-32 (Ф4): newest reading per pool by collected_at, ties by writer seq; a configured pool with no row is snapshot_missing.
SELECT pool_id, account_id, collected_at, remaining_pct, resets_at FROM (
  SELECT q.pool_id, q.account_id, q.collected_at, q.remaining_pct, q.resets_at,
         row_number() OVER (PARTITION BY q.pool_id ORDER BY q.collected_at DESC, e.seq DESC) AS rn
  FROM quota_readings q JOIN events e ON e.id = q.event_id
) WHERE rn = 1 ORDER BY pool_id;

-- name: ActiveAccountBlocks :many
SELECT id, account_id, pool_id, kind, until, credential_sha256 FROM account_blocks WHERE cleared_event_id IS NULL ORDER BY account_id, pool_id;

-- name: InsightQuotaByPool :many
-- Decision 5 (Ф4): quota consumption per pool over time.
SELECT q.pool_id, q.account_id, q.collected_at AS at, q.remaining_pct
FROM quota_readings q JOIN events e ON e.id = q.event_id
WHERE q.collected_at BETWEEN sqlc.arg(from_ts) AND sqlc.arg(to_ts)
ORDER BY q.pool_id, q.collected_at, e.seq;

-- name: StoppingRunsOfHeldOrQueued :many
-- Wait reason previous_run_stopping (Ф4 hold).
SELECT s.task_id, s.id FROM stage_runs s JOIN tasks t ON t.id = s.task_id
WHERE s.state = 'stopping' AND t.state IN ('queued', 'held');

-- name: UndeliveredSteers :many
-- F-35 (Ф4): steer comments waiting for the next resume of the running agent stage (at most 3 per stage run).
SELECT c.id, c.body FROM task_comments c JOIN events e ON e.id = c.event_id
WHERE c.task_id = sqlc.arg(task_id) AND c.kind = 'steer' AND c.delivered_event_id IS NULL ORDER BY e.seq;

-- name: SearchTaskIds :many
-- Ф5: FTS5 over title, brief and comments (Hermes import).
SELECT DISTINCT task_id FROM task_search WHERE task_search MATCH sqlc.arg(query) LIMIT sqlc.arg(max_rows);
