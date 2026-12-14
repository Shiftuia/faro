package step12_test

import (
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Task 25576: the drain is pause level 1. It admits nothing new, while every run already starting,
// running or stopping goes on to its own end; the halt (pause 2) keeps stopping running runs.

// doneEnd is the rig's running run ending now on its own, succeeded with the example's research
// result, whose routing key moves the task on to its deliver stage.
func (r *haltRig) doneEnd(t *testing.T) {
	t.Helper()
	end := limitEnd(t, r.task, r.run, r.cmd, r.session, gateTime)
	done := example[contract.EventRecord](t, "event.stage-run-ended-succeeded").Payload
	end.Payload["state"], end.Payload["result"], end.Payload["failure"] = "succeeded", done["result"], nil
	end.Ts = r.ts()
	i := end.Payload["invocations"].([]any)[0].(object)
	i["started_at"], i["ended_at"] = string(r.ts()), string(r.ts())
	must(t, r.e.Submit(t.Context(), end))
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Schedule(t.Context()))
}

// health reads the rig's /v1/health at its clock: switches.paused, switches.draining and running_runs.
func (r *haltRig) health(t *testing.T) (paused, draining any, running int) {
	t.Helper()
	doc := read(t, r.f.reads(func() time.Time { return r.now }), "/v1/health", schemaHealth)
	sw := doc["switches"].(object)
	return sw["paused"], sw["draining"], integer(t, doc["running_runs"])
}

// deliverRun is the task's one deliver run: its id and state.
func (r *haltRig) deliverRun(t *testing.T) (contract.UUID, string) {
	t.Helper()
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver'", r.task), 1)
	var run contract.UUID
	var state string
	must(t, r.f.peer.QueryRowContext(t.Context(), "SELECT id, state FROM stage_runs WHERE task_id=? AND stage='deliver'", r.task).Scan(&run, &state))
	return run, state
}

// firstWait is the first wait the queue read shows for the stage run, or "" when it shows none.
func (r *haltRig) firstWait(t *testing.T, run contract.UUID) string {
	t.Helper()
	q := read(t, r.f.reads(func() time.Time { return r.now }), "/v1/queue", schemaQueue)
	row := find(t, q["stage_runs"], "stage_run_id", string(run))
	waits := list(t, row["waits"])
	if len(waits) == 0 {
		return ""
	}
	return waits[0].(object)["kind"].(string)
}

// held checks that, under the drain, the second task is still queued and unclaimed showing a paused
// wait, and the task's deliver run is still waiting, never admitted, showing a paused wait first.
func (r *haltRig) held(t *testing.T, second contract.UUID) {
	t.Helper()
	want(t, scalar[string](t, r.f.peer, "SELECT state FROM tasks WHERE id=?", second), "queued")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", second), 0)
	reads := r.f.reads(func() time.Time { return r.now })
	if waitOf(t, read(t, reads, "/v1/tasks/"+string(second), schemaTask)["waits"], "paused") == nil {
		t.Fatal("a queued task under the drain shows no paused wait")
	}
	deliver, state := r.deliverRun(t)
	want(t, state, "waiting")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM events WHERE kind='stage_run.admitted' AND stage_run_id=?", deliver), 0)
	want(t, r.firstWait(t, deliver), "paused")
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||coalesce(current_stage,'') FROM tasks WHERE id=?", r.task), "running/deliver")
}

// Task 25576 AC-1. The drain (pause 1, through POST /v1/switches) stops nothing: the running run gets no
// stop and ends on its own with its own outcome. While it holds nothing new starts: a queued task is
// not claimed and the next stage's waiting run of the running task is not admitted, each showing a
// paused wait, however often the writer schedules and across a restart. Health shows the drain and the
// running runs, 1 while the run runs and 0 once it ended. Clearing it starts both.
func TestDrainLetsTheRunningRunEndAndStartsNothingNew(t *testing.T) {
	r := newHaltRig(t)
	r.now = instant(minute)
	paused, draining, running := r.health(t)
	want(t, paused, any(false))
	want(t, draining, any(false))
	want(t, running, 1)

	r.setPause(t, "drain-on", 1)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job'"), 0)
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||coalesce(stop_cause,'') FROM stage_runs WHERE id=?", r.run), "running/")
	paused, draining, running = r.health(t)
	want(t, paused, any(true))
	want(t, draining, any(true))
	want(t, running, 1)

	second := submit(t, r.writes(), "drain-intake")
	must(t, r.e.Schedule(t.Context()))
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", second), 0)

	r.now = instant(minute).Add(10 * time.Minute)
	r.doneEnd(t)
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||coalesce(stop_cause,'')||'/'||coalesce(failure_class,'') FROM stage_runs WHERE id=?", r.run),
		"succeeded//")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job'"), 0)
	r.held(t, second)
	_, draining, running = r.health(t)
	want(t, draining, any(true))
	want(t, running, 0)

	// However long and often the writer looks, and across restarts, nothing is claimed or admitted.
	for _, later := range []time.Duration{time.Hour, 24 * time.Hour} {
		r.e = r.engine()
		r.now = instant(minute).Add(later)
		must(t, r.e.Startup(t.Context()))
		must(t, r.e.Schedule(t.Context()))
		r.held(t, second)
	}
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'"), 1)

	r.setPause(t, "drain-off", 0)
	paused, draining, _ = r.health(t)
	want(t, paused, any(false))
	want(t, draining, any(false))
	deliver, _ := r.deliverRun(t)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM events WHERE kind='stage_run.admitted' AND stage_run_id=?", deliver), 1)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM events WHERE kind='task.claimed' AND task_id=?", second), 1)
}

