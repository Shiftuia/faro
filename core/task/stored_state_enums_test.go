package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// storedStateFixtures drive a task to a state that holds the field a case breaks.
var storedStateFixtures = map[string]func(d *applyDriver){
	"running": func(d *applyDriver) { d.startedExecute() },
	"observed": func(d *applyDriver) {
		run := d.startedExecute()
		d.accept(d.observed(run, brokerRef("primary"), 1))
	},
	"retry waiting": func(d *applyDriver) {
		d.accept(d.endedFailed(d.startedExecute(), contract.FailureClassTransient, nil))
	},
	"failure gate": func(d *applyDriver) { d.accept(d.endedFailed(d.startedExecute(), contract.FailureClassAuth, nil)) },
	"stopping on cancel": func(d *applyDriver) {
		d.startedExecute()
		d.accept(d.cancelled())
	},
	"deliver waiting": func(d *applyDriver) { d.accept(d.endedWith(d.startedExecute(), testResult, researchDone())) },
	"done": func(d *applyDriver) {
		d.accept(d.endedWith(d.startedDeliver(), contract.OutputContractFaroDeliveryV2, deliveredBody()))
	},
}

// An unknown value of a closed enum, or a malformed key of an open vocabulary, anywhere in the stored state (not
// only the lifecycle states) fails any input closed: an error and the zero Output (INV-3).
func TestAnUnknownEnumValueAnywhereInTheStoredStateFailsClosed(t *testing.T) {
	run0 := func(s *State) *contract.StageRunRecord { return &s.Runs[0].Record }
	for _, tc := range []struct {
		fixture, what string
		edit          func(s *State)
	}{
		{"retry waiting", "run failure_class", func(s *State) { run0(s).FailureClass = ptr(contract.FailureClass("")) }},
		{"failure gate", "gate option effect", func(s *State) { s.Gates[0].Options[1].Effect = "explode" }},
		{"failure gate", "gate allowed actor", func(s *State) { s.Gates[0].AllowedActors[0] = "robot/admin" }},
		{"failure gate", "gate context source", func(s *State) { s.Gates[0].Context.Source = "oracle" }},
		{"failure gate", "gate context failure_class", func(s *State) {
			s.Gates[0].Context.FailureClass = ptr(contract.FailureClass("future class"))
		}},
		{"failure gate", "gate kind", func(s *State) { s.Gates[0].Kind = "approval" }},
		{"running", "task tier", func(s *State) { s.Task.Record.Spec.Tier = "XL" }},
		{"running", "task priority_class", func(s *State) { s.Task.Record.Spec.PriorityClass = "p9" }},
		{"running", "task source actor", func(s *State) { s.Task.Record.Source.Kind = "robot" }},
		{"running", "task repo kind", func(s *State) {
			s.Task.Record.Spec.Repos = []contract.TaskRepo{{RepoID: "second-brain", Kind: "mirror"}}
		}},
		{"running", "pending_intent", func(s *State) { s.Task.Record.PendingIntent = ptr(contract.PendingIntent("pause")) }},
		{"running", "route effort", func(s *State) { run0(s).Route.Effort = "" }},
		{"running", "route cli", func(s *State) { run0(s).Route.CLI = "unknown cli" }},
		{"running", "run kind", func(s *State) { run0(s).Kind = "review" }},
		{"stopping on cancel", "run stop_cause", func(s *State) { run0(s).StopCause = ptr(contract.StopCause("panic")) }},
		{"deliver waiting", "run routing_key", func(s *State) { run0(s).RoutingKey = ptr(contract.StageOutcome("may\tbe")) }},
		{"deliver waiting", "run result_schema", func(s *State) { run0(s).ResultSchema = ptr(contract.OutputContract("faro/other v1")) }},
		{"observed", "capacity status", func(s *State) { run0(s).Capacity.Status = "melted" }},
		{"observed", "capacity reason", func(s *State) { run0(s).Capacity.Reason = ptr(contract.BrokerReason("gremlins")) }},
		{"done", "outcome code", func(s *State) { s.Task.Record.Outcome.Code = "aban\x00doned" }},
	} {
		t.Run(tc.what, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			storedStateFixtures[tc.fixture](d)
			tc.edit(&d.state)
			d.failClosed(d.cancelled())
		})
	}
}
