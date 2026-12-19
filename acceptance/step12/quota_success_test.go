package step12_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// Task 23752 (AC-1): a run that ends succeeded is its account's success observation: GET /v1/quota names each
// account's last successful turn (last_success_at, the newest succeeded end whatever order the ends arrive in),
// and a success reports no usage, so it adds no window or share. Whatever is newest decides: a rejected window
// observed before the account's last success is no longer current (freshness unknown, no blocked_until), and a
// rejection observed after it stays current. The UI header reads such an account as working with the age of its
// last success, never no data or a reached limit.

// successRig drives runs of the codex routing fixture on an engine whose clock reads now.
type successRig struct {
	f   *fixture
	e   *engine.Engine
	now time.Time
}

func newSuccessRig(t *testing.T) *successRig {
	t.Helper()
	r := &successRig{f: codexRouting(t), now: instant(epoch)}
	r.e = r.f.brokerEngine(func() time.Time { return r.now }, brokertest.NewFake("held"))
	return r
}

// admit submits a task and returns its first run, failing unless it was routed to account.
func (r *successRig) admit(t *testing.T, key, account string) job {
	t.Helper()
	j := admitted(t, r.f, r.e, submit(t, r.f.writes(r.e), key))
	if _, _, route := admittedJob(t, r.f, j.run); route != "codex/"+account {
		t.Fatalf("task %s routed to %s, want codex/%s", key, route, account)
	}
	return j
}

// succeed starts j's run and ends it succeeded at ts, reporting no window (as an agy turn reports none).
func (r *successRig) succeed(t *testing.T, j job, ts string) {
	t.Helper()
	r.now = instant(ts)
	_, err := r.e.ClaimCommandAttempt(t.Context(), string(j.cmd), 0, epoch)
	must(t, err)
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Submit(t.Context(), startedReport(t, r.f, j.task, j.run, j.cmd, j.session)))
	end := limitEnd(t, j.task, j.run, j.cmd, j.session, gateTime)
	end.Ts = contract.Timestamp(ts)
	end.Payload["invocations"].([]any)[0].(object)["ended_at"] = ts
	end.Payload["state"], end.Payload["failure"] = "succeeded", nil
	end.Payload["result"] = example[contract.EventRecord](t, "event.stage-run-ended-succeeded").Payload["result"]
	delete(end.Payload, "limit_windows")
	must(t, r.e.Submit(t.Context(), end))
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Schedule(t.Context()))
}

// limit ends j's run failed limit at ts, its reset resets ("" names none) and no window reported.
func (r *successRig) limit(t *testing.T, j job, ts, resets string) {
	t.Helper()
	r.now = instant(ts)
	var reset any
	if resets != "" {
		reset = resets
	}
	endAt(t, r.f, r.e, j, ts, object{"resets_at": reset}, nil)
}

// workedAfterRejection is the owner's 2026-12-14 screen: codex-a hits a limit naming no reset a minute in, its task
// moves on to codex-b, which succeeds ten minutes in reporting no usage; a later task succeeds on codex-a two hours
// in. It returns the rig and the first (limited) run.
func workedAfterRejection(t *testing.T) (*successRig, contract.UUID) {
	t.Helper()
	r := newSuccessRig(t)
	first := r.admit(t, "success-a", "codex-a")
	r.limit(t, first, minute, "")
	run2, _, route2, _ := attempt(t, r.f, first.task, 2)
	want(t, route2, "codex/codex-b")
	cmd2, session2, _ := admittedJob(t, r.f, run2)
	r.succeed(t, job{task: first.task, run: run2, cmd: cmd2, session: session2}, stamp(10*time.Minute))
	r.succeed(t, r.admit(t, "success-b", "codex-a"), stamp(2*time.Hour))
	return r, first.run
}

