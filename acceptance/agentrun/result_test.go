package agentrun_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// The result read derives a client's status from the task's state and outcome, final exactly for done and
// cancelled, and needs the read permission.
func TestTheResultReadDerivesStatusFromStateAndOutcome(t *testing.T) {
	cases := []struct {
		name, state, status string
		final               bool
		reach               func(f *fixture, task contract.UUID)
		held                bool
	}{
		{"backlog", "backlog/-", "queued", false, func(*fixture, contract.UUID) {}, true},
		{"queued", "queued/-", "queued", false, func(*fixture, contract.UUID) {}, false},
		{"running", "running/-", "running", false, func(f *fixture, task contract.UUID) { f.claim(task) }, false},
		{"blocked", "blocked/-", "blocked", false, func(f *fixture, task contract.UUID) { f.fail(f.claim(task), "auth", nil) }, false},
		{"succeeded", "done/succeeded", "succeeded", true, func(f *fixture, task contract.UUID) {
			f.finish(f.claim(task), done(validOutput()))
		}, false},
		{"failed", "done/failed", "failed", true, func(f *fixture, task contract.UUID) {
			f.fail(f.claim(task), "invalid_output", nil, object{"path": "/output", "keyword": "required"})
		}, false},
		{"declined", "done/declined", "failed", true, func(f *fixture, task contract.UUID) {
			f.finish(f.claim(task), declined("No frame given."))
		}, false},
		{"cancelled", "cancelled/cancelled", "cancelled", true, func(f *fixture, task contract.UUID) {
			f.cancel(clientAToken, task, "cancel-"+string(task), http.StatusOK)
		}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			s := spec("result-" + c.name)
			if c.held {
				s["release"] = false
			}
			task := f.created(clientAToken, s)
			c.reach(f, task)
			want(t, "task", f.state(task), c.state)
			got := f.result(clientAToken, string(task), http.StatusOK)
			want(t, "task_id", got["task_id"], any(string(task)))
			state, _, _ := strings.Cut(c.state, "/")
			want(t, "state", got["state"], any(state))
			want(t, "status", got["status"], any(c.status))
			want(t, "final", got["final"], any(c.final))
			want(t, "output present", got["output"] != nil, c.status == "succeeded")
			want(t, "failure present", got["failure"] != nil, c.status == "failed")
			want(t, "gate present", got["gate_id"] != nil, c.status == "blocked")
			if c.final && len(got["waits"].([]any)) != 0 {
				t.Errorf("a final result lists waits %v", got["waits"])
			}
			seq := f.result(clientAToken, scalar[string](t, f.peer, "SELECT CAST(seq AS TEXT) FROM tasks WHERE id=?", task), http.StatusOK)
			want(t, "read by seq", seq["task_id"], got["task_id"])
		})
	}

	f := newFixture(t)
	task := string(f.created(clientAToken, spec("permissions")))
	refused(t, f.result(writerToken, task, http.StatusForbidden), "forbidden", "")
	refused(t, f.result("", task, http.StatusUnauthorized), "unauthenticated", "")
	refused(t, f.result(clientAToken, "0193a1b2-0000-7000-8000-00000000ffff", http.StatusNotFound), "unknown_task", "")
}

// The result read answers only for a work type whose intake takes a client result: a research task, open or ended,
// by id or by seq, is a typed 409 no_client_result and never a status derived from an outcome it does not have,
// while an agent.run task beside it still answers.
func TestTheResultReadRefusesATaskWithoutAClientResult(t *testing.T) {
	f := newFixture(t)
	s := example[object](t, "task-spec.research")
	s["idempotency_key"], s["repos"] = "research-result", []any{}
	research := f.created(ownerToken, s)
	seq := scalar[string](t, f.peer, "SELECT CAST(seq AS TEXT) FROM tasks WHERE id=?", research)
	for _, token := range []string{ownerToken, clientAToken} {
		refused(t, f.result(token, string(research), http.StatusConflict), "no_client_result", "")
		refused(t, f.result(token, seq, http.StatusConflict), "no_client_result", "")
	}

	f.cancel(ownerToken, research, "cancel-research-result", http.StatusOK)
	want(t, "research task", f.state(research), "cancelled/cancelled")
	refused(t, f.result(clientAToken, string(research), http.StatusConflict), "no_client_result", "")

	client := f.created(clientAToken, spec("beside-research"))
	want(t, "agent.run status", f.result(clientAToken, string(client), http.StatusOK)["status"], any("queued"))
	refused(t, f.result(writerToken, string(research), http.StatusForbidden), "forbidden", "")
}
