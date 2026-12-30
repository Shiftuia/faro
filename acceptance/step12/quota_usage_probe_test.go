package step12_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/quota"
)

// Task 58870 (AC-1, AC-2, AC-3): direct CLI usage probes via core/quota.Prober and engine.Engine, and agy's
// "Resets in <span?>" 429 block lifecycle.
//
// Required engine & core/quota symbols:
//   - core/quota.Prober: interface { Usage(ctx context.Context, account contract.Account) ([]contract.LimitWindow, error) }
//   - core/quota.Failure: struct { Reason ...; Err error }
//   - core/quota.Schedule: value type with Due(eligible []contract.Account, probed func(contract.CLI) bool, now time.Time, every time.Duration) []contract.Key
//     and Tried(id contract.Key, at time.Time) Schedule
//   - (*engine.Engine).SetUsageProbers(probers map[contract.CLI]quota.Prober)
//   - (*engine.Engine).ProbeUsage(ctx context.Context) error

type fakeUsageProber struct {
	windows map[contract.Key][]contract.LimitWindow
	errs    map[contract.Key]error
	asked   []contract.Key
}

func (p *fakeUsageProber) Usage(_ context.Context, a contract.Account) ([]contract.LimitWindow, error) {
	p.asked = append(p.asked, a.ID)
	if err := p.errs[a.ID]; err != nil {
		return nil, err
	}
	return slices.Clone(p.windows[a.ID]), nil
}

func twoPoolWindows(betaReset, alphaReset string) []contract.LimitWindow {
	beta, alpha := "beta", "alpha"
	rej, ok := contract.LimitWindowStatusRejected, contract.LimitWindowStatusAllowed
	pct100, pct173, pct0 := contract.Decimal("100"), contract.Decimal("17.3"), contract.Decimal("0")
	gr, tpr := contract.Timestamp(betaReset), contract.Timestamp(alphaReset)
	return []contract.LimitWindow{
		{Pool: &beta, Window: "weekly", Status: &rej, UsedPct: &pct100, ResetsAt: &gr},
		{Pool: &beta, Window: "5h", Status: &ok},
		{Pool: &alpha, Window: "weekly", Status: &ok, UsedPct: &pct173, ResetsAt: &tpr},
		{Pool: &alpha, Window: "5h", Status: &ok, UsedPct: &pct0},
	}
}

func usageProbeRouting(t *testing.T, everyMin int) *fixture {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	acct := func(id string, cli contract.CLI, enabled bool) contract.Account {
		return contract.Account{
			ID: contract.Key(id), CLI: cli, Enabled: enabled, MaxConcurrent: 2,
			TokenFile: contract.AbsPath("/home/fixture/.config/faro/" + id),
		}
	}
	cfg.Routing.Accounts = []contract.Account{
		acct("agy-varya", contract.CLIAgy, true),
		acct("agy-dima", contract.CLIAgy, true),
		acct("agy-off", contract.CLIAgy, true),
		acct("agy-disabled", contract.CLIAgy, false),
		acct("agy-signed-out", contract.CLIAgy, true),
		acct("codex-a", contract.CLICodex, true),
	}
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{
			{CLI: contract.CLIAgy, Model: "gemini-3.1-pro-high", Effort: contract.EffortNone},
			{CLI: contract.CLICodex, Model: "gpt-5.2-codex", Effort: contract.EffortHigh},
		},
	}}
	cfg.Quota.UsageProbeEveryMin = everyMin
	f := setupWithDeclarations(t, cfg, shipped.AllWorkTypes(t))
	shipped.SeedAllResultSchemas(t, f.db)
	return f
}

// AC-2: core/quota.Schedule is the one owner of when an account is due: in config order, skipping CLIs without a
// prober, due at first sight, not due before every, due at every, value-immutable across Tried, and a failed
// attempt that recorded Tried waits the full interval too.
func TestUsageProbeScheduleDueAndTried(t *testing.T) {
	eligible := []contract.Account{
		{ID: "agy-varya", CLI: contract.CLIAgy, Enabled: true},
		{ID: "codex-a", CLI: contract.CLICodex, Enabled: true},
		{ID: "agy-dima", CLI: contract.CLIAgy, Enabled: true},
	}
	probed := func(cli contract.CLI) bool { return cli == contract.CLIAgy }
	t0 := instant(epoch)
	every := time.Hour

	var s0 quota.Schedule
	want(t, encoded(t, s0.Due(eligible, probed, t0, every)), `["agy-varya","agy-dima"]`)

	s1 := s0.Tried("agy-varya", t0)
	// Value semantics: s0 still sees agy-varya due.
	want(t, encoded(t, s0.Due(eligible, probed, t0, every)), `["agy-varya","agy-dima"]`)
	want(t, encoded(t, s1.Due(eligible, probed, t0.Add(59*time.Minute), every)), `["agy-dima"]`)
	want(t, encoded(t, s1.Due(eligible, probed, t0.Add(60*time.Minute), every)), `["agy-varya","agy-dima"]`)

	s2 := s1.Tried("agy-dima", t0.Add(10*time.Minute))
	want(t, len(s2.Due(eligible, probed, t0.Add(59*time.Minute), every)), 0)
	want(t, encoded(t, s2.Due(eligible, probed, t0.Add(60*time.Minute), every)), `["agy-varya"]`)
	want(t, encoded(t, s2.Due(eligible, probed, t0.Add(70*time.Minute), every)), `["agy-varya","agy-dima"]`)
}

