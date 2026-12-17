package step10_test

// `rw_store_test.go` submits the worker's reports itself, an output included, to show the output kept in the database.

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

// startJobs is every start_job the outbox holds, oldest first: its command id and job.
func startJobs(t *testing.T, db *sql.DB) ([]contract.UUID, []contract.Job) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT id, payload_json FROM outbox WHERE kind = 'start_job' ORDER BY seq")
	must(t, err)
	defer func() { must(t, rows.Close()) }()
	var ids []contract.UUID
	var jobs []contract.Job
	for rows.Next() {
		var id, raw string
		must(t, rows.Scan(&id, &raw))
		var payload struct {
			Job contract.Job `json:"job"`
		}
		must(t, json.Unmarshal([]byte(raw), &payload))
		ids, jobs = append(ids, contract.UUID(id)), append(jobs, payload.Job)
	}
	must(t, rows.Err())
	return ids, jobs
}

// report is a worker report of kind for job's run, caused by its start_job's first attempt.
func report(task contract.UUID, cmd contract.UUID, job contract.Job, kind contract.EventKind, payload any) contract.EventRecord {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		panic(err)
	}
	run, attempt, causation := job.StageRunID, 1, contract.EventRecordCausationKindCommand
	return contract.EventRecord{Schema: "faro.event.v1", Ts: contract.Timestamp(fixtureClock().Format(time.RFC3339Nano)),
		Kind: kind, TaskID: &task, StageRunID: &run, Actor: contract.Actor{Kind: "system", ID: "worker"},
		CausationID: &cmd, CausationKind: &causation, CausationAttempt: &attempt, Payload: body}
}

// A run's recorded output is kept in the database, not only in the writer's memory: task detail read from the store
// shows it, and an engine that never saw the run builds the resumed job's checkout from it.
func TestRwOutputSurvivesTheStoreAndSeedsTheResume(t *testing.T) {
	t.Parallel()
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	root := t.TempDir()
	repo := contract.ConfigReposElem{ID: "fixture", MainBranch: "main", Remote: filepath.Join(root, "origin"),
		Path: contract.AbsPath(filepath.Join(root, "clone"))}
	cfg := example[contract.Config](t, "config.example")
	withDev(t, &cfg, repo, 4096)
	writer := engine.New(db, cfg, suiteRoles(), fixtureClock, nil)
	reply := submitDev(t, writer, repo.ID, nil)
	cmds, jobs := startJobs(t, db)
	if len(jobs) != 1 {
		t.Fatalf("%d start jobs, want the implement run's one", len(jobs))
	}
	first, task := jobs[0], reply.TaskID
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	if _, err := writer.ClaimCommandAttempt(ctx, string(cmds[0]), 0, stamp); err != nil {
		t.Fatal(err)
	}
	hexRun := strings.ReplaceAll(string(first.StageRunID), "-", "")
	must(t, writer.Submit(ctx, report(task, cmds[0], first, contract.EventKindStageRunStarted, map[string]any{
		"unit": "faro-R" + hexRun + ".service", "run_dir": "runs/" + hexRun, "recovered": false,
		"process":        map[string]any{"pid": 4242, "pid_start_time": 4242, "boot_id": "0193a1b2-c3d4-7e5f-8a9b-000000000099"},
		"workspace_path": string(first.Paths.Workspace), "temp_dir": "/var/tmp/faro/t3f9c0a1e", "broker_ref": nil,
		"cli_version": "2.1.322", "cli_version_untested": false, "session_id": first.Spec.Agent.Session.SessionID,
		"prompt_sha256": strings.Repeat("b", 64), "agent_skills_commit": strings.Repeat("a", 40),
	})))
	output := contract.StageOutput{RepoID: repo.ID, Base: contract.GitSHA(strings.Repeat("1", 40)),
		Commit: contract.GitSHA(strings.Repeat("2", 40)), Ref: "refs/faro/out/" + hexRun}
	body := map[string]any{"status": "blocked", "title": "Fixture change", "summary": "Needs a choice.",
		"changes_md": "One change.", "checks": []any{}, "found": []any{}, "question": map[string]any{"text": "Which way?",
			"default_option": "theirs", "options": []any{map[string]any{"id": "ours", "label": "Ours"},
				map[string]any{"id": "theirs", "label": "Theirs"}}}}
	must(t, writer.Submit(ctx, report(task, cmds[0], first, contract.EventKindStageRunEnded, map[string]any{
		"state": "succeeded", "failure": nil, "running_s": 60, "invocations": []any{}, "transcript": nil,
		"result": map[string]any{"schema": "faro/result.dev.v2", "body": body, "routing_key": "blocked",
			"tree_sha": nil, "output": output},
	})))

	detail, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), task)
	must(t, err)
	if !found || len(detail.StageRuns) != 1 || len(detail.Gates) != 1 {
		t.Fatalf("task detail %+v, want one run and its decision gate", detail)
	}
	if got := detail.StageRuns[0].Output; got == nil || !reflect.DeepEqual(*got, output) {
		t.Fatalf("stored run output %v, want %v", got, output)
	}

	fresh := engine.New(db, cfg, suiteRoles(), fixtureClock, nil)
	reason := contract.ReasonText("ours")
	_, err = fresh.AnswerGate(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, detail.Gates[0].ID,
		contract.AnswerRequest{Schema: "faro.answer-request.v1", IdempotencyKey: "rw-store", Option: "ours", Reason: &reason})
	must(t, err)
	must(t, fresh.Schedule(ctx))
	_, jobs = startJobs(t, db)
	if len(jobs) != 2 {
		t.Fatalf("%d start jobs, want the resumed run's after the first", len(jobs))
	}
	c := jobs[1].Repos[0].Checkout
	if c == nil || c.Commit != output.Commit || c.FromRun != first.StageRunID {
		t.Fatalf("resumed checkout %+v, want %s from run %s", c, output.Commit, first.StageRunID)
	}
}
