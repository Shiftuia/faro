package step12_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Usage names a rejected pool and a reset, but no HTTP status. The same report
// must advance to the subscription or wait, depending on the routes still open.
func TestAgyUsageLimitFallsThroughOrWaitsForItsReset(t *testing.T) {
	const reset = "2026-12-23T00:34:33Z"
	const reason = "5-hour Gemini usage limit reached"
	for _, mode := range []string{"fallback", "wait"} {
		t.Run(mode, func(t *testing.T) {
			accounts := []contract.Account{timelineAccount("agy-owner", contract.CLIAgy)}
			candidates := []contract.Candidate{{CLI: contract.CLIAgy, Model: "gemini-3.1-pro-high", Effort: contract.EffortNone}}
			if mode == "fallback" {
				accounts = append(accounts, timelineAccount("primary", contract.CLISubscription))
				candidates = append(candidates, contract.Candidate{CLI: contract.CLISubscription, Model: "sonnet", Effort: contract.EffortHigh})
			}
			r := newTimelineRunnerRig(t, accounts, candidates)
			task := submit(t, r.f.writes(r.e), "agy-"+mode)
			first := admitted(t, r.f, r.e, task)
			_, _, initial := admittedJob(t, r.f, first.run)
			want(t, initial, "agy/agy-owner")
			r.now = instant(minute)
			endAt(t, r.f, r.e, first, minute, object{
				"class": "limit", "detail": reason, "http_status": nil, "error_code": nil, "resets_at": reset,
			}, []object{{"pool": "gemini", "window": "limit", "status": "rejected", "resets_at": reset}})
			db := r.f.peer
			want(t, scalar[int](t, db, "SELECT count(*) FROM gates WHERE task_id=?", task), 0)
			want(t, scalar[string](t, db, "SELECT failure_class FROM stage_runs WHERE id=?", first.run), "limit")
			next, state, route, resumed := attempt(t, r.f, task, 2)
			if mode == "wait" {
				want(t, state, "waiting")
				sameInstant(t, scalar[string](t, db, "SELECT retry_after FROM stage_runs WHERE id=?", next), instant(reset))
				r.now = instant(reset)
				must(t, r.e.Schedule(t.Context()))
				_, state, route, _ = attempt(t, r.f, task, 2)
				want(t, route, "agy/agy-owner")
			} else {
				want(t, route, "subscription/primary")
				want(t, resumed.Valid, false)
			}
			want(t, state, "starting")
			cmd, _, _ := admittedJob(t, r.f, next)
			want(t, scalar[bool](t, db, "SELECT json_extract(payload_json,'$.job.spec.agent.inputs.previous_failure_detail') IS NULL FROM outbox WHERE id=?", cmd), true)
			want(t, scalar[string](t, db, "SELECT coalesce(failure_detail,'') FROM stage_runs WHERE id=?", first.run), reason)
		})
	}
}
