package step12_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A limit followed by a model refusal moves straight to the next candidate.
func TestRouteIncompatibleMovesToNextCandidateInsteadOfGating(t *testing.T) {
	const reset = "2026-12-27T00:00:00Z"
	const mismatchDetail = "invalid model selection: gemini-3.1-pro-high is not recognized"

	r := multiAccountTimelineRig(t)
	task := submit(t, r.f.writes(r.e), "route-incompat-failover")

	first := admitted(t, r.f, r.e, task)
	_, _, route1 := admittedJob(t, r.f, first.run)
	want(t, route1, "agy/agy-dima")

	r.now = instant(minute)
	endAt(t, r.f, r.e, first, minute, object{
		"class": "limit", "detail": "Gemini quota reached", "http_status": 429, "error_code": nil, "resets_at": reset,
	}, []object{{"pool": "gemini", "window": "limit", "status": "rejected", "resets_at": reset}})

	secondID, state2, route2, resumed2 := attempt(t, r.f, task, 2)
	want(t, state2, "starting")
	want(t, route2, "agy/agy-varya")
	want(t, resumed2.Valid, false)
	cmd2, session2, _ := admittedJob(t, r.f, secondID)
	second := job{task: task, run: secondID, cmd: cmd2, session: session2}

	r.now = instant("2026-11-26T00:02:00Z")
	endAt(t, r.f, r.e, second, "2026-11-26T00:02:00Z", refusedRoute(mismatchDetail), nil)

	db := r.f.peer
	want(t, scalar[int](t, db, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)
	want(t, scalar[string](t, db, "SELECT failure_class FROM stage_runs WHERE id=?", secondID), "route_incompatible")
	want(t, scalar[int](t, db, "SELECT count(*) FROM alerts WHERE kind='account_signed_out' AND cleared_event_id IS NULL"), 0)

	thirdID, state3, route3, resumed3 := attempt(t, r.f, task, 3)
	want(t, state3, "starting")
	want(t, route3, "subscription/dima")
	want(t, resumed3.Valid, false)
	want(t, scalar[string](t, db, "SELECT resolved_model FROM stage_runs WHERE id=?", thirdID), "sonnet")
}

// AC-2: route_incompatible avoids the broken candidate across all accounts of its CLI (skipping agy-b for
// gemini-3.1-pro-high and moving immediately to the next candidate gemini-4-neon-high), and opens a failure gate
// once no untried candidate remains.
func TestRouteIncompatibleSkipsAllAccountsOfBrokenCandidateAndGatesWhenExhausted(t *testing.T) {
	accounts := []contract.Account{
		timelineAccount("agy-a", contract.CLIAgy),
		timelineAccount("agy-b", contract.CLIAgy),
	}
	candidates := []contract.Candidate{
		{CLI: contract.CLIAgy, Model: "gemini-3.1-pro-high", Effort: contract.EffortNone},
		{CLI: contract.CLIAgy, Model: "gemini-4-neon-high", Effort: contract.EffortNone},
	}
	r := newTimelineRunnerRig(t, accounts, candidates)
	task := submit(t, r.f.writes(r.e), "route-incompat-exhaust")

	first := admitted(t, r.f, r.e, task)
	want(t, scalar[string](t, r.f.peer, "SELECT resolved_model FROM stage_runs WHERE id=?", first.run), "gemini-3.1-pro-high")

	r.now = instant(minute)
	endAt(t, r.f, r.e, first, minute, refusedRoute("invalid model selection: gemini-3.1-pro-high"), nil)

	secondID, state2, route2, resumed2 := attempt(t, r.f, task, 2)
	want(t, state2, "starting")
	want(t, route2, "agy/agy-a")
	want(t, resumed2.Valid, false)
	want(t, scalar[string](t, r.f.peer, "SELECT resolved_model FROM stage_runs WHERE id=?", secondID), "gemini-4-neon-high")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)

	cmd2, session2, _ := admittedJob(t, r.f, secondID)
	second := job{task: task, run: secondID, cmd: cmd2, session: session2}
	r.now = instant("2026-11-26T00:02:00Z")
	endAt(t, r.f, r.e, second, "2026-11-26T00:02:00Z", refusedRoute("model gemini-4-neon-high not recognized"), nil)

	db := r.f.peer
	want(t, scalar[int](t, db, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 2)
	want(t, scalar[int](t, db, "SELECT count(*) FROM gates WHERE task_id=? AND stage_run_id=? AND kind='failure' AND state='open'", task, secondID), 1)
}
