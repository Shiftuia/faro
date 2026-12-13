package step12_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// Task 15902 (AC-1): an enabled account with no usage observation for quota.probe_after_h hours (default 24) gets
// one cheap probe run, and the windows that run's CLI reports become the account's fresh limits, exactly as a
// normal run's do. The tests compile against two engine methods and the regenerated config.v1:
//
//	// ProbeAccounts is one maintenance tick: it submits one probe run for every account that is due. Run
//	// applies one at its start and keeps ticking while it runs.
//	func (e *Engine) ProbeAccounts(ctx context.Context) error
//	// SetProbedCLIs names the CLIs whose runner reports usage in its stream; only their accounts are probed,
//	// none until it is called. The composition root sets it from the runner registry (an agy account is
//	// not probed when its runner reports no usage).
//	func (e *Engine) SetProbedCLIs(clis []contract.CLI)
//
// An account is due when it is enabled in config, not switched off (account_off) and its CLI is probed, has no
// probe in flight, and probe_after_h has passed since the newest of: its newest observed window, its last probe's
// submission, and, for an account never observed, the first config.applied (the fixture's, at epoch). A tick
// followed by Schedule brings a due account's probe to its start_job through the normal path; a test finds the
// probe as the start_job routed to that account and drives its run with ordinary started and ended reports. A
// probe's start_job routes the account's own CLI at effort low, with permissions ["ro"], no repo and a wall
// budget of at most 600 s; its model is the implementer's choice. A probe is no task GET /v1/tasks lists, and a
// failed probe is not retried before the next probe_after_h. Fixtures name no declaration or role of their own
// for the probe: every shipped declaration is pinned, and a config.v1 zero probe_after_h (a config not loaded
// through config.Load, as in older fixtures) is the implementer's to treat as off.

// probeCLIs are the CLIs whose runners report usage in their stream in these fixtures: agy is not one.
var probeCLIs = []contract.CLI{contract.CLISubscription, contract.CLICodex}

// probeRouting holds one probed enabled account, codex-a, beside accounts that must never be probed: the
// subscription account disabled, codex-off disabled and agy-a, enabled but on a CLI that reports no usage.
func probeRouting(t *testing.T) *fixture {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	primary := cfg.Routing.Accounts[0]
	primary.Enabled = false
	account := func(id string, cli contract.CLI, enabled bool) contract.Account {
		return contract.Account{ID: contract.Key(id), CLI: cli, Enabled: enabled, MaxConcurrent: 2,
			TokenFile: contract.AbsPath("/home/fixture/.config/faro/" + id + "/auth.json")}
	}
	cfg.Routing.Accounts = []contract.Account{primary, account("codex-a", contract.CLICodex, true),
		account("codex-off", contract.CLICodex, false), account("agy-a", contract.CLIAgy, true)}
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{
			{CLI: contract.CLICodex, Model: "gpt-5.2-codex", Effort: contract.EffortHigh},
			{CLI: contract.CLIAgy, Model: "gemini-3-pro", Effort: contract.EffortHigh},
			{CLI: primary.CLI, Model: "primary-model", Effort: contract.EffortHigh},
		},
	}}
	cfg.Quota.ProbeAfterH = 24
	f := setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
	shipped.SeedAllResultSchemas(t, f.db)
	return f
}

// probeEngine is an engine on the fixture's fake broker whose clock reads *now, probing probeCLIs.
func (f *fixture) probeEngine(now *time.Time) *engine.Engine {
	e := f.brokerEngine(func() time.Time { return *now }, brokertest.NewFake("held"))
	e.SetProbedCLIs(probeCLIs)
	return e
}

// tick runs one maintenance tick, then schedules to a fixed point so a submitted probe reaches its start_job.
func tick(t *testing.T, e *engine.Engine) {
	t.Helper()
	must(t, e.ProbeAccounts(t.Context()))
	must(t, e.Schedule(t.Context()))
}