// AC-2 & AC-3: a usage probe records a quota.probed event and writes both pools' windows with source="probe",
// stage_run_id=null, freshness="fresh" (turning "stale" after 1h), and blocked_until; `faro quota` prints the
// read unchanged.
func TestUsageProbeRecordsTwoPoolsWithSourceProbeAndFreshness(t *testing.T) {
	f := usageProbeRouting(t, 60)
	now := instant(minute)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	post(t, f.writes(e), "/v1/switches", switchBody("off-agy", "account_off", 1, "agy-off", "paused"), 200)
	must(t, e.RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "agy-signed-out"))

	betaReset, alphaReset := plus(5*24*time.Hour), plus(4*time.Hour)
	prober := &fakeUsageProber{windows: map[contract.Key][]contract.LimitWindow{
		"agy-varya": twoPoolWindows(betaReset, alphaReset),
		"agy-dima":  twoPoolWindows(betaReset, alphaReset),
	}}
	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: prober})
	must(t, e.ProbeUsage(t.Context()))

	want(t, encoded(t, prober.asked), `["agy-varya","agy-dima"]`)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='quota.probed'"), 2)

	q := quotaOf(t, f, plus(5*time.Minute))
	a := quotaAccount(t, q, "agy-varya")
	want(t, names(t, a["pools"], "pool"), `["alpha","beta"]`)

	beta := quotaPool(t, a, "beta")
	quotaInstant(t, "beta blocked_until", beta["blocked_until"], betaReset)
	wantProbeWindow(t, quotaWindow(t, beta, "weekly"), any("rejected"), 100, betaReset, minute, "fresh")
	wantProbeWindow(t, quotaWindow(t, beta, "5h"), any("allowed"), -1, "", minute, "fresh")

	alpha := quotaPool(t, a, "alpha")
	want(t, alpha["blocked_until"], nil)
	wantProbeWindow(t, quotaWindow(t, alpha, "weekly"), any("allowed"), 17.3, alphaReset, minute, "fresh")
	wantProbeWindow(t, quotaWindow(t, alpha, "5h"), any("allowed"), 0, "", minute, "fresh")

	// Stale after 3600 s.
	staleQ := quotaOf(t, f, plus(time.Hour+2*time.Minute))
	want(t, quotaWindow(t, quotaPool(t, quotaAccount(t, staleQ, "agy-varya"), "alpha"), "weekly")["freshness"], any("stale"))

	// `faro quota` prints GET /v1/quota unchanged.
	reads := f.reads(at(plus(5 * time.Minute)))
	status, out, errOut := run(t, &loopback{h: reads}, token, "quota")
	want(t, status, 0)
	want(t, errOut, "")
	want(t, canon(t, []byte(out)), canon(t, get(t, reads, "/v1/quota", token).Body.Bytes()))
}

func wantProbeWindow(t *testing.T, w object, status any, used float64, resets, observed, freshness string) {
	t.Helper()
	name := w["window"].(string)
	want(t, w["status"], status)
	percent(t, name, w["used_pct"], used)
	quotaInstant(t, name+" resets_at", w["resets_at"], resets)
	quotaInstant(t, name+" observed_at", w["observed_at"], observed)
	want(t, w["source"], any("probe"))
	want(t, w["stage_run_id"], nil)
	want(t, w["freshness"], any(freshness))
}

// AC-2: no second probe runs at 59 minutes; a second probe runs at 60 minutes (and respects a custom config span).
func TestUsageProbeIntervalSkipsAt59MinAndProbesAt60Min(t *testing.T) {
	f := usageProbeRouting(t, 60)
	now := instant(minute)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	post(t, f.writes(e), "/v1/switches", switchBody("off-agy", "account_off", 1, "agy-off", "paused"), 200)
	must(t, e.RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "agy-signed-out"))

	prober := &fakeUsageProber{windows: map[contract.Key][]contract.LimitWindow{
		"agy-varya": twoPoolWindows(plus(5*24*time.Hour), plus(4*time.Hour)),
		"agy-dima":  twoPoolWindows(plus(5*24*time.Hour), plus(4*time.Hour)),
	}}
	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: prober})

	must(t, e.ProbeUsage(t.Context()))
	want(t, len(prober.asked), 2)

	now = now.Add(59 * time.Minute)
	must(t, e.ProbeUsage(t.Context()))
	want(t, len(prober.asked), 2)

	now = now.Add(time.Minute)
	must(t, e.ProbeUsage(t.Context()))
	want(t, len(prober.asked), 4)
	want(t, observations(t, f, "agy-varya", "alpha", "weekly"), 2)
}

