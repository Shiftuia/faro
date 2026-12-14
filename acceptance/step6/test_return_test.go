package step6_test

// The writer and the aggregate decide whether a result fits with one rule, history included: a test_right is valid
// only while a test return is outstanding, so the writer counts an entry test author's test_right for nothing when
// the run is stopping, and the stop's capacity loss decides as it does for any unfit result.

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// devConfig is cfg with what a dev.repo task needs from config: the writable [harvest] and [git] author, both build
// capacities, the three writing roles bound to dev.repo with an rw ceiling and the read-only architect.
func devConfig(cfg contract.Config) contract.Config {
	cfg.Harvest = &contract.ConfigHarvest{Gitleaks: "/usr/local/bin/gitleaks",
		MaxChangedFiles: 400, MaxChangedBytes: 8388608, MaxFileBytes: 2097152, MinFreeMiB: 2048}
	cfg.Git = &contract.ConfigGit{CredentialHelper: "/bin/false",
		Author: &contract.GitIdentity{Name: "Faro Harvest", Email: "faro@example.invalid"}}
	for _, key := range []string{"agent-build", "check"} {
		cfg.Capacity[key] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	}
	for _, role := range []string{"test-author", "dev", "reviewer"} {
		cfg.Roles[role] = contract.RoleBridge{PermissionCeiling: []contract.Permission{contract.PermissionRo, contract.PermissionRw},
			WorkTypes: []contract.Key{"dev.repo"}}
	}
	// dev.repo v12's design stage runs the read-only architect.
	cfg.Roles["architect"] = contract.RoleBridge{PermissionCeiling: []contract.Permission{contract.PermissionRo},
		WorkTypes: []contract.Key{"dev.repo"}}
	return cfg
}

// devIntake is a dev.repo task on hostres.
func devIntake(t *testing.T, key string) object {
	s := intake(t, key)
	s["work_type"] = "dev.repo"
	return s
}

// startJobOf is the task's one run of stage with its start command and the session its job names.
func startJobOf(t *testing.T, f *fixture, task contract.UUID, stage string) (run, cmd contract.UUID, session string) {
	t.Helper()
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM stage_runs r JOIN outbox o ON o.stage_run_id=r.id
		WHERE r.task_id=? AND r.stage=? AND o.kind='start_job'`, task, stage).Scan(&run, &cmd, &session))
	return run, cmd, session
}

// testsResult is a faro/result.tests.v3 result of key, with an output when it is done.
func testsResult(run contract.UUID, key string) object {
	body := object{"status": key, "title": "Fixture tests", "summary": "Wrote the fixture tests.",
		"changes_md": "Tests.", "checks": []object{}, "question": nil, "test_right": nil, "no_tests": nil, "found": []object{}}
	res := object{"schema": "faro/result.tests.v3", "routing_key": key, "body": body, "tree_sha": nil}
	if key == "test_right" {
		body["test_right"] = object{"reason": "The test stands."}
		return res
	}
	res["output"] = object{"repo_id": "hostres", "base": commitSHA(), "commit": string(digest("tests"))[:40],
		"ref": "refs/faro/out/" + hexOf(run)}
	return res
}

func hexOf(id contract.UUID) string { return strings.ReplaceAll(string(id), "-", "") }

// A dev.repo test author stopping for a capacity loss reports a result: done fits, and its success stands; the entry
// run's test_right answers no return, so the writer finds it unfit as the aggregate would, and the capacity loss
// decides: failed(capacity_lost) with a fresh attempt waiting, no gate and no implement run.
func TestStoppingTestAuthorsResultFitsByTheTaskHistory(t *testing.T) {
	for _, key := range []string{"done", "test_right"} {
		t.Run(key, func(t *testing.T) {
			cfg := devConfig(brokerConfig(t, example[contract.Config](t, "config.example"), "fake"))
			f := setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
			shipped.SeedAllResultSchemas(t, f.db)
			now := instant(epoch)
			b := brokertest.NewFake("held")
			e := f.brokerEngine(func() time.Time { return now }, b)
			task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, devIntake(t, "test-author-loss-"+key), 201, "")["task_id"].(string))
			must(t, e.Schedule(t.Context()))
			run, cmd, session := startJobOf(t, f, task, "write_tests")
			_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
			must(t, err)
			must(t, e.ReconcileCapacity(t.Context()))
			want(t, capacity(t, f, run), "held")
			start := startedReport(t, f, task, run, cmd)
			start.Ts, start.Payload["session_id"] = epoch, session
			must(t, e.Submit(t.Context(), start))
			want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")

			now = instant(minute)
			b.Transition(run, "lost", "revoked")
			must(t, e.ReconcileCapacity(t.Context()))
			want(t, scalar[string](t, f.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", run), "stopping/capacity_lost")
			stop := claimStop(t, f, e, run, minute)
			reportQuiesced(t, f, e, task, run, stop, minute)
			end := endedReport(t, task, run, stop, session, "done")
			end.Payload["result"] = testsResult(run, key)
			must(t, e.Submit(t.Context(), end))

			gates := scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task)
			implement := scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='implement'", task)
			if key == "done" {
				want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "succeeded")
				want(t, implement, 1)
				want(t, gates, 0)
				return
			}
			want(t, scalar[string](t, f.peer, "SELECT state||'/'||COALESCE(failure_class,'-') FROM stage_runs WHERE id=?", run),
				"failed/capacity_lost")
			want(t, scalar[int](t, f.peer, `SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='write_tests'
				AND attempt=2 AND state='waiting'`, task), 1)
			want(t, gates, 0)
			want(t, implement, 0)
		})
	}
}
