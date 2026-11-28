package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

type startupIndex struct {
	repos           map[string]bool
	roles           map[string]map[string]bool
	enabledAccounts map[string]bool
}

func buildStartupIndex(cfg contract.Config) startupIndex {
	idx := startupIndex{
		repos:           make(map[string]bool, len(cfg.Repos)),
		roles:           make(map[string]map[string]bool, len(cfg.Roles)),
		enabledAccounts: make(map[string]bool, len(cfg.Routing.Accounts)),
	}
	for _, r := range cfg.Repos {
		idx.repos[string(r.ID)] = true
	}
	for id, bridge := range cfg.Roles {
		wts := make(map[string]bool, len(bridge.WorkTypes))
		for _, wt := range bridge.WorkTypes {
			wts[string(wt)] = true
		}
		idx.roles[id] = wts
	}
	for _, a := range cfg.Routing.Accounts {
		if a.Enabled {
			idx.enabledAccounts[string(a.ID)] = true
		}
	}
	return idx
}

// CheckStartup verifies inside tx that every non-terminal task references only
// configured roles (compatible with its work type) and repos, and that every
// non-terminal route-pinned stage run references an enabled account (FR-26, D-123).
func CheckStartup(ctx context.Context, tx *sql.Tx, cfg contract.Config) error {
	if tx == nil {
		return errors.New("store: nil transaction")
	}
	idx := buildStartupIndex(cfg)
	var conflicts []string
	taskConflicts, err := checkActiveTasks(ctx, tx, idx)
	if err != nil {
		return err
	}
	conflicts = append(conflicts, taskConflicts...)
	runConflicts, err := checkActiveRuns(ctx, tx, idx)
	if err != nil {
		return err
	}
	conflicts = append(conflicts, runConflicts...)
	if len(conflicts) > 0 {
		return fmt.Errorf("store: startup integrity conflicts: %s", strings.Join(conflicts, "; "))
	}
	return nil
}

func checkActiveTasks(ctx context.Context, tx *sql.Tx, idx startupIndex) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT t.id, t.role, t.spec_json, w.name
		FROM tasks t
		JOIN work_types w ON w.sha256 = t.work_type_sha256
		WHERE t.state IN ('queued', 'running', 'blocked')
		ORDER BY t.seq`)
	if err != nil {
		return nil, fmt.Errorf("store: query active tasks: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var conflicts []string
	for rows.Next() {
		var taskID, specJSON, workType string
		var role sql.NullString
		if err := rows.Scan(&taskID, &role, &specJSON, &workType); err != nil {
			return nil, fmt.Errorf("store: scan active task: %w", err)
		}
		if role.Valid && role.String != "" {
			wts, ok := idx.roles[role.String]
			if !ok {
				conflicts = append(conflicts, fmt.Sprintf("task %s references missing role %q", taskID, role.String))
			} else if !wts[workType] {
				conflicts = append(conflicts, fmt.Sprintf("task %s role %q does not allow work type %q", taskID, role.String, workType))
			}
		}
		var spec struct {
			Repos []struct {
				RepoID string `json:"repo_id"`
			} `json:"repos"`
		}
		if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
			conflicts = append(conflicts, fmt.Sprintf("task %s has unreadable spec_json: %v", taskID, err))
			continue
		}
		var missingRepos []string
		for _, repo := range spec.Repos {
			if !idx.repos[repo.RepoID] && !slices.Contains(missingRepos, repo.RepoID) {
				missingRepos = append(missingRepos, repo.RepoID)
			}
		}
		if len(missingRepos) > 0 {
			conflicts = append(conflicts, fmt.Sprintf("task %s references missing repos %v", taskID, missingRepos))
		}
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("store: close active tasks: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate active tasks: %w", err)
	}
	return conflicts, nil
}

type activeRunRow struct {
	id          string
	taskID      string
	stage       string
	attempt     int64
	accountID   sql.NullString
	retryAfter  sql.NullString
	resumedFrom sql.NullString
}

func checkActiveRuns(ctx context.Context, tx *sql.Tx, idx startupIndex) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, task_id, stage, attempt, account_id, retry_after, resumed_from
		FROM stage_runs
		WHERE state IN ('waiting', 'starting', 'running', 'stopping')
		ORDER BY created_seq`)
	if err != nil {
		return nil, fmt.Errorf("store: query active stage runs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var runs []activeRunRow
	for rows.Next() {
		var r activeRunRow
		if err := rows.Scan(&r.id, &r.taskID, &r.stage, &r.attempt, &r.accountID, &r.retryAfter, &r.resumedFrom); err != nil {
			return nil, fmt.Errorf("store: scan active stage run: %w", err)
		}
		runs = append(runs, r)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("store: close active stage runs: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: iterate active stage runs: %w", err)
	}

	var conflicts []string
	for _, r := range runs {
		conflict, err := checkOneRunPin(ctx, tx, idx, r)
		if err != nil {
			return nil, err
		}
		if conflict != "" {
			conflicts = append(conflicts, conflict)
		}
	}
	return conflicts, nil
}

func checkOneRunPin(ctx context.Context, tx *sql.Tx, idx startupIndex, r activeRunRow) (string, error) {
	if r.accountID.Valid && r.accountID.String != "" {
		if !idx.enabledAccounts[r.accountID.String] {
			return fmt.Sprintf("task %s stage_run %s pinned account %q is missing or disabled", r.taskID, r.id, r.accountID.String), nil
		}
		return "", nil
	}
	if r.resumedFrom.Valid && r.resumedFrom.String != "" {
		msg, err := checkPredecessorAccount(ctx, tx, idx, r,
			`SELECT account_id FROM stage_runs WHERE id = ?`, r.resumedFrom.String)
		if err != nil || msg != "" {
			return msg, err
		}
	}
	if r.retryAfter.Valid && r.retryAfter.String != "" {
		if r.attempt <= 1 {
			return fmt.Sprintf("task %s stage_run %s backoff retry has invalid attempt %d", r.taskID, r.id, r.attempt), nil
		}
		return checkPredecessorAccount(ctx, tx, idx, r,
			`SELECT account_id FROM stage_runs WHERE task_id = ? AND stage = ? AND attempt = ?`,
			r.taskID, r.stage, r.attempt-1)
	}
	return "", nil
}

func checkPredecessorAccount(ctx context.Context, tx *sql.Tx, idx startupIndex, r activeRunRow, query string, args ...any) (string, error) {
	var predAccount sql.NullString
	err := tx.QueryRowContext(ctx, query, args...).Scan(&predAccount)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Sprintf("task %s stage_run %s pinned retry predecessor is missing", r.taskID, r.id), nil
	}
	if err != nil {
		return "", fmt.Errorf("store: query retry predecessor for %s: %w", r.id, err)
	}
	if !predAccount.Valid || predAccount.String == "" {
		return fmt.Sprintf("task %s stage_run %s pinned retry predecessor has no account", r.taskID, r.id), nil
	}
	if !idx.enabledAccounts[predAccount.String] {
		return fmt.Sprintf("task %s stage_run %s inherited pinned account %q is missing or disabled", r.taskID, r.id, predAccount.String), nil
	}
	return "", nil
}