// stamp is the canonical timestamp of d after epoch.
func stamp(d time.Duration) string {
	return instant(epoch).Add(d).Format("2006-01-02T15:04:05.000000000Z")
}

// startJob is one start_job routed to an account, with the run it starts and the job it carries.
type startJob struct {
	task, run, cmd contract.UUID
	session        string
	job            object
}

// startJobs are the start_jobs routed to account in creation order, leaving out the runs of the tasks in except.
func startJobs(t *testing.T, f *fixture, account string, except ...contract.UUID) []startJob {
	t.Helper()
	rows, err := f.peer.QueryContext(t.Context(), `SELECT o.id, coalesce(o.task_id,''), coalesce(o.stage_run_id,''),
		json_extract(o.payload_json,'$.job.spec.agent.session.session_id'), json_extract(o.payload_json,'$.job')
		FROM outbox o WHERE o.kind='start_job' AND json_extract(o.payload_json,'$.job.spec.agent.route.account_id')=?
		ORDER BY o.seq`, account)
	must(t, err)
	defer func() { _ = rows.Close() }()
	var out []startJob
	for rows.Next() {
		var j startJob
		var session sql.NullString
		var raw string
		must(t, rows.Scan(&j.cmd, &j.task, &j.run, &session, &raw))
		must(t, json.Unmarshal([]byte(raw), &j.job))
		j.session = session.String
		skip := false
		for _, task := range except {
			skip = skip || j.task == task
		}
		if !skip {
			out = append(out, j)
		}
	}
	must(t, rows.Err())
	return out
}

// onlyProbe is the one start_job routed to account; it fails the test unless there is exactly one.
func onlyProbe(t *testing.T, f *fixture, account string) startJob {
	t.Helper()
	jobs := startJobs(t, f, account)
	if len(jobs) != 1 {
		t.Fatalf("%d start_jobs routed to %s, want one probe", len(jobs), account)
	}
	return jobs[0]
}

// member walks keys down nested JSON objects.
func member(t *testing.T, v any, keys ...string) any {
	t.Helper()
	for _, k := range keys {
		o, ok := v.(object)
		if !ok {
			t.Fatalf("%v has no member %q: not an object", v, k)
		}
		v = o[k]
	}
	return v
}

// endProbe starts p's run at started and ends it at ended (the engine's clock is moved to each): failed with the
// fixture's limit failure changed by failure, reporting windows as its limit_windows (nil reports none); then the
// engine looks.
func endProbe(t *testing.T, f *fixture, e *engine.Engine, now *time.Time, p startJob, started, ended string,
	failure object, windows []object) {
	t.Helper()
	*now = instant(started)
	_, err := e.ClaimCommandAttempt(t.Context(), string(p.cmd), 0, started)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	start := startedReport(t, f, p.task, p.run, p.cmd, p.session)
	start.Ts = contract.Timestamp(started)
	must(t, e.Submit(t.Context(), start))
	*now = instant(ended)
	end := limitEnd(t, p.task, p.run, p.cmd, p.session, gateTime)
	end.Ts = contract.Timestamp(ended)
	inv := end.Payload["invocations"].([]any)[0].(object)
	inv["started_at"], inv["ended_at"] = started, ended
	for k, v := range failure {
		end.Payload["failure"].(object)[k] = v
	}
	delete(end.Payload, "limit_windows")
	if windows != nil {
		end.Payload["limit_windows"] = windows
	}
	must(t, e.Submit(t.Context(), end))
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Schedule(t.Context()))
}

// listedTasks is how many tasks GET /v1/tasks lists at ts.
func listedTasks(t *testing.T, f *fixture, ts string) int {
	t.Helper()
	return len(list(t, read(t, f.reads(at(ts)), "/v1/tasks", schemaTaskList)["items"]))
}

