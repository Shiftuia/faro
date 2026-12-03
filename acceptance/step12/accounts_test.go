package step12_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// accountRow is the queue's entry for account.
func accountRow(t *testing.T, q object, account string) object {
	t.Helper()
	return find(t, q["accounts"], "account_id", account)
}

func wantUsage(t *testing.T, usage any, cost string, partial bool) {
	t.Helper()
	wantCost(t, usage.(object)["cost_usd"], cost)
	want(t, usage.(object)["partial"], any(partial))
}

// TestQueueAccounts pins AC-8: the queue lists every configured account in
// config order, disabled ones included, with the runs holding it, the usage
// of its invocations that ended in [computed_at - 24 h, computed_at) and
// [computed_at - 7 d, computed_at), and the windows of its latest ended run
// that reported any.
func TestQueueAccounts(t *testing.T) {
	f := setup(t)
	primary := f.cfg.Routing.Accounts[0]
	primary.MaxConcurrent = 2
	spare, idle := primary, primary
	spare.ID, spare.Enabled, spare.MaxConcurrent = "spare", false, 1
	idle.ID = "idle"
	f.cfg.Routing.Accounts = []contract.Account{primary, spare, idle}
	computed := plus(48 * time.Hour)

	// Primary: two runs hold it, and one ended run spent at four instants.
	for _, n := range []int{10, 11} {
		f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
		f.seedRun(t, runSeed{n: n * 10, task: n, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch})
	}
	f.finished(t, 12, "execute", "failed", "transient", 5, epoch, costs("0.1", "0.2", "0.4", "0.8")...)
	for n, ended := range []string{plus(30 * time.Hour), plus(10 * time.Hour), computed, plus(24 * time.Hour)} {
		write(t, f.db, "UPDATE invocations SET ended_at=? WHERE stage_run_id=? AND n=?", ended, id(120), n+1)
	}
	// Primary's windows: an older report, the latest report, then a later run
	// that reported none.
	older := []object{{"window": "five_hour", "status": "allowed", "resets_at": gateTime}}
	latest := []object{{"window": "seven_day", "status": "allowed_warning", "resets_at": gateTime},
		{"window": "five_hour", "status": nil, "resets_at": nil}}
	for i, w := range [][]object{older, latest, nil} {
		n := 13 + i
		f.finished(t, n, "execute", "succeeded", "", 5, plus(time.Duration(i)*time.Hour))
		if w != nil {
			write(t, f.db, "UPDATE stage_runs SET limit_windows_json=? WHERE id=?", encoded(t, w), id(n*10))
		}
	}
	// Spare: one partial invocation inside both windows; it reported windows
	// too, but they belong to it alone.
	f.finished(t, 20, "execute", "failed", "transient", 5, epoch, invSeed{cost: "1", partial: true})
	write(t, f.db, "UPDATE invocations SET ended_at=? WHERE stage_run_id=?", plus(40*time.Hour), id(200))
	write(t, f.db, "UPDATE stage_runs SET account_id='spare', limit_windows_json=? WHERE id=?", encoded(t, older), id(200))

	q := read(t, f.reads(at(computed)), "/v1/queue", schemaQueue)
	var order []any
	for _, a := range list(t, q["accounts"]) {
		order = append(order, a.(object)["account_id"])
	}
	want(t, encoded(t, order), encoded(t, []string{"primary-account", "spare", "idle"}))

	p := accountRow(t, q, "primary-account")
	want(t, p["cli"], any("subscription"))
	want(t, p["enabled"], any(true))
	want(t, integer(t, p["max_concurrent"]), 2)
	want(t, integer(t, p["active_runs"]), 2)
	wantUsage(t, p["usage_24h"], "0.9", false)
	wantUsage(t, p["usage_7d"], "1.1", false)
	want(t, encoded(t, p["windows"]), encoded(t, latest))
	want(t, p["windows_stage_run_id"], any(id(140)))
	want(t, p["windows_observed_at"], any(plus(time.Hour)))

	s := accountRow(t, q, "spare")
	want(t, s["enabled"], any(false))
	want(t, integer(t, s["active_runs"]), 0)
	wantUsage(t, s["usage_24h"], "1", true)
	wantUsage(t, s["usage_7d"], "1", true)
	want(t, encoded(t, s["windows"]), encoded(t, older))
	want(t, s["windows_stage_run_id"], any(id(200)))

	i := accountRow(t, q, "idle")
	want(t, integer(t, i["active_runs"]), 0)
	wantUsage(t, i["usage_24h"], "0", false)
	wantUsage(t, i["usage_7d"], "0", false)
	want(t, integer(t, i["usage_7d"].(object)["input_tokens"]), 0)
	want(t, encoded(t, i["windows"]), "[]")
	want(t, i["windows_observed_at"], nil)
	want(t, i["windows_stage_run_id"], nil)
}

// TestEndedRunWindowsReachTheQueue pins AC-8 through the writer: the
// limit_windows a stage_run.ended reports are what the queue shows for the
// run's account, observed at the run's end.
func TestEndedRunWindowsReachTheQueue(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	task := submit(t, f.writes(e), "windows-reach-queue")
	must(t, e.Schedule(t.Context()))
	run, cmd, session := claimedJob(t, f, task)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Submit(t.Context(), startedReport(t, f, task, run, cmd, session)))
	now = instant(minute)
	end := limitEnd(t, task, run, cmd, session, gateTime)
	windows := []object{
		{"window": "five_hour", "status": "rejected", "resets_at": gateTime},
		{"window": "seven_day", "status": "allowed", "resets_at": nil},
		{"window": "seven_day_opus", "status": nil, "resets_at": nil},
	}
	end.Payload["limit_windows"] = windows
	must(t, e.Submit(t.Context(), end))

	h := f.reads(at(minute))
	ended := read(t, h, "/v1/stage-runs/"+string(run), schemaStageRun)
	want(t, ended["state"], any("failed"))
	q := read(t, h, "/v1/queue", schemaQueue)
	account := accountRow(t, q, string(f.cfg.Routing.Accounts[0].ID))
	want(t, encoded(t, account["windows"]), encoded(t, windows))
	want(t, account["windows_stage_run_id"], any(string(run)))
	want(t, account["windows_observed_at"], ended["ended_at"])
}