// Task 25576 AC-2. The halt keeps its meaning during a drain: moving pause from 1 to 2 stops the running
// run now (one stop_job, cause halted) and requeues its stage, and health then shows the halt, not the
// drain.
func TestHaltDuringADrainStopsTheRunningRun(t *testing.T) {
	r := newHaltRig(t)
	r.now = instant(minute)
	r.setPause(t, "drain-on", 1)
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job'"), 0)

	r.setPause(t, "halt-on", 2)
	stop, cause, _ := r.stopCommand(t)
	want(t, cause, "halted")
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", r.run), "stopping/halted")
	paused, draining, running := r.health(t)
	want(t, paused, any(true))
	want(t, draining, any(false))
	want(t, running, 1)

	r.stopEnds(t, stop)
	r.requeued(t)
	r.halted(t)
	_, _, running = r.health(t)
	want(t, running, 0)
}

// Task 25576 AC-1. `faro drain on --reason TEXT` sets the pause switch to 1 and `faro drain off` sets it
// back to 0, each one POST /v1/switches printing the server's answer; a usage error sends nothing and
// exits 2. The halt shortcut still sets pause 2.
func TestCLIDrainSetsAndClearsTheDrain(t *testing.T) {
	f := switchesFixture(t)
	reads := f.reads(at(minute))
	l := &loopback{h: writeAndRead{w: f.writes(f.engine(at(epoch))), r: reads}}
	listed := func() []string {
		var out []string
		for _, s := range list(t, read(t, reads, "/v1/switches", schemaSwitches)["switches"]) {
			e := s.(object)
			out = append(out, e["kind"].(string)+"/"+encoded(t, e["value"])+"/"+e["reason"].(string))
		}
		return out
	}
	draining := func() any {
		return read(t, reads, "/v1/health", schemaHealth)["switches"].(object)["draining"]
	}
	for _, c := range []struct {
		args     []string
		want     []string
		draining bool
	}{
		{[]string{"drain", "on", "--reason", "deploy v0.42"}, []string{"pause/1/deploy v0.42"}, true},
		{[]string{"drain", "off", "--reason", "deployed"}, nil, false},
		{[]string{"drain", "on", "--reason", "deploy v0.43"}, []string{"pause/1/deploy v0.43"}, true},
		{[]string{"halt", "on", "--reason", "runaway spend"}, []string{"pause/2/runaway spend"}, false},
		{[]string{"drain", "off", "--reason", "all clear"}, nil, false},
	} {
		l.seen = nil
		status, out, errOut := run(t, l, token, c.args...)
		if status != 0 || errOut != "" {
			t.Fatalf("faro %s: status %d, stderr %q", strings.Join(c.args, " "), status, errOut)
		}
		want(t, len(l.seen), 1)
		want(t, l.seen[0].method+" "+l.seen[0].path, "POST /v1/switches")
		if _, err := decodeAccepted(out); err != nil {
			t.Fatalf("faro %s printed %q: %v", strings.Join(c.args, " "), out, err)
		}
		want(t, strings.Join(listed(), "\n"), strings.Join(c.want, "\n"))
		want(t, draining(), any(c.draining))
	}

	for _, args := range [][]string{
		{"drain"}, {"drain", "on"}, {"drain", "maybe", "--reason", "x"}, {"drain", "on", "--reason", ""},
	} {
		l.seen = nil
		status, _, errOut := run(t, l, token, args...)
		if status != 2 || errOut == "" || len(l.seen) != 0 {
			t.Errorf("faro %s: status %d, stderr %q, %d requests; want a usage error sending nothing",
				strings.Join(args, " "), status, errOut, len(l.seen))
		}
	}
}
