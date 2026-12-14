package agentrun_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/jcs"
)

// The start job carries what the worker needs and nothing of the client's but data: the role the client named, the
// task's schema in canonical form beside the registered envelope, the manifest of its files, and faro's own route.
func TestAgentRunJobCarriesTheClientSchemaAndInputs(t *testing.T) {
	f := newFixture(t)
	frame := file{name: "frame.png", content: []byte("\x89PNG frame")}
	notes := file{name: "notes.txt", content: []byte("Two boats.\n")}
	s := spec("job")
	s["role"] = "critic"
	task := f.created(clientAToken, s, frame, notes)
	must(t, f.e.Schedule(t.Context()))
	var raw string
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT json_extract(o.payload_json,'$.job.spec.agent') FROM outbox o
		JOIN stage_runs r ON r.id=o.stage_run_id WHERE r.task_id=? AND o.kind='start_job'`, task).Scan(&raw))
	var agent struct {
		Role   string `json:"role"`
		Route  struct{ CLI, Model string }
		Result struct {
			ID           string  `json:"id"`
			OutputSchema *string `json:"output_schema"`
		} `json:"result"`
		Task struct {
			BriefMD string            `json:"brief_md"`
			Inputs  []json.RawMessage `json:"inputs"`
		} `json:"task"`
	}
	must(t, json.Unmarshal([]byte(raw), &agent))
	want(t, "role", agent.Role, "critic")
	want(t, "route", agent.Route.CLI+"/"+agent.Route.Model, "subscription/primary-model")
	want(t, "envelope", agent.Result.ID, "faro/result.agent-run.v1")
	canonical, err := jcs.CanonicalJSON(encoded(t, resultSchema()))
	must(t, err)
	if agent.Result.OutputSchema == nil || *agent.Result.OutputSchema != string(canonical) {
		t.Fatalf("job output_schema = %v, want the task's schema in RFC 8785 form", agent.Result.OutputSchema)
	}
	want(t, "brief", agent.Task.BriefMD, s["brief_md"].(string))
	want(t, "inputs", string(encoded(t, agent.Task.Inputs)), string(encoded(t, []any{frame.entry(), notes.entry()})))

	// Another work type's job carries neither.
	g := newFixture(t)
	research := example[object](t, "task-spec.research")
	research["idempotency_key"], research["repos"] = "research-job", []any{}
	other := g.created(ownerToken, research)
	must(t, g.e.Schedule(t.Context()))
	want(t, "research job", scalar[string](t, g.peer, `SELECT COALESCE(json_type(o.payload_json,'$.job.spec.agent.result.output_schema'),'absent')
		||'/'||COALESCE(json_type(o.payload_json,'$.job.spec.agent.task.inputs'),'absent') FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id
		WHERE r.task_id=? AND o.kind='start_job'`, other), "absent/absent")
}

// A done result ends the task succeeded; the result read serves the output and summary as final; nothing notifies
// the owner.
func TestAgentRunSucceedsWithTheValidatedOutput(t *testing.T) {
	f := newFixture(t)
	task := f.created(clientAToken, spec("succeeds"))
	r := f.claim(task)
	f.finish(r, done(validOutput()))
	want(t, "task", f.state(task), "done/succeeded")
	got := f.result(clientAToken, string(task), http.StatusOK)
	want(t, "status", got["status"], any("succeeded"))
	want(t, "final", got["final"], any(true))
	want(t, "output", string(encoded(t, got["output"])), string(encoded(t, validOutput())))
	want(t, "summary", got["summary"], any("Named the frame."))
	if got["failure"] != nil || got["gate_id"] != nil || len(got["waits"].([]any)) != 0 {
		t.Errorf("a succeeded result reports failure %v, gate %v, waits %v", got["failure"], got["gate_id"], got["waits"])
	}
	want(t, "notifications", f.notifications(task), 0)
}

// An output the worker found breaking the client's schema, or an envelope core finds unfit, ends the task
// done(failed) in the failure's transaction: no retry, no gate, no notification; the result read names the class
// and each violation.
func TestOutputBreakingTheClientSchemaEndsTheTaskFailed(t *testing.T) {
	t.Run("the worker's invalid_output", func(t *testing.T) {
		f := newFixture(t)
		task := f.created(clientAToken, spec("breaks"))
		r := f.claim(task)
		f.fail(r, "invalid_output", nil, object{"path": "/output", "keyword": "required"},
			object{"path": "/output/tags/0", "keyword": "x-faro-text"})
		requireEndedFailed(t, f, task)
		got := f.result(clientAToken, string(task), http.StatusOK)
		failure := got["failure"].(object)
		want(t, "violations", string(encoded(t, failure["violations"])),
			`[{"keyword":"required","path":"/output"},{"keyword":"x-faro-text","path":"/output/tags/0"}]`)
	})
	t.Run("core's unfit envelope", func(t *testing.T) {
		f := newFixture(t)
		task := f.created(clientAToken, spec("unfit"))
		r := f.claim(task)
		body := done(validOutput())
		res := object{"schema": "faro/result.agent-run.v1", "routing_key": "declined", "body": body, "tree_sha": nil}
		must(t, f.e.Submit(t.Context(), f.ended(r, "succeeded", res, nil)))
		must(t, f.e.ReconcileCapacity(t.Context()))
		requireEndedFailed(t, f, task)
	})
}

// requireEndedFailed checks a task ended done(failed) on its one invalid_output run, with no gate, no other run and
// no notification, and that its result read is final and failed with that class and no output.
func requireEndedFailed(t *testing.T, f *fixture, task contract.UUID) {
	t.Helper()
	want(t, "task", f.state(task), "done/failed")
	want(t, "runs", f.count("SELECT 1 FROM stage_runs WHERE task_id=?", task), 1)
	want(t, "run", scalar[string](t, f.peer, "SELECT state||'/'||failure_class FROM stage_runs WHERE task_id=?", task),
		"failed/invalid_output")
	want(t, "gates", f.count("SELECT 1 FROM gates WHERE task_id=?", task), 0)
	want(t, "notifications", f.notifications(task), 0)
	must(t, f.e.Schedule(t.Context()))
	want(t, "runs after scheduling", f.count("SELECT 1 FROM stage_runs WHERE task_id=?", task), 1)
	got := f.result(clientAToken, string(task), http.StatusOK)
	want(t, "status", got["status"], any("failed"))
	want(t, "final", got["final"], any(true))
	if got["output"] != nil || got["failure"] == nil {
		t.Fatalf("failed result output %v failure %v", got["output"], got["failure"])
	}
	want(t, "failure class", got["failure"].(object)["class"], any("invalid_output"))
}

// A declined result is final for the client: failed with the agent's reason and no class.
func TestAgentRunDeclinedIsFinal(t *testing.T) {
	f := newFixture(t)
	task := f.created(clientAToken, spec("declines"))
	f.finish(f.claim(task), declined("The brief names no frame to title."))
	want(t, "task", f.state(task), "done/declined")
	got := f.result(clientAToken, string(task), http.StatusOK)
	want(t, "status", got["status"], any("failed"))
	want(t, "final", got["final"], any(true))
	failure := got["failure"].(object)
	want(t, "class", failure["class"], nil)
	want(t, "message", failure["message"], any("The brief names no frame to title."))
	want(t, "notifications", f.notifications(task), 0)
}

// auth is the owner's to fix: it opens the failure gate and notifies as for any work type, and the client sees
// blocked with the gate, not a final failure.
func TestAgentRunAuthFailureStillOpensTheFailureGate(t *testing.T) {
	f := newFixtureWith(t, "held", withAgentSink)
	task := f.created(clientAToken, spec("auth"))
	f.fail(f.claim(task), "auth", nil)
	want(t, "task", f.state(task), "blocked/-")
	gate := scalar[string](t, f.peer, "SELECT id FROM gates WHERE task_id=? AND kind='failure' AND state='open'", task)
	want(t, "gate notifications", f.count(`SELECT 1 FROM outbox WHERE kind='send_notification' AND task_id=?
		AND json_extract(payload_json,'$.template')='gate_opened'`, task), 1)
	got := f.result(clientAToken, string(task), http.StatusOK)
	want(t, "status", got["status"], any("blocked"))
	want(t, "final", got["final"], any(false))
	want(t, "gate", got["gate_id"], any(gate))
}

// A limit with no route left is a wait: the task stays running with a retry at resets_at, nothing is final and
// no gate opens.
func TestAgentRunLimitWithNoRouteLeftIsAWait(t *testing.T) {
	f := newFixture(t)
	task := f.created(clientAToken, spec("limited"))
	r := f.claim(task)
	resets := f.now.Add(3 * time.Hour)
	f.fail(r, "limit", &resets)
	must(t, f.e.Schedule(t.Context()))
	want(t, "task", f.state(task), "running/-")
	want(t, "gates", f.count("SELECT 1 FROM gates WHERE task_id=?", task), 0)
	want(t, "retry", scalar[string](t, f.peer, `SELECT state||'@'||retry_after FROM stage_runs WHERE task_id=? AND attempt=2`, task),
		"waiting@"+string(stamp(resets)))
	got := f.result(clientAToken, string(task), http.StatusOK)
	want(t, "status", got["status"], any("running"))
	want(t, "final", got["final"], any(false))
	if got["failure"] != nil || got["output"] != nil {
		t.Errorf("a waiting task reports failure %v output %v", got["failure"], got["output"])
	}
	requireWait(t, got, "retry_backoff", string(stamp(resets)))
}

// No capacity is a wait too: while the broker holds the request back the task is running with the broker's wait.
func TestAgentRunWithoutCapacityIsAWait(t *testing.T) {
	f := newFixtureWith(t, "waiting", func(*contract.Config) {})
	task := f.created(clientAToken, spec("no-capacity"))
	r := f.claim(task)
	want(t, "run", scalar[string](t, f.peer, "SELECT state||'/'||broker_status FROM stage_runs WHERE id=?", r.id), "starting/waiting")
	got := f.result(clientAToken, string(task), http.StatusOK)
	want(t, "status", got["status"], any("running"))
	want(t, "final", got["final"], any(false))
	requireWait(t, got, "broker_waiting", "")
}

// requireWait finds a wait of kind (until it, when given) in a result read.
func requireWait(t *testing.T, got object, kind, until string) {
	t.Helper()
	for _, w := range got["waits"].([]any) {
		if w := w.(object); w["kind"] == kind && (until == "" || w["until"] == until) {
			return
		}
	}
	t.Fatalf("waits %v hold no %s until %q", got["waits"], kind, until)
}

// A client cancels its own task with submit alone, queued or running, and never another client's; a cancelled
// task's result is final without output.
func TestCancelEndsAQueuedOrRunningAgentRun(t *testing.T) {
	f := newFixture(t)
	queued := f.created(clientAToken, spec("queued"))
	refused(t, f.cancel(clientBToken, queued, "not-mine", http.StatusForbidden), "forbidden", "")
	want(t, "another client's cancel", f.state(queued), "queued/-")
	f.cancel(clientAToken, queued, "cancel-queued", http.StatusOK)
	want(t, "queued task", f.state(queued), "cancelled/cancelled")
	requireCancelled(t, f, queued)

	running := f.created(clientAToken, spec("running"))
	r := f.claim(running)
	f.cancel(clientAToken, running, "cancel-running", http.StatusOK)
	want(t, "run", scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", r.id), "stopping")
	stop := scalar[contract.UUID](t, f.peer, "SELECT id FROM outbox WHERE stage_run_id=? AND kind='stop_job' AND state='pending'", r.id)
	_, err := f.e.ClaimCommandAttempt(t.Context(), string(stop), 0, string(stamp(f.now)))
	must(t, err)
	quiesced := example[contract.EventRecord](t, "event.stage-run-ended-succeeded")
	quiesced.Kind, quiesced.Payload = "stage_run.unit_quiesced", object{}
	quiesced.TaskID, quiesced.StageRunID, quiesced.CausationID, quiesced.Ts = &running, &r.id, &stop, stamp(f.now)
	must(t, f.e.Submit(t.Context(), quiesced))
	must(t, f.e.ReconcileCapacity(t.Context()))
	end := f.ended(r, "stopped", nil, nil)
	end.CausationID = &stop
	end.Payload["invocations"], end.Payload["running_s"] = []object{}, 0
	must(t, f.e.Submit(t.Context(), end))
	must(t, f.e.ReconcileCapacity(t.Context()))
	want(t, "running task", f.state(running), "cancelled/cancelled")
	requireCancelled(t, f, running)
}

func requireCancelled(t *testing.T, f *fixture, task contract.UUID) {
	t.Helper()
	got := f.result(clientAToken, string(task), http.StatusOK)
	want(t, "status", got["status"], any("cancelled"))
	want(t, "final", got["final"], any(true))
	if got["output"] != nil || got["failure"] != nil {
		t.Errorf("a cancelled result reports output %v failure %v", got["output"], got["failure"])
	}
	want(t, "notifications", f.notifications(task), 0)
}

// openAlerts lists the open client_failures alerts as subjects.
func (f *fixture) openAlerts() []string {
	f.t.Helper()
	rows, err := f.peer.QueryContext(f.t.Context(), `SELECT subject FROM alerts WHERE kind='client_failures'
		AND cleared_event_id IS NULL ORDER BY subject`)
	must(f.t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		must(f.t, rows.Scan(&s))
		out = append(out, s)
	}
	must(f.t, rows.Err())
	return out
}

// One client that keeps failing reaches the owner once: its last N ended client-result tasks all failed raise one
// client_failures alert for it, which notifies as any alert; a cancelled task neither counts nor resets; another
// client's failure is its own streak; the client's next success clears the alert.
func TestAClientsFailureStreakRaisesOneAlert(t *testing.T) {
	f := newFixtureWith(t, "held", func(cfg *contract.Config) {
		cfg.Limits.ClientFailureAlertAfter = 3
		withAgentSink(cfg)
	})
	n := 0
	failOne := func(token string) {
		t.Helper()
		n++
		task := f.created(token, spec("streak-"+string(rune('a'+n))))
		f.fail(f.claim(task), "invalid_output", nil, object{"path": "/output", "keyword": "required"})
		want(t, "task", f.state(task), "done/failed")
	}
	alertRows := func() int {
		return f.count(`SELECT 1 FROM outbox WHERE kind='send_notification'
			AND json_extract(payload_json,'$.template')='alert'`)
	}

	failOne(clientAToken)
	failOne(clientAToken)
	cancelled := f.created(clientAToken, spec("streak-cancelled"))
	f.cancel(clientAToken, cancelled, "streak-cancel", http.StatusOK)
	failOne(clientBToken)
	want(t, "alerts before the third failure", len(f.openAlerts()), 0)

	failOne(clientAToken)
	want(t, "alerts", string(encoded(t, f.openAlerts())), `["client-a"]`)
	want(t, "alert notifications", alertRows(), 1)
	failOne(clientAToken)
	want(t, "alerts after a fourth failure", string(encoded(t, f.openAlerts())), `["client-a"]`)
	want(t, "alert notifications after a fourth failure", alertRows(), 1)

	task := f.created(clientAToken, spec("streak-success"))
	f.finish(f.claim(task), done(validOutput()))
	want(t, "alerts after a success", len(f.openAlerts()), 0)
	want(t, "cleared", f.count("SELECT 1 FROM alerts WHERE kind='client_failures' AND cleared_event_id IS NOT NULL"), 1)
}
