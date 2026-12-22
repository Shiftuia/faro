package step3_test

// Retry with detail (task 8796): the ladder retries an agent-correctable end (invalid_output, permission_violation,
// harvest_refused) once, fresh, and the retry's job carries what that end named as previous_failure_detail beside
// previous_failure, within 1000 characters, so the agent can correct it. A second end of the class at the stage opens
// the failure gate; the breaker still gates the same signature twice in a row. The failed run keeps the detail as its
// failure_detail.

import (
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// vErr is one validator error of a failed end.
func vErr(path, keyword string) contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	return contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Path: path, Keyword: keyword}
}

// endedFailNaming is run's failed(class) end with signature sig whose validator errors are errs, in order.
func (w *world) endedFailNaming(run contract.UUID, class contract.FailureClass, sig contract.SHA256,
	errs ...contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) task.Input {
	in := w.endedFail(run, class, sig, nil)
	p := in.Payload.(contract.EventPayloadStageRunEnded)
	p.Failure.ValidatorErrors = append(p.Failure.ValidatorErrors, errs...)
	in.Payload = p
	return in
}

// startRetry admits and starts the waiting run id, returning its start job.
func (w *world) startRetry(id contract.UUID) contract.Job {
	w.t.Helper()
	w.advance(time.Second)
	job := startJob(w.t, w.accept(w.admitted(id, false)))
	w.advance(time.Second)
	w.accept(w.started(id, w.newLeaseRef(id)))
	w.advance(time.Minute)
	return job
}

// wantDetail requires job to carry previous_failure class and a previous_failure_detail of at most 1000 characters
// naming each of words, and returns the detail.
func wantDetail(t *testing.T, job contract.Job, class contract.FailureClass, words ...string) string {
	t.Helper()
	in := job.Spec.Agent.Inputs
	if in.PreviousFailure == nil || *in.PreviousFailure != class {
		t.Fatalf("retried job's previous_failure %v, want %s", in.PreviousFailure, class)
	}
	if in.PreviousFailureDetail == nil || *in.PreviousFailureDetail == "" {
		t.Fatalf("retried job after %s carries no previous_failure_detail", class)
	}
	detail := *in.PreviousFailureDetail
	if n := utf8.RuneCountInString(detail); n > 1000 {
		t.Fatalf("previous_failure_detail has %d characters, more than 1000", n)
	}
	for _, word := range words {
		if !strings.Contains(detail, word) {
			t.Errorf("previous_failure_detail %q does not name %q", detail, word)
		}
	}
	return detail
}

// wantRunDetail requires the failed run id to keep detail as its failure_detail.
func wantRunDetail(t *testing.T, w *world, id contract.UUID, detail string) {
	t.Helper()
	if got := w.run(id).FailureDetail; got == nil || *got != detail {
		t.Errorf("failed run's failure_detail %v, want %q", got, detail)
	}
}

// An unfit result the worker judged is retried once, its validator errors in the next job; the same signature again
// opens the failure gate.
func TestInvalidOutputIsRetriedOnceWithItsValidatorErrors(t *testing.T) {
	w := newWorld(t)
	r := w.toRunning()
	sig := w.sig()
	errs := []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{
		vErr("/status", "enum"), vErr("/question/options/0/id", "pattern")}
	in := w.endedFailNaming(r, contract.FailureClassInvalidOutput, sig, errs...)
	in.Payload.(contract.EventPayloadStageRunEnded).Failure.Detail = ptr("lower priority CLI message")
	res := w.accept(in)
	next := mustRetry(t, w, res, r, contract.FailureClassInvalidOutput, retryWant{attempt: 2})
	job := w.startRetry(next)
	detail := wantDetail(t, job, contract.FailureClassInvalidOutput, "/status", "enum", "/question/options/0/id", "pattern")
	wantRunDetail(t, w, r, detail)
	if strings.Contains(detail, "lower priority CLI message") {
		t.Error("validator errors should be the only correction sent to the agent")
	}

	res = w.accept(w.endedFailNaming(next, contract.FailureClassInvalidOutput, sig, errs...))
	mustFailureGate(t, w, res, next, contract.FailureClassInvalidOutput, sig)
}

