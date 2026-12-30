package step12_test

// Task 65576: each timeline row in GET /v1/tasks/{id} carries the run's recorded route (null for runs without an
// agent or before route resolution), model_reported when the CLI reported a model differing from route.model, and
// limit (non-default pool and reset instant when known for a limit failure, else null). The task page shows a
// sortable runner column after verdict and appends known account, non-default pool and short local reset time to a
// limit failure's detail from that single task read, omitting unknown parts.

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/ui"
)

// poolReset is a limit reset five days after epoch, so it falls on a different local day in every timezone.
const poolReset = "2026-12-01T19:12:00Z"

// timelineRunnerRig drives real engine runs across two agy accounts and one subscription account.
type timelineRunnerRig struct {
	f   *fixture
	e   *engine.Engine
	now time.Time
}

func newTimelineRunnerRig(t *testing.T, accounts []contract.Account, candidates []contract.Candidate) *timelineRunnerRig {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	cfg.Routing.Accounts = accounts
	cfg.Routing.Table = []contract.ConfigRoutingTableElem{{
		WorkType: "*", Stage: "*", Tier: "*", Candidates: candidates,
	}}
	f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
	r := &timelineRunnerRig{f: f, now: instant(epoch)}
	r.e = f.brokerEngine(func() time.Time { return r.now }, brokertest.NewFake("held"))
	return r
}

func timelineAccount(id string, cli contract.CLI) contract.Account {
	return contract.Account{
		ID: contract.Key(id), CLI: cli, Enabled: true, MaxConcurrent: 2,
		TokenFile: contract.AbsPath("/home/fixture/.config/faro/" + id),
	}
}

// multiAccountTimelineRig mirrors the failover path in AC-1: agy-dima and agy-varya on gemini-3.1-pro-high at none,
// falling back to subscription account dima on sonnet high.
func multiAccountTimelineRig(t *testing.T) *timelineRunnerRig {
	t.Helper()
	return newTimelineRunnerRig(t,
		[]contract.Account{
			timelineAccount("agy-dima", contract.CLIAgy),
			timelineAccount("agy-varya", contract.CLIAgy),
			timelineAccount("dima", contract.CLISubscription),
		},
		[]contract.Candidate{
			{CLI: contract.CLIAgy, Model: "gemini-3.1-pro-high", Effort: contract.EffortNone},
			{CLI: contract.CLISubscription, Model: "sonnet", Effort: contract.EffortHigh},
		},
	)
}

// subscriptionTimelineRig has one subscription account (dima on sonnet high) with no default reset window.
func subscriptionTimelineRig(t *testing.T) *timelineRunnerRig {
	t.Helper()
	return newTimelineRunnerRig(t,
		[]contract.Account{timelineAccount("dima", contract.CLISubscription)},
		[]contract.Candidate{{CLI: contract.CLISubscription, Model: "sonnet", Effort: contract.EffortHigh}},
	)
}

// endTimelineRun starts j and reports its end at ts with the given state, optional model_reported, failure edits
// and limit_windows; then reconciles capacity and schedules the next step.
func (r *timelineRunnerRig) endRun(
	t *testing.T, j job, ts, state string, reportedModel any, failure object, windows []object,
) {
	t.Helper()
	r.now = instant(ts)
	_, err := r.e.ClaimCommandAttempt(t.Context(), string(j.cmd), 0, epoch)
	must(t, err)
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Submit(t.Context(), startedReport(t, r.f, j.task, j.run, j.cmd, j.session)))
	end := limitEnd(t, j.task, j.run, j.cmd, j.session, gateTime)
	end.Ts = contract.Timestamp(ts)
	inv := end.Payload["invocations"].([]any)[0].(object)
	inv["ended_at"] = ts
	inv["model_reported"] = reportedModel
	delete(end.Payload, "limit_windows")
	if windows != nil {
		end.Payload["limit_windows"] = windows
	}
	if state == "succeeded" {
		end.Payload["state"], end.Payload["failure"] = "succeeded", nil
		end.Payload["result"] = example[contract.EventRecord](t, "event.stage-run-ended-succeeded").Payload["result"]
	} else {
		for k, v := range failure {
			end.Payload["failure"].(object)[k] = v
		}
	}
	must(t, r.e.Submit(t.Context(), end))
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Schedule(t.Context()))
}

