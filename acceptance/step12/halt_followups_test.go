package step12_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// haltStopped halts the rig's running run and plays its stop to the end, leaving the halt on.
func (r *haltRig) haltStopped(t *testing.T) {
	t.Helper()
	r.setPause(t, "halt-on", 2)
	stop, _, _ := r.stopCommand(t)
	r.stopEnds(t, stop)
}

// startRun claims run's start_job, as dispatch does, and reports the run started now; it becomes the rig's run.
func (r *haltRig) startRun(t *testing.T, run contract.UUID) {
	t.Helper()
	cmd, session, _ := admittedJob(t, r.f, run)
	claimed, err := r.e.ClaimCommandAttempt(t.Context(), string(cmd), 0, string(r.ts()))
	must(t, err)
	want(t, claimed, int64(1))
	must(t, r.e.ReconcileCapacity(t.Context()))
	started := startedReport(t, r.f, r.task, run, cmd, session)
	started.Ts = r.ts()
	must(t, r.e.Submit(t.Context(), started))
	want(t, scalar[string](t, r.f.peer, "SELECT state FROM stage_runs WHERE id=?", run), "running")
	r.run, r.cmd, r.session = run, cmd, session
}

// failTransient ends the rig's running run now with a transient failure (an overloaded API) and lets the writer
// schedule. Each run's failure carries its own signature, so two of them in a row are a streak, not the same-failure
// breaker's repeat.
func (r *haltRig) failTransient(t *testing.T) {
	t.Helper()
	end := limitEnd(t, r.task, r.run, r.cmd, r.session, gateTime)
	end.Ts = r.ts()
	i := end.Payload["invocations"].([]any)[0].(object)
	i["started_at"], i["ended_at"] = string(r.ts()), string(r.ts())
	failure := end.Payload["failure"].(object)
	failure["class"], failure["resets_at"], failure["error_code"], failure["http_status"] = "transient", nil, "overloaded_error", 529
	failure["signature"] = strings.Repeat(strings.ReplaceAll(string(r.run), "-", ""), 2)
	must(t, r.e.Submit(t.Context(), end))
	must(t, r.e.ReconcileCapacity(t.Context()))
	must(t, r.e.Schedule(t.Context()))
}

// retryWaits requires attempt n of execute to be waiting for its retry until step's transient backoff from now.
func (r *haltRig) retryWaits(t *testing.T, n, step int) contract.UUID {
	t.Helper()
	run, state, _, _ := attempt(t, r.f, r.task, n)
	want(t, state, "waiting")
	backoff := time.Duration(r.f.cfg.Retry.TransientBackoffS[step]) * time.Second
	want(t, scalar[string](t, r.f.peer, "SELECT retry_after FROM stage_runs WHERE id=?", run),
		r.now.Add(backoff).UTC().Format("2006-01-02T15:04:05.000000000Z"))
	return run
}

// stateCauses are the task's state changes in order, each as from>to/cause.
func (r *haltRig) stateCauses(t *testing.T) []string {
	t.Helper()
	return rowsOf(t, r.f.peer, `SELECT coalesce(json_extract(payload_json,'$.from'),'')||'>'||json_extract(payload_json,'$.to')||'/'||
		json_extract(payload_json,'$.cause') FROM events WHERE kind='task.state_changed' AND task_id=? ORDER BY seq`, r.task)
}

// Task 1526. The halted run's task goes back to queued recorded with the cause halted, not claimed; the claim that
// resumes the stage once the halt clears is recorded claimed as every claim is.
func TestHaltedRequeueRecordsTheHaltedCause(t *testing.T) {
	r := newHaltRig(t)
	r.now = instant(minute)
	r.haltStopped(t)
	r.requeued(t)
	want(t, strings.Join(r.stateCauses(t), " "), ">queued/submitted queued>running/claimed running>queued/halted")

	r.setPause(t, "halt-off", 0)
	r.resumedFresh(t)
	want(t, strings.Join(r.stateCauses(t), " "),
		">queued/submitted queued>running/claimed running>queued/halted queued>running/claimed")
}