// A result core itself finds unfit (a routing key without an edge) carries no signature, so no breaker can stop its
// repeat: it is retried once with a detail, and its second end at the stage opens the gate.
func TestCoreJudgedInvalidOutputIsRetriedOnceThenGates(t *testing.T) {
	w := newWorld(t)
	r := w.toRunning()
	unfit := func() map[string]any {
		body := researchBody(false)
		body["status"] = "maybe"
		return body
	}
	res := w.accept(w.endedWith(r, shipped.ResearchSchema, "maybe", unfit()))
	next := mustRetry(t, w, res, r, contract.FailureClassInvalidOutput, retryWant{attempt: 2})
	wantDetail(t, w.startRetry(next), contract.FailureClassInvalidOutput)

	res = w.accept(w.endedWith(next, shipped.ResearchSchema, "maybe", unfit()))
	mustFailureGateNoSignature(t, w, res, next, contract.FailureClassInvalidOutput)
}

// A refused change to an oracle path (contracts/, tools/) is retried once naming the path; a second refusal at the
// stage, another path and signature included, opens the gate.
func TestPermissionViolationOnAContractIsRetriedOnceNamingThePath(t *testing.T) {
	w := newWorld(t)
	r := w.toRunning()
	res := w.accept(w.endedFailNaming(r, contract.FailureClassPermissionViolation, w.sig(),
		vErr("contracts/job.v1.json", "protected")))
	next := mustRetry(t, w, res, r, contract.FailureClassPermissionViolation, retryWant{attempt: 2})
	detail := wantDetail(t, w.startRetry(next), contract.FailureClassPermissionViolation, "contracts/job.v1.json")
	wantRunDetail(t, w, r, detail)

	sig := w.sig()
	res = w.accept(w.endedFailNaming(next, contract.FailureClassPermissionViolation, sig,
		vErr("tools/archcheck/main.go", "protected")))
	mustFailureGate(t, w, res, next, contract.FailureClassPermissionViolation, sig)
}

// A refused harvest is retried once with the refusal's reason and the path it names, for each reason the harvest
// gives; the same refusal again opens the gate.
func TestHarvestRefusalIsRetriedOnceWithItsReason(t *testing.T) {
	for _, tc := range []struct{ reason, path string }{
		{"limit", ""}, {"gitlink", "vendor/lib"}, {"no_change", ""},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			w := newWorld(t)
			r := w.toRunning()
			sig := w.sig()
			res := w.accept(w.endedFailNaming(r, contract.FailureClassHarvestRefused, sig, vErr(tc.path, tc.reason)))
			next := mustRetry(t, w, res, r, contract.FailureClassHarvestRefused, retryWant{attempt: 2})
			words := []string{tc.reason}
			if tc.path != "" {
				words = append(words, tc.path)
			}
			wantDetail(t, w.startRetry(next), contract.FailureClassHarvestRefused, words...)

			res = w.accept(w.endedFailNaming(next, contract.FailureClassHarvestRefused, sig, vErr(tc.path, tc.reason)))
			mustFailureGate(t, w, res, next, contract.FailureClassHarvestRefused, sig)
		})
	}
}

// An end naming far more than fits keeps the detail within 1000 characters on the job and the run, starting with
// the first error it named.
func TestFailureDetailIsCutTo1000Characters(t *testing.T) {
	w := newWorld(t)
	r := w.toRunning()
	errs := make([]contract.EventPayloadStageRunEndedFailureValidatorErrorsElem, 200)
	for i := range errs {
		errs[i] = vErr("/found/"+strconv.Itoa(i)+"/brief/"+strings.Repeat("deeply_nested_member/", 4), "maxLength")
	}
	res := w.accept(w.endedFailNaming(r, contract.FailureClassInvalidOutput, w.sig(), errs...))
	next := mustRetry(t, w, res, r, contract.FailureClassInvalidOutput, retryWant{attempt: 2})
	detail := wantDetail(t, w.startRetry(next), contract.FailureClassInvalidOutput, "/found/0/brief/", "maxLength")
	if n := utf8.RuneCountInString(*w.run(r).FailureDetail); n > 1000 {
		t.Errorf("failed run's failure_detail has %d characters, more than 1000", n)
	}
	wantRunDetail(t, w, r, detail)
}

