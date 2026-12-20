package modelrequest_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// AC-1: without a request routing is today's: agent.run's own row, its first candidate, and the route carries no
// requested_model; a role with a default model still runs on it.
func TestATaskWithoutAModelRoutesAsBefore(t *testing.T) {
	f := newFixture(t)
	task := f.created(spec("plain", nil))
	want(t, "stored spec", scalar[string](t, f.peer, "SELECT COALESCE(json_type(spec_json,'$.model'),'absent') FROM tasks WHERE id=?", task), "absent")
	r := f.claim(task)
	want(t, "job route", f.jobRoute(r), "subscription/opus/high")
	requireRoute(t, f.route(r.id), "subscription", "opus", "high", "claude-main", "routing_table", "")
	requireRoute(t, f.admittedRoute(task), "subscription", "opus", "high", "claude-main", "routing_table", "")

	critic := spec("plain-critic", nil)
	critic["role"] = "critic"
	other := f.created(critic)
	f.reload(func(cfg *contract.Config) { cfg.Routing.Accounts[0].MaxConcurrent = 2 })
	requireRoute(t, f.route(f.claim(other).id), "subscription", "haiku", "low", "claude-main", "role_default", "")
}

// AC-2: a requested model runs on the candidate serving it: the CLI gets its own spelling of the model and the
// candidate's effort, and the run's route shows the requested catalog id beside the model the CLI ran, in the
// stage-run read and in stage_run.admitted. The matched row's candidate comes before another row's (gemini-3-pro).
func TestARequestedModelRunsOnTheCandidateServingIt(t *testing.T) {
	f := newFixture(t)
	task := f.created(spec("gemini", model(geminiID, "")))
	r := f.claim(task)
	want(t, "job route", f.jobRoute(r), "agy/gemini-3.1-pro-high/high")
	requireRoute(t, f.route(r.id), "agy", "gemini-3.1-pro-high", "high", "google-main", "routing_table", geminiID)
	requireRoute(t, f.admittedRoute(task), "agy", "gemini-3.1-pro-high", "high", "google-main", "routing_table", geminiID)
}

// AC-2: a model only another row serves is found there, and a requested effort replaces the candidate's.
func TestARequestReachesOtherRowsAndSetsTheEffort(t *testing.T) {
	f := newFixture(t)
	r := f.claim(f.created(spec("sonnet", model(sonnetID, "max"))))
	want(t, "job route", f.jobRoute(r), "subscription/sonnet/max")
	requireRoute(t, f.route(r.id), "subscription", "sonnet", "max", "claude-main", "routing_table", sonnetID)
}

// AC-2: a request replaces the role's default model, as task.role replaces the stage's role.
func TestARequestReplacesTheRoleDefault(t *testing.T) {
	f := newFixture(t)
	s := spec("critic-gemini", model(geminiID, ""))
	s["role"] = "critic"
	r := f.claim(f.created(s))
	requireRoute(t, f.route(r.id), "agy", "gemini-3.1-pro-high", "high", "google-main", "routing_table", geminiID)
}

// AC-2: while the requested model's only account is busy the task waits account_busy naming the model, though
// another model's account is free; it never runs elsewhere, and takes the account once it frees.
func TestABusyAccountIsAWaitForTheModelNeverASwap(t *testing.T) {
	f := newFixture(t)
	first := f.claim(f.created(spec("busy-first", model(geminiID, ""))))
	second := f.created(spec("busy-second", model(geminiID, "")))
	f.tick()
	busy := f.waitOf(second, "account_busy")
	want(t, "wait model", busy["model"], any(geminiID))
	want(t, "routed runs", f.routedRuns(second), 0)

	// A task without a request on the same row takes the free Claude account meanwhile.
	plain := f.claim(f.created(spec("busy-plain", nil)))
	want(t, "plain route", f.jobRoute(plain), "subscription/opus/high")
	want(t, "routed runs after the plain task", f.routedRuns(second), 0)

	f.finish(first)
	r := f.claim(second)
	requireRoute(t, f.route(r.id), "agy", "gemini-3.1-pro-high", "high", "google-main", "routing_table", geminiID)
}

// AC-2: a switched-off account is a wait for the model, naming the account and the model.
func TestASwitchedOffAccountIsAWaitForTheModel(t *testing.T) {
	f := newFixture(t)
	f.post("/v1/switches", ownerToken, object{"schema": "faro.switch-set.v1", "kind": "account_off", "subject": "google-main",
		"value": 1, "reason": "the owner uses it interactively", "expires_at": nil, "idempotency_key": "off-google"}, http.StatusOK)
	task := f.created(spec("off", model(geminiID, "")))
	f.tick()
	off := f.waitOf(task, "account_off")
	want(t, "wait model", off["model"], any(geminiID))
	want(t, "wait accounts", string(encoded(t, off["accounts"])), `["google-main"]`)
	want(t, "routed runs", f.routedRuns(task), 0)
}

// AC-2: a request whose every serving account a reload disabled after intake waits model_unroutable naming the
// model: the reload is accepted, the scheduler goes on with other work, and the task runs once a reload makes the
// model routable again.
func TestAModelLostOnReloadWaitsUntilItIsRoutable(t *testing.T) {
	f := newFixture(t)
	task := f.created(spec("lost", model(geminiID, "")))
	f.reload(func(cfg *contract.Config) { accountEnabled(cfg, "google-main", false) })
	f.tick()
	lost := f.waitOf(task, "model_unroutable")
	want(t, "wait model", lost["model"], any(geminiID))
	want(t, "routed runs", f.routedRuns(task), 0)

	plain := f.claim(f.created(spec("lost-plain", nil)))
	want(t, "other work", f.jobRoute(plain), "subscription/opus/high")

	f.reload(func(cfg *contract.Config) { accountEnabled(cfg, "google-main", true) })
	r := f.claim(task)
	requireRoute(t, f.route(r.id), "agy", "gemini-3.1-pro-high", "high", "google-main", "routing_table", geminiID)
}

// AC-2: a limit fails over only inside the requested model: with another account serving it the retry runs there
// at once; with none the retry waits for the limit's reset though another model's account is free.
func TestALimitFailsOverOnlyInsideTheRequestedModel(t *testing.T) {
	t.Run("another account serves the model", func(t *testing.T) {
		f := newFixtureWith(t, func(cfg *contract.Config) {
			cfg.Routing.Accounts = append(cfg.Routing.Accounts, account("google-spare", "agy", true))
		})
		task := f.created(spec("failover", model(geminiID, "")))
		r := f.claim(task)
		f.failLimit(r, f.now.Add(3*time.Hour))
		retry := f.claim(task)
		requireRoute(t, f.route(retry.id), "agy", "gemini-3.1-pro-high", "high", "google-spare", "routing_table", geminiID)
	})
	t.Run("only other models remain", func(t *testing.T) {
		f := newFixture(t)
		task := f.created(spec("backoff", model(geminiID, "")))
		r := f.claim(task)
		resets := f.now.Add(3 * time.Hour)
		f.failLimit(r, resets)
		f.tick()
		want(t, "retry", scalar[string](t, f.peer, `SELECT state||'@'||retry_after FROM stage_runs WHERE task_id=? AND attempt=2`, task),
			"waiting@"+string(stamp(resets)))
		want(t, "routed retries", f.count("SELECT 1 FROM stage_runs WHERE task_id=? AND attempt=2 AND account_id IS NOT NULL", task), 0)
		want(t, "wait", f.waitOf(task, "retry_backoff")["until"], any(string(stamp(resets))))
	})
}