// AC-1: each account names its last successful turn, null for one with none; a success adds no window, and the
// rejection codex-a reported before it is not current: unknown, blocking nothing, kept as it was observed.
func TestQuotaNamesEachAccountsLastSuccessfulTurn(t *testing.T) {
	r, limited := workedAfterRejection(t)
	q := quotaOf(t, r.f, stamp(2*time.Hour+10*time.Minute))
	for id, last := range map[string]string{
		"codex-a": stamp(2 * time.Hour), "codex-b": stamp(10 * time.Minute), "primary-account": "", "codex-off": "",
	} {
		a := quotaAccount(t, q, id)
		quotaInstant(t, id+" last_success_at", a["last_success_at"], last)
		want(t, a["state"], any("ok"))
	}
	want(t, encoded(t, quotaAccount(t, q, "codex-b")["pools"]), "[]")

	a := quotaAccount(t, q, "codex-a")
	want(t, names(t, a["pools"], "pool"), `["default"]`)
	def := quotaPool(t, a, "default")
	want(t, def["blocked_until"], nil)
	want(t, names(t, def["windows"], "window"), `["limit"]`)
	w := quotaWindow(t, def, "limit")
	wantWindow(t, w, any("rejected"), -1, "", minute, limited)
	want(t, w["freshness"], any("unknown"))
}

// AC-1: whatever is newest decides, in whatever order the ends arrive. A rejection observed after the account's
// last success stays current and blocks its pool until its reset, even when an older success is imported after
// it; the next success after it supersedes it, reset or not.
func TestQuotaRejectionAfterTheLastSuccessStaysCurrent(t *testing.T) {
	r, _ := workedAfterRejection(t)
	older, newer := r.admit(t, "success-c", "codex-a"), r.admit(t, "success-d", "codex-a")
	reset := stamp(6 * time.Hour)
	r.limit(t, newer, stamp(3*time.Hour), reset)
	r.succeed(t, older, stamp(2*time.Hour+30*time.Minute))

	a := quotaAccount(t, quotaOf(t, r.f, stamp(3*time.Hour+5*time.Minute)), "codex-a")
	quotaInstant(t, "last_success_at", a["last_success_at"], stamp(2*time.Hour+30*time.Minute))
	def := quotaPool(t, a, "default")
	quotaInstant(t, "blocked_until", def["blocked_until"], reset)
	w := quotaWindow(t, def, "limit")
	wantWindow(t, w, any("rejected"), -1, reset, stamp(3*time.Hour), newer.run)
	want(t, w["freshness"], any("fresh"))

	r.succeed(t, r.admit(t, "success-e", "codex-a"), stamp(4*time.Hour))
	a = quotaAccount(t, quotaOf(t, r.f, stamp(4*time.Hour+5*time.Minute)), "codex-a")
	quotaInstant(t, "last_success_at", a["last_success_at"], stamp(4*time.Hour))
	def = quotaPool(t, a, "default")
	want(t, def["blocked_until"], nil)
	want(t, quotaWindow(t, def, "limit")["freshness"], any("unknown"))
}

// AC-1, as task 74008 words it: an account that has completed a turn since its last rejection, or that never reported
// usage at all, reads available with "last ok" and the age of its last success: no "no data", no limit, no percent.
// "working" now means a run holding a slot is routed to it, which none of these has. An account without a success
// never reads "last ok"; a rejection after the last success reads limited until its reset again, and the next success
// makes the account read its last success once more.
func TestUIAccountThatWorkedReadsAvailableWithItsLastSuccess(t *testing.T) {
	r, _ := workedAfterRejection(t)
	body := page(t, r.f.screen(at(stamp(2*time.Hour+10*time.Minute))), "/ui/", 200)
	for account, age := range map[string]string{"codex-a": "10m ago", "codex-b": "2h ago"} {
		row := uiAccountRow(t, body, account)
		want(t, rowState(t, row), wordAvailable)
		shows(t, visible(row), "last ok "+age)
		hides(t, visible(row), "no data", "limit", "%")
	}
	for _, account := range []string{"primary-account", "codex-off"} {
		hides(t, visible(uiAccountRow(t, body, account)), "last ok")
	}

	reset := stamp(6 * time.Hour)
	r.limit(t, r.admit(t, "success-c", "codex-a"), stamp(3*time.Hour), reset)
	body = page(t, r.f.screen(at(stamp(3*time.Hour+5*time.Minute))), "/ui/", 200)
	row := uiAccountRow(t, body, "codex-a")
	shows(t, rowState(t, row), wordLimited)
	localTime(t, withClass(row, "state")[0], reset)
	hides(t, visible(row), "last ok")

	r.succeed(t, r.admit(t, "success-d", "codex-a"), stamp(4*time.Hour))
	body = page(t, r.f.screen(at(stamp(4*time.Hour+5*time.Minute))), "/ui/", 200)
	text := visible(uiAccountRow(t, body, "codex-a"))
	shows(t, text, "last ok 5m ago")
	hides(t, text, "no data", "limit")
}