// The detail belongs to the end that named it: a retry after any other class carries none, even right after a
// detailed retry.
func TestARetryAfterAnotherClassCarriesNoDetail(t *testing.T) {
	w := newWorld(t)
	r := w.toRunning()
	res := w.accept(w.endedFailNaming(r, contract.FailureClassInvalidOutput, w.sig(), vErr("/status", "enum")))
	next := mustRetry(t, w, res, r, contract.FailureClassInvalidOutput, retryWant{attempt: 2})
	w.startRetry(next)

	res = w.accept(w.endedFail(next, contract.FailureClassTransient, w.sig(), nil))
	third := mustRetry(t, w, res, next, contract.FailureClassTransient,
		retryWant{attempt: 3, retryAfter: dur(60 * time.Second), anyResume: true})
	if ra := w.run(third).RetryAfter; ra != nil {
		w.now = parseTS(t, *ra)
	}
	job := w.startRetry(third)
	if in := job.Spec.Agent.Inputs; in.PreviousFailureDetail != nil {
		t.Errorf("the retry after a transient end carries previous_failure_detail %q, want none", *in.PreviousFailureDetail)
	}
	if got := w.run(next).FailureDetail; got == nil || !strings.Contains(*got, "transient") {
		t.Error("a legacy transient end must still identify its class on the run")
	}
}

// A reader gets the diagnosis even when the next agent must not see it.
func TestEveryFailureKeepsItsReasonAndOnlyCorrectableRetriesReceiveIt(t *testing.T) {
	for _, class := range allFailureClasses(t) {
		t.Run(string(class), func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			sig := w.sig()
			var reset *time.Time
			if class == contract.FailureClassLimit {
				reset = ptr(w.now.Add(time.Hour))
			}
			in := w.endedFail(run, class, sig, reset)
			reason := "diagnosis for " + string(class)
			in.Payload.(contract.EventPayloadStageRunEnded).Failure.Detail = &reason
			w.accept(in)
			mustStoredFailure(t, w, run, class, &sig)
			wantRunDetail(t, w, run, reason)
			next := w.last()
			if next == run {
				return
			}
			if at := w.run(next).RetryAfter; at != nil {
				w.now = parseTS(t, *at)
			}
			job := w.startRetry(next)
			if class == contract.FailureClassInvalidOutput || class == contract.FailureClassPermissionViolation ||
				class == contract.FailureClassHarvestRefused {
				wantDetail(t, job, class, reason)
			} else if job.Spec.Agent.Inputs.PreviousFailureDetail != nil {
				t.Errorf("a retry after %s received the run's private diagnosis", class)
			}
		})
	}
}

func TestLegacyFailureWithoutDetailKeepsItsTypedFacts(t *testing.T) {
	w := newWorld(t)
	run := w.toRunning()
	in := w.endedFail(run, contract.FailureClassProtocolError, w.sig(), nil)
	f := in.Payload.(contract.EventPayloadStageRunEnded).Failure
	f.ErrorCode, f.HTTPStatus, f.ExitCode = ptr("NOT_FOUND"), ptr(404), ptr(contract.Int64(3))
	w.accept(in)
	detail := w.run(run).FailureDetail
	for _, fact := range []string{"protocol_error", "NOT_FOUND", "404", "3"} {
		if detail == nil || !strings.Contains(*detail, fact) {
			t.Errorf("legacy failure detail omits %q", fact)
		}
	}
}

func TestInvalidTranscriptRecordsWhyCoreRejectedTheEnd(t *testing.T) {
	w := newWorld(t)
	run := w.toRunning()
	in := w.endedOK(run, contract.StageOutcomeDone)
	end := in.Payload.(contract.EventPayloadStageRunEnded)
	end.Transcript = &contract.TranscriptRef{Path: "/work/transcript", SHA256: w.sig(), Bytes: 10, OffsetStart: 8, OffsetEnd: 4}
	in.Payload = end
	w.accept(in)
	mustStoredFailure(t, w, run, contract.FailureClassProtocolError, nil)
	if d := w.run(run).FailureDetail; d == nil || strings.TrimSpace(*d) == "" {
		t.Error("core recorded no reason for rejecting the terminal metadata")
	}
}
