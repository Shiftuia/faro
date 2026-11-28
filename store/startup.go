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

func (idx startupIndex) roleConflict(role, workType string) string {
	wts, ok := idx.roles[role]
	if !ok {
		return fmt.Sprintf("references missing role %q", role)
	}
	if !wts[workType] {
		return fmt.Sprintf("role %q does not allow work type %q", role, workType)
	}
	return ""
}

// CheckStartup verifies inside tx that every non-terminal task references only
// configured roles (compatible with its work type) and repos, and that every
// non-terminal execute run has a configured, compatible effective role and, when
// admitted or route-pinned, an enabled account (FR-26, D-123, D-125). Delivery
// runs have neither a role nor a route.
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
			if msg := idx.roleConflict(role.String, workType); msg != "" {
				conflicts = append(conflicts, fmt.Sprintf("task %s %s", taskID, msg))
			}
		}
		// A pointer tells a missing or null repos member from the valid empty array.
		var spec struct {
			Repos *[]struct {
				RepoID string `json:"repo_id"`
			} `json:"repos"`
		}
		if err := json.Unmarshal([]byte(specJSON), &spec); err != nil {
			conflicts = append(conflicts, fmt.Sprintf("task %s has unreadable spec_json: %v", taskID, err))
			continue
		}
		if spec.Repos == nil {
			conflicts = append(conflicts, fmt.Sprintf("task %s spec_json has no repos array", taskID))
			continue
		}
		var missingRepos []string
		for _, repo := range *spec.Repos {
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
	kind        string
	state       string
	attempt     int64
	role        sql.NullString
	workType    string
	accountID   sql.NullString
	retryAfter  sql.NullString
	resumedFrom sql.NullString
}

func checkActiveRuns(ctx context.Context, tx *sql.Tx, idx startupIndex) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT s.id, s.task_id, s.stage, s.kind, s.state, s.attempt, s.role, w.name,
			s.account_id, s.retry_after, s.resumed_from
		FROM stage_runs s
		JOIN tasks t ON t.id = s.task_id
		JOIN work_types w ON w.sha256 = t.work_type_sha256
		WHERE s.state IN ('waiting', 'starting', 'running', 'stopping')
		ORDER BY s.created_seq`)
	if err != nil {
		return nil, fmt.Errorf("store: query active stage runs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var runs []activeRunRow
	for rows.Next() {
		var r activeRunRow
		if err := rows.Scan(&r.id, &r.taskID, &r.stage, &r.kind, &r.state, &r.attempt, &r.role, &r.workType,
			&r.accountID, &r.retryAfter, &r.resumedFrom); err != nil {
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
		if r.kind != string(contract.StageKindExecute) {
			continue
		}
		if r.role.Valid && r.role.String != "" {
			if msg := idx.roleConflict(r.role.String, r.workType); msg != "" {
				conflicts = append(conflicts, fmt.Sprintf("task %s stage_run %s %s", r.taskID, r.id, msg))
			}
		}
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
	// Only a waiting run may leave its route to a predecessor or to admission.
	if r.state != string(contract.StageRunStateWaiting) {
		return fmt.Sprintf("task %s stage_run %s is %s without an account", r.taskID, r.id, r.state), nil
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