// driveFailoverTask runs one research task through: attempt 1 agy-dima limit on pool gemini with reset and matching
// reported model; attempt 2 agy-varya limit on pool gemini with unknown reset; attempt 3 dima subscription success
// reporting a dated model id; then schedules the agent-less deliver stage.
func driveFailoverTask(t *testing.T, r *timelineRunnerRig) contract.UUID {
	t.Helper()
	task := submit(t, r.f.writes(r.e), "timeline-failover")
	must(t, r.e.Schedule(t.Context()))

	run1, cmd1, sess1 := claimedJob(t, r.f, task)
	r.endRun(t, job{task: task, run: run1, cmd: cmd1, session: sess1}, plus(time.Minute), "failed", "gemini-3.1-pro-high",
		object{"resets_at": poolReset},
		[]object{{"pool": "gemini", "window": "limit", "status": "rejected", "resets_at": poolReset}})

	run2, _, _, _ := attempt(t, r.f, task, 2)
	cmd2, sess2, _ := admittedJob(t, r.f, run2)
	r.endRun(t, job{task: task, run: run2, cmd: cmd2, session: sess2}, plus(2*time.Minute), "failed", nil,
		object{"resets_at": nil},
		[]object{{"pool": "gemini", "window": "limit", "status": "rejected", "resets_at": nil}})

	run3, _, _, _ := attempt(t, r.f, task, 3)
	cmd3, sess3, _ := admittedJob(t, r.f, run3)
	r.endRun(t, job{task: task, run: run3, cmd: cmd3, session: sess3}, plus(3*time.Minute), "succeeded",
		"claude-sonnet-4-5-20250929", nil, nil)
	return task
}

// wantTimelineRoute checks the recorded route fields on one timeline row.
func wantTimelineRoute(t *testing.T, row object, account, cli, model, effort string) {
	t.Helper()
	route, ok := row["route"].(object)
	if !ok {
		t.Fatalf("row %v attempt %v route = %v, want route object", row["stage"], row["attempt"], row["route"])
	}
	want(t, route["account_id"], any(account))
	want(t, route["cli"], any(cli))
	want(t, route["model"], any(model))
	want(t, route["effort"], any(effort))
}

// wantTimelineLimit checks the limit object on one timeline row (pool "" expects null; resets "" expects null).
func wantTimelineLimit(t *testing.T, row object, pool, resets string) {
	t.Helper()
	lim, ok := row["limit"].(object)
	if !ok {
		t.Fatalf("row %v attempt %v limit = %v, want limit object", row["stage"], row["attempt"], row["limit"])
	}
	if pool == "" {
		want(t, lim["pool"], nil)
	} else {
		want(t, lim["pool"], any(pool))
	}
	if resets == "" {
		want(t, lim["resets_at"], nil)
	} else {
		got, ok := lim["resets_at"].(string)
		if !ok || !instant(got).Equal(instant(resets)) {
			t.Fatalf("limit.resets_at = %v, want %s", lim["resets_at"], resets)
		}
	}
}

// singleAccountRun submits one research task on a fresh single-account subscription rig and ends its first attempt
// with failure and windows, returning the fixture and task id.
func singleAccountRun(t *testing.T, key string, failure object, windows []object) (*fixture, contract.UUID) {
	t.Helper()
	sub := subscriptionTimelineRig(t)
	task := submit(t, sub.f.writes(sub.e), key)
	must(t, sub.e.Schedule(t.Context()))
	runID, cmd, sess := claimedJob(t, sub.f, task)
	sub.endRun(t, job{task: task, run: runID, cmd: cmd, session: sess}, plus(time.Minute), "failed", nil, failure, windows)
	return sub.f, task
}

// failoverLimitRun submits one research task on a two-account subscription rig and ends its first attempt as a
// limit failure with unknown reset and no windows; the remaining account keeps the failure class as limit.
func failoverLimitRun(t *testing.T, key string) (*fixture, contract.UUID) {
	t.Helper()
	rig := newTimelineRunnerRig(t,
		[]contract.Account{
			timelineAccount("dima", contract.CLISubscription),
			timelineAccount("dima-backup", contract.CLISubscription),
		},
		[]contract.Candidate{{CLI: contract.CLISubscription, Model: "sonnet", Effort: contract.EffortHigh}},
	)
	task := submit(t, rig.f.writes(rig.e), key)
	must(t, rig.e.Schedule(t.Context()))
	runID, cmd, sess := claimedJob(t, rig.f, task)
	rig.endRun(t, job{task: task, run: runID, cmd: cmd, session: sess}, plus(time.Minute), "failed", nil,
		object{"resets_at": nil}, nil)
	return rig.f, task
}

