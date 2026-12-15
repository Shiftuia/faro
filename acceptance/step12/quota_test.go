package step12_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// Task 1536 (quota Q1): an account has pools, a pool has windows, a window has observations. An observation is
// what an ended run's CLI reported (limit_windows, or a limit failure's reset); faro never polls a CLI. The writer
// keeps every observation in quota_observations and the newest per (account_id, pool, window_name) in
// quota_windows, both written in the run's stage_run.ended transaction; GET /v1/quota reads them.

const schemaQuota = "faro/api-read.v1#/$defs/quota"

// job is one admitted run of a task and the start command that carries it.
type job struct {
	task, run, cmd contract.UUID
	session        string
}

// admitted schedules, then returns the starting run of task with its start command and session.
func admitted(t *testing.T, f *fixture, e *engine.Engine, task contract.UUID) job {
	t.Helper()
	must(t, e.Schedule(t.Context()))
	run, cmd, session := claimedJob(t, f, task)
	return job{task: task, run: run, cmd: cmd, session: session}
}

// endAt starts j's run and ends it at ts: failed, with the fixture's limit failure (reset at gateTime) changed by
// failure, reporting windows as its limit_windows (nil reports none); then the engine looks.
func endAt(t *testing.T, f *fixture, e *engine.Engine, j job, ts string, failure object, windows []object) {
	t.Helper()
	_, err := e.ClaimCommandAttempt(t.Context(), string(j.cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Submit(t.Context(), startedReport(t, f, j.task, j.run, j.cmd, j.session)))
	end := limitEnd(t, j.task, j.run, j.cmd, j.session, gateTime)
	end.Ts = contract.Timestamp(ts)
	end.Payload["invocations"].([]any)[0].(object)["ended_at"] = ts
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

// transient is a failure that is no limit and names no reset.
var transient = object{"class": "transient", "resets_at": nil, "http_status": nil, "error_code": nil}

// quotaOf reads GET /v1/quota at now.
func quotaOf(t *testing.T, f *fixture, now string) object {
	t.Helper()
	return read(t, f.reads(at(now)), "/v1/quota", schemaQuota)
}

func quotaAccount(t *testing.T, q object, account string) object {
	t.Helper()
	return find(t, q["accounts"], "account_id", account)
}

func quotaPool(t *testing.T, account object, pool string) object {
	t.Helper()
	return find(t, account["pools"], "pool", pool)
}

func quotaWindow(t *testing.T, pool object, window string) object {
	t.Helper()
	return find(t, pool["windows"], "window", window)
}

// names lists the key member of each item, in order.
func names(t *testing.T, items any, key string) string {
	t.Helper()
	var out []string
	for _, it := range list(t, items) {
		out = append(out, it.(object)[key].(string))
	}
	return encoded(t, out)
}

// quotaInstant compares a timestamp read back with an expected one as instants; "" expects null.
func quotaInstant(t *testing.T, what string, got any, expected string) {
	t.Helper()
	if expected == "" {
		if got != nil {
			t.Errorf("%s = %v, want null", what, got)
		}
		return
	}
	s, ok := got.(string)
	if !ok {
		t.Errorf("%s = %v, want %s", what, got, expected)
		return
	}
	g, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || !g.Equal(instant(expected)) {
		t.Errorf("%s = %s, want the instant %s", what, s, expected)
	}
}

// percent compares used_pct; a negative expected value means null (unknown, never 0).
func percent(t *testing.T, what string, got any, expected float64) {
	t.Helper()
	if expected < 0 {
		if got != nil {
			t.Errorf("%s used_pct = %v, want null", what, got)
		}
		return
	}
	n, ok := got.(json.Number)
	if !ok {
		t.Errorf("%s used_pct = %v, want %v", what, got, expected)
		return
	}
	v, err := strconv.ParseFloat(string(n), 64)
	if err != nil || v != expected {
		t.Errorf("%s used_pct = %s, want %v", what, n, expected)
	}
}

// wantWindow checks one window's current state.
func wantWindow(t *testing.T, w object, status any, used float64, resets, observed string, run contract.UUID) {
	t.Helper()
	name := w["window"].(string)
	if w["status"] != status {
		t.Errorf("%s status = %v, want %v", name, w["status"], status)
	}
	percent(t, name, w["used_pct"], used)
	quotaInstant(t, name+" resets_at", w["resets_at"], resets)
	quotaInstant(t, name+" observed_at", w["observed_at"], observed)
	if w["stage_run_id"] != any(string(run)) {
		t.Errorf("%s stage_run_id = %v, want %s", name, w["stage_run_id"], run)
	}
}

// observations counts the stored history of one account's window in one pool.
func observations(t *testing.T, f *fixture, account, pool, window string) int {
	t.Helper()
	return scalar[int](t, f.peer, "SELECT count(*) FROM quota_observations WHERE account_id=? AND pool=? AND window_name=?",
		account, pool, window)
}

// Task 1536: the windows a run's CLI reported become its account's quota in the run's end: every configured account
// in config order, an account never observed with no pools, each window under the pool it names (`default` when it
// names none) with its status, share used (null when unreported, never 0), reset, the run's end as observed_at and
// the run; a pool is blocked until its rejected window resets. A limit whose run reported a rejected window adds no
// window of its own. Each window keeps its observation history.
func TestQuotaFoldsEndedRunWindowsByPool(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	j := admitted(t, f, e, submit(t, f.writes(e), "quota-fold"))
	now = instant(minute)
	endAt(t, f, e, j, minute, nil, []object{
		{"window": "seven_day", "status": "allowed", "resets_at": nil, "used_pct": 41.5},
		{"window": "five_hour", "status": "rejected", "resets_at": gateTime, "used_pct": 100.4},
		{"pool": "spark", "window": "five_hour", "status": "allowed_warning", "resets_at": gateTime},
	})

	q := quotaOf(t, f, minute)
	quotaInstant(t, "computed_at", q["computed_at"], minute)
	want(t, names(t, q["accounts"], "account_id"), `["primary-account","codex-a","codex-off","codex-b"]`)
	for _, id := range []string{"primary-account", "codex-off", "codex-b"} {
		a := quotaAccount(t, q, id)
		want(t, encoded(t, a["pools"]), "[]")
		want(t, a["state"], any("ok"))
		want(t, a["signed_out_since"], nil)
	}
	a := quotaAccount(t, q, "codex-a")
	want(t, a["cli"], any("codex"))
	want(t, names(t, a["pools"], "pool"), `["default","spark"]`)

	def := quotaPool(t, a, "default")
	quotaInstant(t, "default blocked_until", def["blocked_until"], gateTime)
	want(t, names(t, def["windows"], "window"), `["five_hour","seven_day"]`)
	wantWindow(t, quotaWindow(t, def, "five_hour"), any("rejected"), 100.4, gateTime, minute, j.run)
	wantWindow(t, quotaWindow(t, def, "seven_day"), any("allowed"), 41.5, "", minute, j.run)

	spark := quotaPool(t, a, "spark")
	want(t, spark["blocked_until"], nil)
	want(t, names(t, spark["windows"], "window"), `["five_hour"]`)
	wantWindow(t, quotaWindow(t, spark, "five_hour"), any("allowed_warning"), -1, gateTime, minute, j.run)

	want(t, observations(t, f, "codex-a", "default", "five_hour"), 1)
	want(t, observations(t, f, "codex-a", "default", "seven_day"), 1)
	want(t, observations(t, f, "codex-a", "spark", "five_hour"), 1)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM quota_observations WHERE window_name='limit'"), 0)
}

// Task 1536: a limit failure whose run reported no rejected window is itself a rejected observation of the window
// `limit` in the default pool, with the failure's reset (null when it named none, so the pool has no blocked_until),
// recorded in the same end.
func TestLimitFailureIsARejectedQuotaObservation(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	task := submit(t, f.writes(e), "quota-limit")
	first := admitted(t, f, e, task)
	now = instant(minute)
	endAt(t, f, e, first, minute, nil, nil)

	run2, _, route2, _ := attempt(t, f, task, 2)
	want(t, route2, "codex/codex-b")
	cmd2, session2, _ := admittedJob(t, f, run2)
	endAt(t, f, e, job{task: task, run: run2, cmd: cmd2, session: session2}, minute, object{"resets_at": nil}, nil)

	q := quotaOf(t, f, minute)
	a := quotaPool(t, quotaAccount(t, q, "codex-a"), "default")
	quotaInstant(t, "codex-a blocked_until", a["blocked_until"], gateTime)
	want(t, names(t, a["windows"], "window"), `["limit"]`)
	wantWindow(t, quotaWindow(t, a, "limit"), any("rejected"), -1, gateTime, minute, first.run)

	b := quotaPool(t, quotaAccount(t, q, "codex-b"), "default")
	want(t, b["blocked_until"], nil)
	wantWindow(t, quotaWindow(t, b, "limit"), any("rejected"), -1, "", minute, run2)
	want(t, observations(t, f, "codex-a", "default", "limit"), 1)
	want(t, observations(t, f, "codex-b", "default", "limit"), 1)
}

// Task 1536: runs may end out of order (a restarted daemon imports an older end later). A window's current state is
// its newest observation by observed_at, never the last one written; the older one still joins the history, and a
// window only it reported is current.
func TestQuotaKeepsTheNewestObservation(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	w := f.writes(e)
	olderTask, newerTask := submit(t, w, "quota-older"), submit(t, w, "quota-newer")
	older, newer := admitted(t, f, e, olderTask), admitted(t, f, e, newerTask)
	_, _, route := admittedJob(t, f, newer.run)
	want(t, route, "codex/codex-a")
	early, late := "2026-11-26T00:05:00.000000000Z", "2026-11-26T00:10:00.000000000Z"
	now = instant(late)

	endAt(t, f, e, newer, late, transient, []object{{"window": "five_hour", "status": "allowed", "resets_at": gateTime, "used_pct": 50.5}})
	endAt(t, f, e, older, early, transient, []object{
		{"window": "five_hour", "status": "rejected", "resets_at": gateTime, "used_pct": 100.2},
		{"window": "seven_day", "status": "allowed", "resets_at": nil},
	})

	def := quotaPool(t, quotaAccount(t, quotaOf(t, f, late), "codex-a"), "default")
	wantWindow(t, quotaWindow(t, def, "five_hour"), any("allowed"), 50.5, gateTime, late, newer.run)
	wantWindow(t, quotaWindow(t, def, "seven_day"), any("allowed"), -1, "", early, older.run)
	want(t, def["blocked_until"], nil)
	want(t, observations(t, f, "codex-a", "default", "five_hour"), 2)
	want(t, observations(t, f, "codex-a", "default", "seven_day"), 1)
}

// Task 1536: each window says how old its state is at the read clock and whether it can be trusted: unknown when its
// status is unknown or its reset has passed (the window started over since), else fresh up to 3600 s old and stale
// after; a pool's blocked_until is the latest future reset among its rejected windows.
func TestQuotaAgeFreshnessAndBlockedUntil(t *testing.T) {
	f := codexRouting(t)
	now := instant(epoch)
	e := f.brokerEngine(func() time.Time { return now }, brokertest.NewFake("held"))
	j := admitted(t, f, e, submit(t, f.writes(e), "quota-fresh"))
	now = instant(minute)
	weekReset := "2026-11-26T05:00:00.000000000Z"
	endAt(t, f, e, j, minute, nil, []object{
		{"window": "five_hour", "status": "rejected", "resets_at": gateTime},
		{"window": "seven_day", "status": "rejected", "resets_at": weekReset},
		{"pool": "spark", "window": "daily", "status": nil, "resets_at": nil},
	})

	for _, c := range []struct {
		read                        string
		age                         int
		fiveHour, sevenDay, blocked string
	}{
		{"2026-11-26T00:00:30.000000000Z", 0, "fresh", "fresh", weekReset}, // a read clock behind the end: age 0
		{"2026-11-26T00:21:00.000000000Z", 1200, "fresh", "fresh", weekReset},
		{"2026-11-26T01:01:00.000000000Z", 3600, "unknown", "fresh", weekReset},
		{"2026-11-26T01:01:01.000000000Z", 3601, "unknown", "stale", weekReset},
		{weekReset, 17940, "unknown", "unknown", ""},
	} {
		t.Run(c.read, func(t *testing.T) {
			a := quotaAccount(t, quotaOf(t, f, c.read), "codex-a")
			def, spark := quotaPool(t, a, "default"), quotaPool(t, a, "spark")
			quotaInstant(t, "blocked_until", def["blocked_until"], c.blocked)
			want(t, spark["blocked_until"], nil)
			for _, w := range []struct {
				w         object
				freshness string
			}{
				{quotaWindow(t, def, "five_hour"), c.fiveHour},
				{quotaWindow(t, def, "seven_day"), c.sevenDay},
				{quotaWindow(t, spark, "daily"), "unknown"},
			} {
				if got := w.w["freshness"]; got != any(w.freshness) {
					t.Errorf("%s freshness = %v, want %s", w.w["window"], got, w.freshness)
				}
				if got := integer(t, w.w["age_s"]); got != c.age {
					t.Errorf("%s age_s = %d, want %d", w.w["window"], got, c.age)
				}
			}
		})
	}
}

// Task 1536: GET /v1/quota takes no query parameter: any is 422 schema_invalid (read auth is TestReadAuthAndSchemas').
func TestQuotaReadRefusesQueryParameters(t *testing.T) {
	f := setup(t)
	h := f.reads(at(minute))
	for _, q := range []string{"?account=primary-account", "?pool=default", "?since=1"} {
		refuse(t, h, "/v1/quota"+q, "Bearer "+token, http.StatusUnprocessableEntity, "schema_invalid")
	}
}

// seedQuota stores what the ended run n of account reported as that account's current windows, observed at epoch,
// as the writer folds a stage_run.ended: one quota_windows row per window, under `default` when it names no pool.
func seedQuota(t *testing.T, f *fixture, account string, n int, windows []object) {
	t.Helper()
	for _, w := range windows {
		pool, ok := w["pool"]
		if !ok {
			pool = "default"
		}
		write(t, f.db, `INSERT INTO quota_windows(account_id,pool,window_name,status,used_pct,resets_at,observed_at,source,stage_run_id)
 VALUES(?,?,?,?,?,?,?,'turn',?)`, account, pool, w["window"], w["status"], w["used_pct"], w["resets_at"], epoch, id(n))
	}
}