// Task 1526. A halt between two transient failures of a stage neither ends nor restarts their streak: the failure
// after it takes the backoff step after the one before it, as if the halted run had never been.
func TestHaltedRunKeepsTheFailureStreak(t *testing.T) {
	r := newHaltRig(t)
	if len(r.f.cfg.Retry.TransientBackoffS) < 2 {
		t.Fatal("the shipped config needs two transient backoff steps for this test")
	}
	r.now = instant(minute)
	r.failTransient(t)
	retry := r.retryWaits(t, 2, 0)

	// The retry comes due, starts and is halted while it runs.
	r.now = r.now.Add(time.Duration(r.f.cfg.Retry.TransientBackoffS[0]+1) * time.Second)
	must(t, r.e.Schedule(t.Context()))
	r.startRun(t, retry)
	r.haltStopped(t)
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||coalesce(stop_cause,'')||'/'||coalesce(failure_class,'') FROM stage_runs WHERE id=?", retry),
		"stopped/halted/")

	r.now = r.now.Add(time.Hour)
	r.setPause(t, "halt-off", 0)
	fresh, state, _, _ := attempt(t, r.f, r.task, 3)
	want(t, state, "starting")
	r.startRun(t, fresh)
	r.failTransient(t)
	r.retryWaits(t, 4, 1)
}

// Task 1526. While the halt holds, the task page labels the halted run halted (amber), not cancelled: its task is
// queued, not ended; once the halt clears and the stage runs again it is still halted beside the running attempt.
func TestUITaskPageLabelsAHaltedRunHalted(t *testing.T) {
	r := newHaltRig(t)
	r.now = instant(minute)
	r.haltStopped(t)
	verdicts := func() []string {
		t.Helper()
		body := page(t, r.f.screen(func() time.Time { return r.now }), "/ui/tasks/"+string(r.task), http.StatusOK)
		var words []string
		for i, row := range historyRows(t, body) {
			v := verdictOf(t, row)
			words = append(words, verdictWord(v))
			if i == 0 && !startOf(t, v).hasClass("verdict-amber") {
				t.Errorf("the halted run's verdict is not amber: %s", v)
			}
		}
		return words
	}
	want(t, strings.Join(verdicts(), " "), "halted")

	r.setPause(t, "halt-off", 0)
	r.resumedFresh(t)
	want(t, strings.Join(verdicts(), " "), "halted running")
}

// Task 1526. `faro cli off <cli>` without --reason switches the cli off with a default reason (one POST, the
// switch listed with a non-empty reason), as `cli on` already does; an explicitly empty --reason is still a usage
// error.
func TestCLIOffWithoutReasonRecordsADefault(t *testing.T) {
	f := switchesFixture(t)
	reads := f.reads(at(minute))
	l := &loopback{h: writeAndRead{w: f.writes(f.engine(at(epoch))), r: reads}}
	status, out, errOut := run(t, l, token, "cli", "off", "codex")
	if status != 0 || errOut != "" {
		t.Fatalf("faro cli off codex: status %d, stderr %q", status, errOut)
	}
	want(t, len(l.seen), 1)
	want(t, l.seen[0].method+" "+l.seen[0].path, "POST /v1/switches")
	if _, err := decodeAccepted(out); err != nil {
		t.Fatalf("faro cli off codex printed %q: %v", out, err)
	}
	switches := list(t, read(t, reads, "/v1/switches", schemaSwitches)["switches"])
	want(t, len(switches), 1)
	s := switches[0].(object)
	want(t, s["kind"].(string)+"/"+s["subject"].(string)+"/"+encoded(t, s["value"]), "cli_off/codex/1")
	if reason, _ := s["reason"].(string); strings.TrimSpace(reason) == "" {
		t.Errorf("cli off without --reason recorded reason %q, want a default", reason)
	}
}