// TestTaskTimelineCarriesRouteReportedModelAndLimit pins AC-1, AC-2 and AC-4 on GET /v1/tasks/{id}:
// each timeline row carries its recorded route (null for agent-less or unadmitted runs), model_reported only when
// it differs from route.model, and limit (non-default pool and reset when known) only for limit failures.
func TestTaskTimelineCarriesRouteReportedModelAndLimit(t *testing.T) {
	r := multiAccountTimelineRig(t)
	task := driveFailoverTask(t, r)
	rows := list(t, detailOf(t, r.f, plus(10*time.Minute), task)["timeline"])
	want(t, len(rows), 4)

	row0 := rows[0].(object)
	wantTimelineRoute(t, row0, "agy-dima", "agy", "gemini-3.1-pro-high", "none")
	want(t, row0["model_reported"], nil)
	wantTimelineLimit(t, row0, "gemini", poolReset)

	row1 := rows[1].(object)
	wantTimelineRoute(t, row1, "agy-varya", "agy", "gemini-3.1-pro-high", "none")
	want(t, row1["model_reported"], nil)
	wantTimelineLimit(t, row1, "gemini", "")

	row2 := rows[2].(object)
	wantTimelineRoute(t, row2, "dima", "subscription", "sonnet", "high")
	want(t, row2["model_reported"], any("claude-sonnet-4-5-20250929"))
	want(t, row2["limit"], nil)

	row3 := rows[3].(object)
	want(t, row3["stage"], any("deliver"))
	want(t, row3["route"], nil)
	want(t, row3["model_reported"], nil)
	want(t, row3["limit"], nil)

	t.Run("default pool and unknown limit parts", func(t *testing.T) {
		now := plus(10 * time.Minute)
		// Single-pool account: rejected five_hour reset is kept, allowed seven_day is ignored, default pool is null.
		fA, tA := singleAccountRun(t, "limit-default-pool", object{"resets_at": poolReset}, []object{
			{"window": "five_hour", "status": "rejected", "resets_at": poolReset},
			{"window": "seven_day", "status": "allowed", "resets_at": "2026-12-08T00:00:00Z"},
		})
		tlA := list(t, detailOf(t, fA, now, tA)["timeline"])
		wantTimelineRoute(t, tlA[0].(object), "dima", "subscription", "sonnet", "high")
		wantTimelineLimit(t, tlA[0].(object), "", poolReset)
		// The waiting retry has not been admitted, so its route is still null.
		want(t, tlA[1].(object)["route"], nil)
		want(t, tlA[1].(object)["limit"], nil)

		// Neither pool nor reset recorded on a failover limit: failure_class stays limit and limit is null.
		fB, tB := failoverLimitRun(t, "limit-unknown")
		tlB := list(t, detailOf(t, fB, now, tB)["timeline"])
		want(t, tlB[0].(object)["failure_class"], any("limit"))
		wantTimelineRoute(t, tlB[0].(object), "dima", "subscription", "sonnet", "high")
		want(t, tlB[0].(object)["limit"], nil)

		// Non-limit failure with allowed_warning windows still reports limit: null.
		fC, tC := singleAccountRun(t, "transient-with-window", transient, []object{
			{"window": "five_hour", "status": "allowed_warning", "resets_at": poolReset},
		})
		want(t, list(t, detailOf(t, fC, now, tC)["timeline"])[0].(object)["limit"], nil)
	})
}

// wantUntilShortTime checks that text names "until" followed by the short local time of ts (hour:minute, day and
// month name when on a different local day than now), without leaking raw RFC 3339.
func wantUntilShortTime(t *testing.T, text, ts string, now time.Time) {
	t.Helper()
	_, after, ok := strings.Cut(text, "until ")
	if !ok {
		t.Fatalf("limit detail %q lacks \"until \"", text)
	}
	local, today := instant(ts).In(time.Local), now.In(time.Local)
	shows(t, after, local.Format("15:04"))
	hides(t, after, ts, "T", ".000")
	if local.Year() != today.Year() || local.YearDay() != today.YearDay() {
		shows(t, after, strconv.Itoa(local.Day()), local.Format("Jan"))
	}
}

