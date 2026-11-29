package kfix_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// startedAgentJob returns the execute start_job job for a task whose spec carries the given acceptance slice,
// together with the fixture so the caller can inspect the task's own slice afterwards.
func startedAgentJob(t *testing.T, acceptance []contract.AcceptanceItem) (*taskFixture, contract.Job) {
	t.Helper()
	f := newTaskFixture(t)
	// A direct typed caller: the stored spec is set after submission, so nothing on the engine path repairs it.
	f.state.Task.Record.Spec.Acceptance = acceptance
	f.claim()
	return f, f.admit()
}

func acceptanceWire(t *testing.T, job contract.Job) (raw any, present bool) {
	t.Helper()
	wire := readJSON[map[string]any](t, jsonBytes(t, job))
	task, ok := field(wire, "spec", "agent", "task").(map[string]any)
	if !ok {
		t.Fatalf("job has no spec.agent.task: %s", jsonBytes(t, job))
	}
	raw, present = task["acceptance"]
	return raw, present
}

// AC-2: a nil acceptance slice marshals as [] (not null) and the job decodes as faro/job.v1.
func TestStartJobNilAcceptanceIsEmptyArray(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   []contract.AcceptanceItem
	}{
		{"nil", nil},
		{"empty non-nil", []contract.AcceptanceItem{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, job := startedAgentJob(t, tc.in)
			if job.Spec.Type != contract.JobSpecTypeAgent {
				t.Fatalf("job spec type = %s, want agent", job.Spec.Type)
			}
			raw, present := acceptanceWire(t, job)
			if !present {
				t.Fatal("agent.task.acceptance is absent from the job")
			}
			list, isList := raw.([]any)
			if !isList || len(list) != 0 {
				t.Errorf("agent.task.acceptance = %#v, want []", raw)
			}
			if strings.Contains(string(jsonBytes(t, job.Spec.Agent.Task)), `"acceptance":null`) {
				t.Errorf("task marshals acceptance as null: %s", jsonBytes(t, job.Spec.Agent.Task))
			}
			if _, err := decode.DecodeWithLimit("faro/job.v1", jsonBytes(t, job), 0); err != nil {
				t.Errorf("job does not decode as faro/job.v1: %v\n%s", err, jsonBytes(t, job))
			}
			// Before-state oracle: the task's own spec is not rewritten by building the command.
			if tc.in == nil && f.state.Task.Record.Spec.Acceptance != nil {
				t.Errorf("task spec acceptance changed from nil to %#v", f.state.Task.Record.Spec.Acceptance)
			}
		})
	}
}

// AC-2: a non-empty slice is copied unchanged and the job does not alias the task's slice.
func TestStartJobAcceptanceCopiedWithoutAliasing(t *testing.T) {
	want := []contract.AcceptanceItem{{N: 1, Text: "first"}, {N: 2, Text: "second"}, {N: 3, Text: "third"}}
	in := append([]contract.AcceptanceItem(nil), want...)
	f, job := startedAgentJob(t, in)

	got := job.Spec.Agent.Task.Acceptance
	equal(t, "job acceptance", got, want)
	if _, err := decode.DecodeWithLimit("faro/job.v1", jsonBytes(t, job), 0); err != nil {
		t.Errorf("job does not decode as faro/job.v1: %v", err)
	}

	got[0].Text = "mutated through the job"
	equal(t, "task spec after mutating the job", f.state.Task.Record.Spec.Acceptance, want)
	equal(t, "caller slice after mutating the job", in, want)

	job2Source := f.state.Task.Record.Spec.Acceptance
	job2Source[1].Text = "mutated through the task"
	equal(t, "job after mutating the task", got[1].Text, "second")
}
