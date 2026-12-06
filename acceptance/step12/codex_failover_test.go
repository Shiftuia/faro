package step12_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// codexRouting is the owner's intended wiring (task 882): two codex accounts with a disabled one
// between them, then the Claude subscription account; every stage tries codex first and the
// subscription model second.
func codexRouting(t *testing.T) *fixture {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	claude := cfg.Routing.Accounts[0]
	codex := func(id string, enabled bool) contract.Account {
		return contract.Account{
			ID: contract.Key(id), CLI: contract.CLICodex, Enabled: enabled, MaxConcurrent: 2,
			TokenFile: contract.AbsPath("/home/fixture/.config/faro/codex/" + id + "/auth.json"),
		}
	}
	// claude stays first in the list so the fixture's own account edits still land on it.
	cfg.Routing.Accounts = []contract.Account{claude, codex("codex-a", true), codex("codex-off", false), codex("codex-b", true)}
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{
			{CLI: contract.CLICodex, Model: "gpt-5.2-codex", Effort: contract.EffortHigh},
			{CLI: claude.CLI, Model: "primary-model", Effort: contract.EffortHigh},
		},
	}}
	return setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
}

// admittedJob is the start_job of run's admission: its command, the session it assigns, and the
// route the job carries.
func admittedJob(t *testing.T, f *fixture, run contract.UUID) (cmd contract.UUID, session, route string) {
	t.Helper()
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id'),
		json_extract(o.payload_json,'$.job.spec.agent.route.cli')||'/'||json_extract(o.payload_json,'$.job.spec.agent.route.account_id')
		FROM events admit JOIN outbox o ON o.caused_by_event=admit.id
		WHERE admit.kind='stage_run.admitted' AND admit.stage_run_id=? AND o.kind='start_job'`, run).Scan(&cmd, &session, &route))
	return cmd, session, route
}

// endRun claims run's start, reports it started and ends it with failure; then the engine looks.
func endRun(t *testing.T, f *fixture, e *engine.Engine, task, run, cmd contract.UUID, session string, failure object) {
	t.Helper()
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Submit(t.Context(), startedReport(t, f, task, run, cmd, session)))
	end := limitEnd(t, task, run, cmd, session, gateTime)
	for k, v := range failure {
		end.Payload["failure"].(object)[k] = v
	}
	must(t, e.Submit(t.Context(), end))
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Schedule(t.Context()))
}

// attempt is the task's run of the execute stage at attempt n, and its route as recorded.
func attempt(t *testing.T, f *fixture, task contract.UUID, n int) (contract.UUID, string, string, sql.NullString) {
	t.Helper()
	var run contract.UUID
	var state, route string
	var resumed sql.NullString
	if scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='execute' AND attempt=?", task, n) == 0 {
		t.Fatalf("no attempt %d: the stage did not move on (task %s, open gates %d)", n,
			scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task),
			scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=? AND state='open'", task))
	}
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT id, state, coalesce(resolved_cli||'/'||account_id, ''), resumed_from
		FROM stage_runs WHERE task_id=? AND stage='execute' AND attempt=?`, task, n).Scan(&run, &state, &route, &resumed))
	return run, state, route, resumed
}

// Task 882 AC-2: a usage limit on codex account A moves the stage to the next enabled codex
// account B at once, whether or not A named a reset, and a limit on B moves it to the next
// candidate, the subscription account: each retry starts fresh on its new route, without waiting
// for a reset and without resuming a session another account holds.
func TestCodexLimitFallsThroughAccountsThenCandidates(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	task := submit(t, f.writes(e), "codex-failover")
	must(t, e.Schedule(t.Context()))

	run1, cmd1, session1 := claimedJob(t, f, task)
	if _, _, route := admittedJob(t, f, run1); route != "codex/codex-a" {
		t.Fatalf("attempt 1 routed %s, want the first codex account", route)
	}
	now = instant(minute)
	// A's limit names no reset: the Codex stream gives none in machine form.
	endRun(t, f, e, task, run1, cmd1, session1, object{"resets_at": nil})

	run2, state2, route2, resumed2 := attempt(t, f, task, 2)
	if route2 != "codex/codex-b" || state2 != "starting" || resumed2.Valid {
		t.Fatalf("attempt 2 %s routed %q resumed from %v, want codex-b starting now, fresh", state2, route2, resumed2)
	}
	cmd2, session2, job2 := admittedJob(t, f, run2)
	want(t, job2, "codex/codex-b")
	want(t, scalar[string](t, f.peer, "SELECT json_extract(payload_json,'$.job.spec.agent.session.mode') FROM outbox WHERE id=?", cmd2), "new")
	if session2 == session1 {
		t.Error("attempt 2 reuses the session account A ran")
	}
	// B's limit names a reset hours away; a candidate remains, so nothing waits for it.
	endRun(t, f, e, task, run2, cmd2, session2, object{"resets_at": gateTime})

	run3, state3, route3, resumed3 := attempt(t, f, task, 3)
	if route3 != "subscription/primary-account" || state3 != "starting" || resumed3.Valid {
		t.Fatalf("attempt 3 %s routed %q resumed from %v, want the subscription account starting now, fresh", state3, route3, resumed3)
	}
	_, _, job3 := admittedJob(t, f, run3)
	want(t, job3, "subscription/primary-account")
	want(t, scalar[string](t, f.peer, "SELECT resolved_model FROM stage_runs WHERE id=?", run3), "primary-model")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND account_id='codex-off'", task), 0)
}

// Task 882 AC-2: an expired codex login is a typed auth failure that stops for the owner: the
// task's failure gate opens on that run, no other account is tried behind the owner's back, and
// no account is disabled.
func TestCodexAuthFailureGatesWithoutFailover(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	task := submit(t, f.writes(e), "codex-auth")
	must(t, e.Schedule(t.Context()))
	run1, cmd1, session1 := claimedJob(t, f, task)
	now = instant(minute)
	endRun(t, f, e, task, run1, cmd1, session1, object{"class": "auth", "http_status": 401, "resets_at": nil})

	want(t, scalar[string](t, f.peer, "SELECT failure_class FROM stage_runs WHERE id=?", run1), "auth")
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 1)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM gates WHERE task_id=? AND stage_run_id=? AND kind='failure' AND state='open'", task, run1), 1)
	q := read(t, f.reads(at(minute)), "/v1/queue", schemaQueue)
	for _, id := range []string{"codex-a", "codex-b", "primary-account"} {
		want(t, accountRow(t, q, id)["enabled"], any(true))
	}
	want(t, accountRow(t, q, "codex-a")["cli"], any("codex"))
}