// TestUITaskHistoryShowsRunnerColumnAndLimitDetail pins AC-1, AC-3 and AC-4 on /ui/tasks/{id} and its fragment:
// one sortable text runner column after verdict (<account> · <model> · <effort>, "—" with empty data-v when null),
// limit details naming known account, non-default pool and reset while omitting unknown parts, all from one read.
func TestUITaskHistoryShowsRunnerColumnAndLimitDetail(t *testing.T) {
	r := multiAccountTimelineRig(t)
	task := driveFailoverTask(t, r)
	now := plus(10 * time.Minute)
	log := &readLog{next: r.f.reads(at(now))}
	h := ui.New(log)
	path := "/ui/tasks/" + string(task)
	body := page(t, h, path, http.StatusOK)
	want(t, encoded(t, log.take()), encoded(t, []string{"/v1/tasks/" + string(task)}))
	want(t, strings.TrimSpace(page(t, h, path+"/live", http.StatusOK)), byID(t, body, "live"))

	s := tableOf(t, body, "history-table")
	want(t, encoded(t, s.keys), encoded(t, []string{"stage", "attempt", "verdict", "runner", "started", "duration", "cost"}))
	runnerCol := s.column(t, "runner")
	want(t, s.types[runnerCol], "text")
	want(t, s.heads[runnerCol].attrs["tabindex"], "0")
	want(t, len(s.rows), 4)

	want(t, visible(s.cells[0][runnerCol]), "agy-dima · gemini-3.1-pro-high · none")
	if s.rows[0][runnerCol].attrs["data-v"] == "" {
		t.Error("row 0 runner cell sorts as empty, want non-empty sort value")
	}
	want(t, visible(s.cells[1][runnerCol]), "agy-varya · gemini-3.1-pro-high · none")
	shows(t, visible(s.cells[2][runnerCol]), "dima", "sonnet", "high")
	if s.rows[2][runnerCol].attrs["data-v"] == "" {
		t.Error("row 2 runner cell sorts as empty, want non-empty sort value")
	}
	want(t, visible(s.cells[3][runnerCol]), "—")
	want(t, s.rows[3][runnerCol].attrs["data-v"], "")
	dashesSortEmpty(t, body, "history-table")

	rows := historyRows(t, body)
	v0 := visible(verdictOf(t, rows[0]))
	before(t, v0, "retried", "limit", "agy-dima", "gemini", "until")
	wantUntilShortTime(t, v0, poolReset, instant(now))
	v1 := visible(verdictOf(t, rows[1]))
	before(t, v1, "retried", "limit", "agy-varya", "gemini")
	hides(t, v1, "until")
	want(t, visible(verdictOf(t, rows[2])), "done")

	t.Run("default pool, unknown reset and non-limit", func(t *testing.T) {
		fA, tA := singleAccountRun(t, "ui-limit-default", object{"resets_at": poolReset}, []object{
			{"window": "five_hour", "status": "rejected", "resets_at": poolReset},
			{"window": "seven_day", "status": "allowed", "resets_at": "2026-12-08T00:00:00Z"},
		})
		bodyA := page(t, fA.screen(at(now)), "/ui/tasks/"+string(tA), http.StatusOK)
		vA := visible(verdictOf(t, historyRows(t, bodyA)[0]))
		before(t, vA, "limit", "dima", "until")
		wantUntilShortTime(t, vA, poolReset, instant(now))
		hides(t, vA, "default", "five_hour", "seven_day")
		sA := tableOf(t, bodyA, "history-table")
		want(t, visible(sA.cells[1][sA.column(t, "runner")]), "—")
		dashesSortEmpty(t, bodyA, "history-table")

		fB, tB := failoverLimitRun(t, "ui-limit-unknown")
		vB := visible(verdictOf(t, historyRows(t, page(t, fB.screen(at(now)), "/ui/tasks/"+string(tB), http.StatusOK))[0]))
		before(t, vB, "retried", "limit", "dima")
		hides(t, vB, "default", "until")

		fC, tC := singleAccountRun(t, "ui-transient", transient, []object{
			{"window": "five_hour", "status": "allowed_warning", "resets_at": poolReset},
		})
		vC := visible(verdictOf(t, historyRows(t, page(t, fC.screen(at(now)), "/ui/tasks/"+string(tC), http.StatusOK))[0]))
		shows(t, vC, "transient")
		hides(t, vC, "until", "default", "five_hour")
	})
}
