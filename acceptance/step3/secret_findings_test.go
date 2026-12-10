package step3_test

// A secret_in_output end names its findings (file, line, rule) in its validator errors; core shows them on the
// failure gate it opens and hands them to the run that gate's answer creates, so the agent can remove the secret or
// reshape a false positive (seen 2026-12-10 on video-studio task 6340).

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// secretEnd is run's failed(secret_in_output) end whose validator errors carry findings, one error each.
func (d *devWorld) secretEnd(run contract.UUID, findings []contract.SecretFinding) task.Input {
	in := d.endedFail(run, contract.FailureClassSecretInOutput, d.sig(), nil)
	p := in.Payload.(contract.EventPayloadStageRunEnded)
	for _, f := range findings {
		p.Failure.ValidatorErrors = append(p.Failure.ValidatorErrors, contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{
			Path: f.File, Keyword: "secret", StartLine: ptr(f.StartLine), RuleID: ptr(f.RuleID)})
	}
	in.Payload = p
	return in
}

// fail starts run and ends it with in.
func (d *devWorld) fail(run contract.UUID, end func(contract.UUID) task.Input) {
	d.t.Helper()
	d.advance(time.Second)
	d.accept(d.started(run, d.newLeaseRef(run)))
	d.advance(time.Minute)
	d.accept(end(run))
}

// secretGate requires the task blocked on a retry-ladder failure gate on run's secret_in_output.
func secretGate(t *testing.T, d *devWorld, run contract.UUID) contract.GateRecord {
	t.Helper()
	g := d.openGate()
	if g == nil || g.Kind != contract.GateKindFailure || g.StageRunID == nil || *g.StageRunID != run ||
		g.Context.Source != contract.ContextSourceRetryLadder || g.Context.FailureClass == nil ||
		*g.Context.FailureClass != contract.FailureClassSecretInOutput {
		t.Fatalf("open gate %+v, want a retry_ladder failure gate on run %s's secret_in_output\nhistory:\n%s",
			g, run, strings.Join(d.log, "\n"))
	}
	return *g
}

func TestSecretFindingsReachTheGateAndTheRetriedRun(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests := d.submit()
	d.admit(tests)
	file := "studio/tests/fixtures/faro-v0.44.0/SOURCE.json"
	findings := []contract.SecretFinding{
		{File: "", StartLine: 3, RuleID: "private-key"},
		{File: file, StartLine: 8, RuleID: "generic-api-key"},
		{File: file, StartLine: 9, RuleID: "generic-api-key"},
	}
	d.fail(tests, func(run contract.UUID) task.Input { return d.secretEnd(run, findings) })

	g := secretGate(t, d, tests)
	if !slices.Equal(g.Context.SecretFindings, findings) {
		t.Errorf("gate context findings %+v, want %+v", g.Context.SecretFindings, findings)
	}
	for _, f := range findings[1:] {
		if at := f.File + ":" + strconv.Itoa(f.StartLine); !strings.Contains(g.Question, at) {
			t.Errorf("gate question %q does not name %s", g.Question, at)
		}
	}
	for _, rule := range []string{"private-key", "generic-api-key"} {
		if !strings.Contains(g.Question, rule) {
			t.Errorf("gate question %q does not name the rule %s", g.Question, rule)
		}
	}

	retried := d.retryGate("write_tests")
	job := d.admit(retried)
	in := job.Spec.Agent.Inputs
	if in.GateAnswer == nil || in.GateAnswer.Option != "retry" {
		t.Fatalf("retried job's gate answer %+v, want retry", in.GateAnswer)
	}
	if !slices.Equal(in.SecretFindings, findings) {
		t.Errorf("retried job's secret findings %+v, want the gate's %+v", in.SecretFindings, findings)
	}

	// The findings belong to the gate that named them: a later gate on another failure hands its run none.
	d.fail(retried, func(run contract.UUID) task.Input {
		return d.endedFail(run, contract.FailureClassProtocolError, d.sig(), nil)
	})
	if g := d.openGate(); g == nil || len(g.Context.SecretFindings) != 0 {
		t.Fatalf("open gate %+v, want a failure gate naming no secret finding", g)
	}
	again := d.admit(d.retryGate("write_tests"))
	if got := again.Spec.Agent.Inputs.SecretFindings; got != nil {
		t.Errorf("the run after a protocol_error gate carries secret findings %+v, want none", got)
	}
}

// A failure with no finding in its validator errors (a scanner verdict from before findings) opens the same gate
// with none, and its retried run carries none.
func TestSecretGateWithoutFindingsNamesNone(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests := d.submit()
	d.admit(tests)
	d.fail(tests, func(run contract.UUID) task.Input {
		in := d.endedFail(run, contract.FailureClassSecretInOutput, d.sig(), nil)
		p := in.Payload.(contract.EventPayloadStageRunEnded)
		p.Failure.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Path: "", Keyword: "secret"}}
		in.Payload = p
		return in
	})
	if g := secretGate(t, d, tests); g.Context.SecretFindings != nil {
		t.Errorf("gate context findings %+v, want none", g.Context.SecretFindings)
	}
	if got := d.admit(d.retryGate("write_tests")).Spec.Agent.Inputs.SecretFindings; got != nil {
		t.Errorf("retried job's secret findings %+v, want none", got)
	}
}

// A tree full of findings keeps the gate and the job bounded: the first 50 in the end's order, and a question
// within its 4000 characters that still names the first.
func TestSecretFindingsAreBoundedOnTheGateAndTheJob(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests := d.submit()
	d.admit(tests)
	dir := strings.Repeat("deeply/nested/fixture/", 20)
	findings := make([]contract.SecretFinding, 60)
	for i := range findings {
		findings[i] = contract.SecretFinding{File: dir + "keys" + strconv.Itoa(100+i) + ".json", StartLine: i + 1,
			RuleID: "generic-api-key"}
	}
	d.fail(tests, func(run contract.UUID) task.Input { return d.secretEnd(run, findings) })

	g := secretGate(t, d, tests)
	if !slices.Equal(g.Context.SecretFindings, findings[:50]) {
		t.Errorf("gate context holds %d findings, want the first 50 of 60 in order", len(g.Context.SecretFindings))
	}
	if n := len([]rune(g.Question)); n > 4000 {
		t.Errorf("gate question has %d characters, more than 4000", n)
	}
	if first := findings[0].File + ":1"; !strings.Contains(g.Question, first) {
		t.Errorf("gate question %q does not name the first finding %s", g.Question, first)
	}
	job := d.admit(d.retryGate("write_tests"))
	if !slices.Equal(job.Spec.Agent.Inputs.SecretFindings, findings[:50]) {
		t.Errorf("retried job holds %d findings, want the gate's 50", len(job.Spec.Agent.Inputs.SecretFindings))
	}
}
