package step12_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// AC-2: reproduces task #90600 — agy-dima hits a 429 limit, agy-varya hits a per-candidate configuration mismatch
// (route_incompatible: --effort is not supported for claude-sonnet-5-5), and the retry ladder moves fresh to the
// next candidate (subscription/dima) without opening a gate or signing out any account.
func TestRouteIncompatibleMovesToNextCandidateInsteadOfGating(t *testing.T) {
	const reset = "2026-12-27T00:00:00Z"
	const mismatchDetail = `invalid model selection (--model "claude-sonnet-5-5" --effort "high"): --effort is not supported for model "claude-sonnet-5-5"`

	r := multiAccountTimelineRig(t)
	task := submit(t, r.f.writes(r.e), "route-incompat-failover")

	first := admitted(t, r.f, r.e, task)
	_, _, route1 := admittedJob(t, r.f, first.run)
	want(t, route1, "agy/agy-dima")

	r.now = instant(minute)
	endAt(t, r.f, r.e, first, minute, object{
		"class": "limit", "detail": "Third-party quota reached", "http_status": 429, "error_code": nil, "resets_at": reset,
	}, []object{{"pool": "3p", "window": "limit", "status": "rejected", "resets_at": reset}})

	secondID, state2, route2, resumed2 := attempt(t, r.f, task, 2)
	want(t, state2, "starting")
	want(t, route2, "agy/agy-varya")
	want(t, resumed2.Valid, false)
	cmd2, session2, _ := admittedJob(t, r.f, secondID)
	second := job{task: task, run: secondID, cmd: cmd2, session: session2}

	r.now = instant("2026-11-26T00:02:00Z")
	endAt(t, r.f, r.e, second, "2026-11-26T00:02:00Z", object{
		"class": "route_incompatible", "detail": mismatchDetail, "http_status": nil, "error_code": nil, "resets_at": nil,
	}, nil)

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
// claude-sonnet-5-5 and moving immediately to the next candidate gemini-4-neon-high), and opens a failure gate
// once no untried candidate remains.
func TestRouteIncompatibleSkipsAllAccountsOfBrokenCandidateAndGatesWhenExhausted(t *testing.T) {
	accounts := []contract.Account{
		timelineAccount("agy-a", contract.CLIAgy),
		timelineAccount("agy-b", contract.CLIAgy),
	}
	candidates := []contract.Candidate{
		{CLI: contract.CLIAgy, Model: "claude-sonnet-5-5", Effort: contract.EffortHigh},
		{CLI: contract.CLIAgy, Model: "gemini-4-neon-high", Effort: contract.EffortHigh},
	}
	r := newTimelineRunnerRig(t, accounts, candidates)
	task := submit(t, r.f.writes(r.e), "route-incompat-exhaust")

	first := admitted(t, r.f, r.e, task)
	want(t, scalar[string](t, r.f.peer, "SELECT resolved_model FROM stage_runs WHERE id=?", first.run), "claude-sonnet-5-5")

	r.now = instant(minute)
	endAt(t, r.f, r.e, first, minute, object{
		"class": "route_incompatible", "detail": "--effort is not supported for claude-sonnet-5-5", "http_status": nil, "error_code": nil, "resets_at": nil,
	}, nil)

	secondID, state2, route2, resumed2 := attempt(t, r.f, task, 2)
	want(t, state2, "starting")
	want(t, route2, "agy/agy-a")
	want(t, resumed2.Valid, false)
	want(t, scalar[string](t, r.f.peer, "SELECT resolved_model FROM stage_runs WHERE id=?", secondID), "gemini-4-neon-high")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)

	cmd2, session2, _ := admittedJob(t, r.f, secondID)
	second := job{task: task, run: secondID, cmd: cmd2, session: session2}
	r.now = instant("2026-11-26T00:02:00Z")
	endAt(t, r.f, r.e, second, "2026-11-26T00:02:00Z", object{
		"class": "route_incompatible", "detail": "model gemini-4-neon-high not recognized", "http_status": nil, "error_code": nil, "resets_at": nil,
	}, nil)

	db := r.f.peer
	want(t, scalar[int](t, db, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 2)
	want(t, scalar[int](t, db, "SELECT count(*) FROM gates WHERE task_id=? AND stage_run_id=? AND kind='failure' AND state='open'", task, secondID), 1)
}
