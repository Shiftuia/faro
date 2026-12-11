package step10_test

// Retry with detail (task 8796) through the writer, the dispatcher, the container worker and its harvest on local
// Git: an invalid_output, permission_violation or harvest_refused end is retried once, fresh, and the retry's
// published job names what the end named in previous_failure_detail (and its prompt shows it); the retry refused
// the same way opens the one failure gate. Flows script the refused step twice. In this fake a repair on attempt 2 or
// later finds no transcript and starts a new session, so a test whose refusal follows a repair pins only the retry's
// job, not its end.

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// wantRetriedRefusal requires first and second, both failed(class) with no output or out ref, to be one stage's run and
// the ladder's retry of it, the second's published job carrying previous_failure class and a previous_failure_detail
// naming each of words, its prompt showing that detail, and the task behind the one failure gate the second opened.
func wantRetriedRefusal(t *testing.T, out returnOutcome, repo contract.ConfigReposElem, first, second contract.StageRunRecord,
	class contract.FailureClass, words ...string) {
	t.Helper()
	wantRetried(t, out.jobs, out.detail, repo, first, second, class, words...)
}

// wantRetried is wantRetriedRefusal over a flow's published jobs and the task's detail.
func wantRetried(t *testing.T, jobs map[contract.UUID]contract.Job, detail contract.TaskDetail, repo contract.ConfigReposElem,
	first, second contract.StageRunRecord, class contract.FailureClass, words ...string) {
	t.Helper()
	for _, run := range []contract.StageRunRecord{first, second} {
		if run.State != contract.StageRunStateFailed || optional(run.FailureClass) != string(class) || run.Output != nil {
			t.Fatalf("%s#%d %s(%s) with output %v, want failed(%s) with none", run.Stage, run.Attempt, run.State,
				optional(run.FailureClass), run.Output, class)
		}
		if got := refIn(t, repo.Path, outRefOf(run.ID)); got != "" {
			t.Errorf("the failed run %s#%d left its out ref at %s", run.Stage, run.Attempt, got)
		}
	}
	wantRetryNamed(t, jobs, first, second, class, words...)
	gates := detail.Gates
	if len(gates) != 1 || gates[0].Kind != contract.GateKindFailure || gates[0].StageRunID == nil ||
		*gates[0].StageRunID != second.ID {
		t.Fatalf("gates %+v, want one failure gate on the retry %s#%d", gates, second.Stage, second.Attempt)
	}
}

// wantRetryNamed requires second to be the ladder's fresh retry of first, whose published job carries previous_failure
// class and a previous_failure_detail naming each of words, and whose prompt shows them.
func wantRetryNamed(t *testing.T, jobs map[contract.UUID]contract.Job, first, second contract.StageRunRecord,
	class contract.FailureClass, words ...string) {
	t.Helper()
	if second.Stage != first.Stage || second.Attempt != first.Attempt+1 || second.ResumedFrom != nil {
		t.Fatalf("the retry is %s#%d resumed from %v, want a fresh %s#%d", second.Stage, second.Attempt,
			second.ResumedFrom, first.Stage, first.Attempt+1)
	}
	job, ok := jobs[second.ID]
	if !ok || job.Spec.Agent == nil {
		t.Fatalf("no published agent job for the retry %s#%d", second.Stage, second.Attempt)
	}
	in := job.Spec.Agent.Inputs
	if in.PreviousFailure == nil || *in.PreviousFailure != class || in.PreviousFailureDetail == nil {
		t.Fatalf("the retry's inputs previous_failure %v detail %v, want %s with its detail", in.PreviousFailure,
			in.PreviousFailureDetail, class)
	}
	prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))
	for _, word := range words {
		if !strings.Contains(*in.PreviousFailureDetail, word) {
			t.Errorf("the retry's previous_failure_detail %q does not name %q", *in.PreviousFailureDetail, word)
		}
		if !strings.Contains(prompt, word) {
			t.Errorf("the retry's prompt does not show %q from the failure detail", word)
		}
	}
}

// wantRefusedThenRetried requires the task's runs to be one run failed(class) with no output and the ladder's fresh
// retry of its stage waiting behind it, with no gate; it returns the refused run.
func wantRefusedThenRetried(t *testing.T, detail contract.TaskDetail, class contract.FailureClass) contract.StageRunRecord {
	t.Helper()
	runs := detail.StageRuns
	if len(runs) != 2 || runs[0].State != contract.StageRunStateFailed || optional(runs[0].FailureClass) != string(class) ||
		runs[0].Output != nil || runs[1].State != contract.StageRunStateWaiting || runs[1].Stage != runs[0].Stage ||
		runs[1].Attempt != runs[0].Attempt+1 || runs[1].ResumedFrom != nil {
		t.Fatalf("runs %q, want one failed(%s) with no output and its fresh retry waiting", ended(runs), class)
	}
	if len(detail.Gates) != 0 {
		t.Fatalf("gates %+v, want none: the ladder retries %s once", detail.Gates, class)
	}
	return runs[0]
}