// AC-1: an enabled account never observed is unknown from the first config.applied; 24 hours later one tick
// starts exactly one probe on it, a cheap read-only run on its own CLI that no task list shows, and further ticks
// add none while that probe is in flight, however late.
func TestQuotaProbeStartsOneCheapRunOnAnAccountUnknownFor24Hours(t *testing.T) {
	f := probeRouting(t)
	now := instant(stamp(time.Hour))
	e := f.probeEngine(&now)
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a")), 0)

	now = instant(stamp(24*time.Hour + time.Minute))
	tick(t, e)
	p := onlyProbe(t, f, "codex-a")
	if p.task == "" || p.run == "" {
		t.Fatalf("the probe's start_job names task %q and run %q, want the run it starts", p.task, p.run)
	}
	route := member(t, p.job, "spec", "agent", "route")
	want(t, member(t, route, "account_id"), any("codex-a"))
	want(t, member(t, route, "cli"), any("codex"))
	want(t, member(t, route, "effort"), any("low"))
	if model, _ := member(t, route, "model").(string); model == "" {
		t.Errorf("the probe's route names no model: %v", route)
	}
	want(t, member(t, p.job, "spec", "agent", "token_file"), any("/home/fixture/.config/faro/codex-a/auth.json"))
	want(t, encoded(t, member(t, p.job, "spec", "agent", "permissions")), `["ro"]`)
	want(t, encoded(t, member(t, p.job, "repos")), `[]`)
	wall, ok := member(t, p.job, "timeouts", "wall_s").(float64)
	if !ok || wall <= 0 || wall > 600 {
		t.Errorf("the probe's wall budget is %v s, want a tight one of at most 600 s", member(t, p.job, "timeouts", "wall_s"))
	}
	want(t, listedTasks(t, f, stamp(24*time.Hour+time.Minute)), 0)

	tick(t, e)
	now = instant(stamp(72 * time.Hour))
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a")), 1)
}

// AC-1: the windows the probe's CLI reports land on the account as its fresh limits, observed at the probe's end
// and naming the probe's run; the account is then not probed again until probe_after_h after that observation.
func TestQuotaProbeReportedWindowsBecomeTheAccountsFreshLimits(t *testing.T) {
	f := probeRouting(t)
	now := instant(stamp(25 * time.Hour))
	e := f.probeEngine(&now)
	tick(t, e)
	p := onlyProbe(t, f, "codex-a")

	ended := stamp(25*time.Hour + 2*time.Minute)
	fiveHourReset, sevenDayReset := stamp(29*time.Hour), stamp(100*time.Hour)
	endProbe(t, f, e, &now, p, stamp(25*time.Hour+time.Minute), ended, transient, []object{
		{"window": "five_hour", "status": "allowed", "resets_at": fiveHourReset, "used_pct": 12.5},
		{"window": "seven_day", "status": "allowed_warning", "resets_at": sevenDayReset, "used_pct": 81},
	})

	def := quotaPool(t, quotaAccount(t, quotaOf(t, f, ended), "codex-a"), "default")
	five, seven := quotaWindow(t, def, "five_hour"), quotaWindow(t, def, "seven_day")
	wantWindow(t, five, any("allowed"), 12.5, fiveHourReset, ended, p.run)
	wantWindow(t, seven, any("allowed_warning"), 81, sevenDayReset, ended, p.run)
	want(t, five["freshness"], any("fresh"))
	want(t, seven["freshness"], any("fresh"))
	want(t, listedTasks(t, f, ended), 0)

	now = instant(stamp(25*time.Hour + 2*time.Minute + 23*time.Hour))
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a")), 1)
	now = instant(stamp(25*time.Hour + 2*time.Minute + 24*time.Hour + time.Minute))
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a")), 2)
}

