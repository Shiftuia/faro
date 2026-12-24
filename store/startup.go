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
	enabledAccounts map[string]bool
}

func buildStartupIndex(cfg contract.Config) startupIndex {
	idx := startupIndex{
		repos:           make(map[string]bool, len(cfg.Repos)),
		enabledAccounts: make(map[string]bool, len(cfg.Routing.Accounts)),
	}
	for _, r := range cfg.Repos {
		idx.repos[string(r.ID)] = true
	}
	for _, a := range cfg.Routing.Accounts {
		if a.Enabled {
			idx.enabledAccounts[string(a.ID)] = true
		}
	}
	return idx
}

// CheckStartup verifies inside tx that the database has this build's schema,
// that every non-terminal task references only configured repos, and that every
// non-terminal execute run has, when route-pinned and still waiting, an enabled
// account. A role is agent-skills', judged when a task is taken and its stage prepared,
// never here. Delivery runs have no route.
func CheckStartup(ctx context.Context, tx *sql.Tx, cfg contract.Config) error {
	if tx == nil {
		return errors.New("store: nil transaction")
	}
	if err := checkSchema(ctx, tx); err != nil {
		return err
	}
	return checkIntegrity(ctx, tx, buildStartupIndex(cfg))
}

// CheckIntegrity verifies that the work already in the database can run under cfg: CheckStartup's
// repo and account rules without the schema check, which a daemon swapping to cfg has passed.
// A run past admission (starting, running, stopping) keeps an account cfg dropped, as it keeps its
// job, on a reload and on a restart alike; its end takes the retry ladder, which never pins a gone
// account.
func CheckIntegrity(ctx context.Context, db DBTX, cfg contract.Config) error {
	return checkIntegrity(ctx, db, buildStartupIndex(cfg))
}

func checkIntegrity(ctx context.Context, db DBTX, idx startupIndex) error {
	var conflicts []string
	taskConflicts, err := checkActiveTasks(ctx, db, idx)
	if err != nil {
		return err
	}
	conflicts = append(conflicts, taskConflicts...)
	runConflicts, err := checkActiveRuns(ctx, db, idx)
	if err != nil {
		return err
	}
	conflicts = append(conflicts, runConflicts...)
	if len(conflicts) > 0 {
		return fmt.Errorf("store: startup integrity conflicts: %s", strings.Join(conflicts, "; "))
	}
	return nil
}

func checkActiveTasks(ctx context.Context, tx DBTX, idx startupIndex) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT t.id, t.spec_json, w.name, w.declaration_json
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
		var taskID, specJSON, workType, declJSON string
		if err := rows.Scan(&taskID, &specJSON, &workType, &declJSON); err != nil {
			return nil, fmt.Errorf("store: scan active task: %w", err)
		}
		for _, msg := range outcomeRuleConflicts(declJSON, workType) {
			conflicts = append(conflicts, fmt.Sprintf("task %s %s", taskID, msg))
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

// CheckMCPServers verifies that every task not yet ended names only MCP servers the registry holds: its job is
// built from them. It stands beside CheckIntegrity because the registry is a file of its own, not the config.
func CheckMCPServers(ctx context.Context, db DBTX, held []contract.McpServerName) error {
	rows, err := db.QueryContext(ctx, `
		SELECT t.id, m.value ->> 'name'
		FROM tasks t, json_each(t.spec_json, '$.mcp') m
		WHERE t.state NOT IN ('done', 'cancelled')
		ORDER BY t.seq, m.key`)
	if err != nil {
		return fmt.Errorf("store: query named MCP servers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var conflicts []string
	for rows.Next() {
		var taskID, name string
		if err := rows.Scan(&taskID, &name); err != nil {
			return fmt.Errorf("store: scan named MCP server: %w", err)
		}
		if !slices.Contains(held, contract.McpServerName(name)) {
			conflicts = append(conflicts, fmt.Sprintf("task %s names MCP server %q, which the registry does not hold", taskID, name))
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: iterate named MCP servers: %w", err)
	}
	if len(conflicts) > 0 {
		return fmt.Errorf("store: startup integrity conflicts: %s", strings.Join(conflicts, "; "))
	}
	return nil
}

// outcomeRuleConflicts is each execute stage of a live task's pinned declaration that declares no outcome rules: a
// declaration stored before they existed would judge its runs by none, so the task is drained first (ADR 0028). A
// declaration that does not decode in full is a conflict of its own.
func outcomeRuleConflicts(declJSON, workType string) []string {
	var decl contract.WorkType
	if err := json.Unmarshal([]byte(declJSON), &decl); err != nil {
		return []string{fmt.Sprintf("has an unreadable pinned declaration: %v", err)}
	}
	var conflicts []string
	for _, stage := range decl.Stages {
		if stage.Kind == contract.StageKindExecute && stage.Agent != nil && len(stage.Agent.Outcomes) == 0 {
			conflicts = append(conflicts, fmt.Sprintf(
				"is pinned to work type %s, whose execute stage %s declares no outcome rules: drain it first", workType, stage.ID))
		}
	}
	return conflicts
}

type activeRunRow struct {
	id          string
	taskID      string
	stage       string
	kind        string
	state       string
	attempt     int64
	accountID   sql.NullString
	retryAfter  sql.NullString
	resumedFrom sql.NullString
}

func checkActiveRuns(ctx context.Context, tx DBTX, idx startupIndex) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT s.id, s.task_id, s.stage, s.kind, s.state, s.attempt,
			s.account_id, s.retry_after, s.resumed_from
		FROM stage_runs s
		WHERE s.state IN ('waiting', 'starting', 'running', 'stopping')
		ORDER BY s.created_seq`)
	if err != nil {
		return nil, fmt.Errorf("store: query active stage runs: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var runs []activeRunRow
	for rows.Next() {
		var r activeRunRow
		if err := rows.Scan(&r.id, &r.taskID, &r.stage, &r.kind, &r.state, &r.attempt,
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

func checkOneRunPin(ctx context.Context, tx DBTX, idx startupIndex, r activeRunRow) (string, error) {
	if r.accountID.Valid && r.accountID.String != "" {
		// Past admission the run keeps its job on an account the configuration dropped (CheckIntegrity).
		if r.state == string(contract.StageRunStateWaiting) && !idx.enabledAccounts[r.accountID.String] {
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

func checkPredecessorAccount(ctx context.Context, tx DBTX, idx startupIndex, r activeRunRow, query string, args ...any) (string, error) {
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