// AC-2: accounts switched off (account_off or cli_off), disabled, signed out, or on a CLI without a usage prober
// are never asked; switching an off account back on makes it eligible on the next tick.
func TestUsageProbeSkipsOffDisabledSignedOutAndUnprobedAccounts(t *testing.T) {
	f := usageProbeRouting(t, 60)
	now := instant(minute)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	post(t, w, "/v1/switches", switchBody("off-agy", "account_off", 1, "agy-off", "paused"), 200)
	must(t, e.RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "agy-signed-out"))

	prober := &fakeUsageProber{windows: map[contract.Key][]contract.LimitWindow{
		"agy-varya": twoPoolWindows(plus(5*24*time.Hour), plus(4*time.Hour)),
		"agy-dima":  twoPoolWindows(plus(5*24*time.Hour), plus(4*time.Hour)),
		"agy-off":   twoPoolWindows(plus(5*24*time.Hour), plus(4*time.Hour)),
	}}
	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: prober})

	// cli_off blocks every agy account.
	post(t, w, "/v1/switches", switchBody("cli-off-agy", "cli_off", 1, "agy", "maint"), 200)
	must(t, e.ProbeUsage(t.Context()))
	want(t, len(prober.asked), 0)

	// Clearing cli_off probes only enabled, on, signed-in agy accounts.
	post(t, w, "/v1/switches", switchBody("cli-on-agy", "cli_off", 0, "agy", "back"), 200)
	must(t, e.ProbeUsage(t.Context()))
	want(t, encoded(t, prober.asked), `["agy-varya","agy-dima"]`)

	// Switching agy-off back on probes it without re-probing already-tried accounts.
	post(t, w, "/v1/switches", switchBody("on-agy", "account_off", 0, "agy-off", "back"), 200)
	must(t, e.ProbeUsage(t.Context()))
	want(t, encoded(t, prober.asked), `["agy-varya","agy-dima","agy-off"]`)

	q := quotaOf(t, f, plus(2*time.Minute))
	for _, skipped := range []string{"agy-disabled", "agy-signed-out", "codex-a"} {
		want(t, encoded(t, quotaAccount(t, q, skipped)["pools"]), "[]")
	}
}

// AC-2: a failed usage probe is non-fatal, records no event or quota row, and still waits the full interval before
// trying the account again.
func TestUsageProbeFailureRecordsNothingAndWaitsFullInterval(t *testing.T) {
	f := usageProbeRouting(t, 60)
	now := instant(minute)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	post(t, f.writes(e), "/v1/switches", switchBody("off-agy", "account_off", 1, "agy-off", "paused"), 200)
	post(t, f.writes(e), "/v1/switches", switchBody("off-dima", "account_off", 1, "agy-dima", "paused"), 200)
	must(t, e.RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "agy-signed-out"))

	prober := &fakeUsageProber{
		windows: map[contract.Key][]contract.LimitWindow{
			"agy-varya": twoPoolWindows(plus(5*24*time.Hour), plus(4*time.Hour)),
		},
		errs: map[contract.Key]error{
			"agy-varya": &quota.Failure{Reason: "unreachable", Err: errors.New("agy not found")},
		},
	}
	e.SetUsageProbers(map[contract.CLI]quota.Prober{contract.CLIAgy: prober})

	must(t, e.ProbeUsage(t.Context()))
	want(t, encoded(t, prober.asked), `["agy-varya"]`)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='quota.probed'"), 0)
	want(t, encoded(t, quotaAccount(t, quotaOf(t, f, plus(2*time.Minute)), "agy-varya")["pools"]), "[]")

	// Still not retried at 59 min even once the error clears.
	delete(prober.errs, "agy-varya")
	now = now.Add(59 * time.Minute)
	must(t, e.ProbeUsage(t.Context()))
	want(t, len(prober.asked), 1)

	// At 60 min it tries again and records the windows.
	now = now.Add(time.Minute)
	must(t, e.ProbeUsage(t.Context()))
	want(t, len(prober.asked), 2)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='quota.probed'"), 1)
	want(t, names(t, quotaAccount(t, quotaOf(t, f, plus(62*time.Minute)), "agy-varya")["pools"], "pool"), `["alpha","beta"]`)
}

