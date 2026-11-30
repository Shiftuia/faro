package step12_test

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/contract"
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
// when retry_after passes nothing is admitted.
func TestR1CancelDuringLimitBackoff(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	now := instant(epoch)
	clock := func() time.Time { return now }
	e := f.brokerEngine(clock, brokertest.NewFake("held"))
	writes := f.writes(e)
	h := f.reads(clock)
	resets := instant(epoch).Add(5 * time.Hour)

	task := submit(t, writes, "r1-limit")
	must(t, e.Schedule(t.Context()))
	run1, cmd, session := claimedJob(t, f, task)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	must(t, e.ReconcileCapacity(t.Context()))
	must(t, e.Submit(t.Context(), startedReport(t, f, task, run1, cmd, session)))
	now = instant(minute)
	must(t, e.Submit(t.Context(), limitEnd(t, task, run1, cmd, session, resets.Format(time.RFC3339Nano))))
	must(t, e.ReconcileCapacity(t.Context()))

	// Attempt 2 exists, waiting, with the retry time of the limit.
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
	now = instant(epoch).Add(time.Hour)
	must(t, e.Schedule(t.Context()))
	want(t, scalar[string](t, f.peer, "SELECT state FROM stage_runs WHERE id=?", run2), "waiting")

	commands := total(t, f, "outbox")
	cancel(t, writes, task, "r1-cancel")
	must(t, e.Schedule(t.Context()))

	want(t, total(t, f, "outbox"), commands) // the cancel of a waiting run sends no command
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

	// retry_after passes: still nothing is admitted or started for the task.
	now = resets.Add(time.Hour)
	must(t, e.Schedule(t.Context()))
	want(t, total(t, f, "outbox"), commands)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='stage_run.admitted' AND stage_run_id=?", run2), 0)
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", task), 2)
	events := read(t, h, "/v1/events?task="+string(task), schemaEvents)
	for _, it := range list(t, events["items"]) {
		if it.(object)["kind"] == "stage_run.admitted" && it.(object)["stage_run_id"] == any(string(run2)) {
			t.Fatalf("the cancelled attempt 2 was admitted: %v", it)
		}
	}
	want(t, read(t, h, "/v1/tasks/"+string(task), schemaTask)["task"].(object)["state"], any("cancelled"))
}