// AC-1: a window any run of the account reported counts: an account a normal run observed ten hours in is not
// probed when the config's 24 hours pass, only 24 hours after that observation.
func TestQuotaProbeWaits24HoursAfterAnyRunsObservation(t *testing.T) {
	f := probeRouting(t)
	now := instant(epoch)
	e := f.probeEngine(&now)
	j := admitted(t, f, e, submit(t, f.writes(e), "probe-normal-run"))
	want(t, len(startJobs(t, f, "codex-a")), 1)
	observed := stamp(10 * time.Hour)
	now = instant(observed)
	endAt(t, f, e, j, observed, transient, []object{
		{"window": "five_hour", "status": "allowed", "resets_at": nil, "used_pct": 3},
	})
	cancel(t, f.writes(e), j.task, "probe-normal-run-cancel")
	must(t, e.Schedule(t.Context()))

	now = instant(stamp(25 * time.Hour))
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a", j.task)), 0)
	now = instant(stamp(34*time.Hour + time.Minute))
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a", j.task)), 1)
}

// AC-1: a failed probe that reported no window is not retried at once, nor as a further attempt of its run: the
// account is probed again only once probe_after_h has passed since that probe.
func TestFailedQuotaProbeIsRetriedOnlyAtTheNextWindow(t *testing.T) {
	f := probeRouting(t)
	now := instant(stamp(24*time.Hour + time.Minute))
	e := f.probeEngine(&now)
	tick(t, e)
	p := onlyProbe(t, f, "codex-a")
	endProbe(t, f, e, &now, p, stamp(24*time.Hour+2*time.Minute), stamp(24*time.Hour+3*time.Minute), transient, nil)

	for _, at := range []time.Duration{24*time.Hour + 4*time.Minute, 26 * time.Hour, 47 * time.Hour} {
		now = instant(stamp(at))
		tick(t, e)
		if n := len(startJobs(t, f, "codex-a")); n != 1 {
			t.Fatalf("%s after epoch, %d start_jobs routed to codex-a, want the failed probe alone", at, n)
		}
	}
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", p.task), 1)

	now = instant(stamp(48*time.Hour + 10*time.Minute))
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a")), 2)
}

// AC-1: only an enabled account is probed: none is while no CLI has been named as reporting usage, nor a disabled
// account, an account switched off, or an account on a CLI that reports no usage; switched back on, the stale
// enabled account is.
func TestQuotaProbeSkipsAccountsThatAreOffOrReportNoUsage(t *testing.T) {
	f := probeRouting(t)
	now := instant(stamp(49 * time.Hour))
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	tick(t, e)
	want(t, total(t, f, "outbox"), 0)

	e.SetProbedCLIs(probeCLIs)
	post(t, f.writes(e), "/v1/switches", switchBody("probe-off-a", "account_off", 1, "codex-a", "shared"), 200)
	tick(t, e)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'"), 0)

	post(t, f.writes(e), "/v1/switches", switchBody("probe-on-a", "account_off", 0, "codex-a", "back"), 200)
	tick(t, e)
	want(t, len(startJobs(t, f, "codex-a")), 1)
	for _, id := range []string{"primary-account", "codex-off", "agy-a"} {
		if n := len(startJobs(t, f, id)); n != 0 {
			t.Errorf("%d start_jobs routed to %s, want none", n, id)
		}
	}
}

// AC-1: faro serve's engine loop ticks by itself: Run, started with an account already stale, brings its probe
// to a start_job without any other call.
func TestEngineRunProbesAStaleAccountByItself(t *testing.T) {
	f := probeRouting(t)
	clock := &stepClock{}
	clock.set(25 * time.Hour)
	e := f.brokerEngine(clock.now, brokertest.NewFake("held"))
	e.SetProbedCLIs(probeCLIs)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- e.Run(ctx) }()
	t.Cleanup(func() {
		stop()
		if err := livewait.Recv(t, done, "the engine to stop", nil); !errors.Is(err, context.Canceled) {
			t.Errorf("the engine stopped with %v, want its context's end", err)
		}
	})
	livewait.Until(t, "a probe start_job routed to codex-a", func() bool {
		return scalar[int](t, f.peer, `SELECT count(*) FROM outbox WHERE kind='start_job'
			AND json_extract(payload_json,'$.job.spec.agent.route.account_id')='codex-a'`) == 1
	})
}