// AC-1: an agy 429 with a parsed reset duration (end + 4m44s) blocks the account's pool until that instant and reads
// unknown once it passes; a later success before the reset clears the block as today. Checked for agy-varya and agy-dima.
func TestAgyLimitResetsInBlocksUntilResetAndClearsOnSuccess(t *testing.T) {
	f := usageProbeRouting(t, 60)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	post(t, w, "/v1/switches", switchBody("off-agy-off", "account_off", 1, "agy-off", "paused"), 200)
	must(t, e.RaiseAlert(t.Context(), contract.AlertKindAccountSignedOut, "agy-signed-out"))

	j1 := admitted(t, f, e, submit(t, w, "agy-varya-limit"))
	_, _, route1 := admittedJob(t, f, j1.run)
	want(t, route1, "agy/agy-varya")

	end1 := stamp(time.Minute)
	reset1 := stamp(time.Minute + 4*time.Minute + 44*time.Second)
	now = instant(end1)
	endAt(t, f, e, j1, end1, object{"resets_at": reset1}, []object{
		{"pool": "gemini", "window": "limit", "status": "rejected", "resets_at": reset1},
	})

	// Before reset: blocked_until = end + 4m44s, source="turn", freshness="fresh".
	mid := stamp(3 * time.Minute)
	gem := quotaPool(t, quotaAccount(t, quotaOf(t, f, mid), "agy-varya"), "gemini")
	quotaInstant(t, "agy-varya blocked_until", gem["blocked_until"], reset1)
	lim := quotaWindow(t, gem, "limit")
	wantWindow(t, lim, any("rejected"), -1, reset1, end1, j1.run)
	want(t, lim["source"], any("turn"))
	want(t, lim["freshness"], any("fresh"))

	// After reset passes: block ends, freshness reads unknown.
	after := stamp(time.Minute + 4*time.Minute + 45*time.Second)
	gemAfter := quotaPool(t, quotaAccount(t, quotaOf(t, f, after), "agy-varya"), "gemini")
	want(t, gemAfter["blocked_until"], nil)
	want(t, quotaWindow(t, gemAfter, "limit")["freshness"], any("unknown"))

	// Attempt 2 of task 1 moved to agy-dima; fail it with 4m44s reset, then succeed on agy-dima before reset.
	run2, _, route2, _ := attempt(t, f, j1.task, 2)
	want(t, route2, "agy/agy-dima")
	cmd2, sess2, _ := admittedJob(t, f, run2)
	end2 := stamp(2 * time.Minute)
	reset2 := stamp(2*time.Minute + 4*time.Minute + 44*time.Second)
	now = instant(end2)
	endAt(t, f, e, job{task: j1.task, run: run2, cmd: cmd2, session: sess2}, end2, object{"resets_at": reset2}, []object{
		{"pool": "gemini", "window": "limit", "status": "rejected", "resets_at": reset2},
	})
	dimaMid := quotaPool(t, quotaAccount(t, quotaOf(t, f, stamp(3*time.Minute)), "agy-dima"), "gemini")
	quotaInstant(t, "agy-dima blocked_until", dimaMid["blocked_until"], reset2)

	// Switch agy-varya off so the next task routes to agy-dima, then succeed before reset2.
	post(t, w, "/v1/switches", switchBody("off-varya", "account_off", 1, "agy-varya", "test"), 200)
	j3 := admitted(t, f, e, submit(t, w, "agy-dima-ok"))
	_, _, route3 := admittedJob(t, f, j3.run)
	want(t, route3, "agy/agy-dima")
	succeedAt := stamp(4 * time.Minute)
	now = instant(succeedAt)
	_, err := e.ClaimCommandAttempt(t.Context(), string(j3.cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Submit(t.Context(), startedReport(t, f, j3.task, j3.run, j3.cmd, j3.session)))
	okEnd := limitEnd(t, j3.task, j3.run, j3.cmd, j3.session, gateTime)
	okEnd.Ts = contract.Timestamp(succeedAt)
	okEnd.Payload["invocations"].([]any)[0].(object)["ended_at"] = succeedAt
	okEnd.Payload["state"], okEnd.Payload["failure"] = "succeeded", nil
	okEnd.Payload["result"] = example[contract.EventRecord](t, "event.stage-run-ended-succeeded").Payload["result"]
	delete(okEnd.Payload, "limit_windows")
	must(t, e.Submit(t.Context(), okEnd))
	must(t, e.ReconcileCapacity(t.Context()))

	dimaCleared := quotaPool(t, quotaAccount(t, quotaOf(t, f, stamp(5*time.Minute)), "agy-dima"), "gemini")
	want(t, dimaCleared["blocked_until"], nil)
	want(t, quotaWindow(t, dimaCleared, "limit")["freshness"], any("unknown"))
}
