package step12_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

func sameInstant(t *testing.T, got any, expected time.Time) {
	t.Helper()
	s, ok := got.(string)
	if !ok {
		t.Fatalf("%v is not a timestamp", got)
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	must(t, err)
	if !parsed.Equal(expected) {
		t.Fatalf("timestamp %s, want %s", s, expected.Format(time.RFC3339Nano))
	}
}

// TestR1CancelDuringLimitBackoff pins AC-10 and scenario R-1 through the read
// API: after a limit failure attempt 2 waits with retry_after = resets_at and
// the queue and the task say retry_backoff until then; a cancel stops that run
// at once with no command, the task is cancelled and leaves the queue; and
// at retry_after only the uncancelled control admits its retry.
func TestR1CancelDuringLimitBackoff(t *testing.T) {
	t.Run("cancelled", func(t *testing.T) { exerciseLimitBackoff(t, true) })
	t.Run("uncancelled control", func(t *testing.T) { exerciseLimitBackoff(t, false) })
}

func exerciseLimitBackoff(t *testing.T, cancelRetry bool) {
	t.Helper()
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, shipped.WorkTypes(t))
	now := instant(epoch)
	clock := func() time.Time { return now }
	e := f.brokerEngine(clock, brokertest.NewFake("held"))
	writes := f.writes(e)
	h := f.reads(clock)
	resets := instant(epoch).Add(5 * time.Hour)

	task, run1 := enterLimitBackoff(t, f, e, &now, resets)
	run2 := scalar[contract.UUID](t, f.peer, "SELECT id FROM stage_runs WHERE task_id=? AND attempt=2", task)
	detail := read(t, h, "/v1/tasks/"+string(task), schemaTask)
	want(t, detail["task"].(object)["state"], any("running"))
	second := find(t, detail["stage_runs"], "id", string(run2))
	want(t, second["state"], any("waiting"))
	want(t, integer(t, second["attempt"]), 2)
	sameInstant(t, second["retry_after"], resets)
	want(t, second["resumed_from"], any(string(run1)))
	first := find(t, detail["stage_runs"], "id", string(run1))
	want(t, first["failure_class"], any("limit"))
	for _, ws := range [][]object{waitsOf(t, detail, "waits"), waitsOf(t, find(t, read(t, h, "/v1/queue", schemaQueue)["stage_runs"], "stage_run_id", string(run2)), "waits")} {
		want(t, len(ws), 1)
		want(t, ws[0]["kind"], any("retry_backoff"))
		sameInstant(t, ws[0]["until"], resets)
	}
	queued := find(t, read(t, h, "/v1/queue", schemaQueue)["stage_runs"], "stage_run_id", string(run2))
	want(t, queued["state"], any("waiting"))
	want(t, integer(t, queued["running_s"]), 0)
	// Nothing is admitted before retry_after, however often the engine looks.
	now = resets.Add(-time.Nanosecond)
	must(t, e.Schedule(t.Context()))
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run2), "waiting")

	// The run's own commands: the cancel's task_ended notification is no command of the run.
	runCommands := func() int {
		return scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind <> 'send_notification'")
	}
	commands := runCommands()
	if cancelRetry {
		cancel(t, writes, task, "r1-cancel")
		want(t, runCommands(), commands)
		want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "cancelled")
		want(t, scalar[string](t, f.peer, "SELECT state||'/'||stop_cause FROM stage_runs WHERE id=?", run2), "stopped/cancel")
		detail = read(t, h, "/v1/tasks/"+string(task), schemaTask)
		want(t, detail["task"].(object)["state"], any("cancelled"))
		want(t, detail["task"].(object)["outcome"].(object)["code"], any("cancelled"))
		second = find(t, detail["stage_runs"], "id", string(run2))
		want(t, second["state"], any("stopped"))
		want(t, second["stop_cause"], any("cancel"))
		want(t, encoded(t, detail["waits"]), "[]")
		q := read(t, h, "/v1/queue", schemaQueue)
		want(t, encoded(t, q["tasks"]), "[]")
		want(t, encoded(t, q["stage_runs"]), "[]")
		cancelled := read(t, h, "/v1/tasks?state=cancelled", schemaTaskList)
		want(t, len(summaries(t, cancelled)), 1)
	}

	now = resets
	must(t, e.Schedule(t.Context()))
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 2)
	starts := scalar[int](t, f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job' AND stage_run_id=?", run2)
	events := read(t, h, "/v1/events?task="+string(task), schemaEvents)
	var admissions []object
	for _, it := range list(t, events["items"]) {
		event := it.(object)
		if event["kind"] == "stage_run.admitted" && event["stage_run_id"] == any(string(run2)) {
			admissions = append(admissions, event)
		}
	}
	if cancelRetry {
		want(t, runCommands(), commands)
		want(t, starts, 0)
		want(t, len(admissions), 0)
		want(t, read(t, h, "/v1/tasks/"+string(task), schemaTask)["task"].(object)["state"], any("cancelled"))
	} else {
		want(t, starts, 1)
		want(t, len(admissions), 1)
		sameInstant(t, admissions[0]["ts"], resets)
		want(t, read(t, h, "/v1/stage-runs/"+string(run2), schemaStageRun)["state"], any("starting"))
	}
}

func enterLimitBackoff(t *testing.T, f *fixture, e *engine.Engine, now *time.Time, resets time.Time) (task, run contract.UUID) {
	t.Helper()
	task = submit(t, f.writes(e), "r1-limit")
	must(t, e.Schedule(t.Context()))
	run, cmd, session := claimedJob(t, f, task)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Submit(t.Context(), startedReport(t, f, task, run, cmd, session)))
	*now = instant(minute)
	must(t, e.Submit(t.Context(), limitEnd(t, task, run, cmd, session, resets.Format(time.RFC3339Nano))))
	must(t, e.ReconcileCapacity(t.Context()))
	return task, run
}
