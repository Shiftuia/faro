package task

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// Under decision_auto_default an agent may default to the fixed stopping option without offering it: the gate
// offers the agent's options and that one, and faro alone answers it, at the deadline and not a nanosecond before,
// closing it by timeout and cancelling the task with no successor run.
func TestAStoppingDecisionDefaultAppliesByTimeoutAtTheDeadline(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, true))
	run := d.startedExecute()
	end := d.endedWith(run, testResult, blockedQuestion("cancel", [2]string{"go", "Go"}))
	d.accept(end)
	gate := d.state.Gates[0]
	ended, err := parseUTC(end.Event.Ts)
	if err != nil {
		t.Fatal(err)
	}
	deadline := ended.Add(time.Duration(d.env.Config.Gates.DeadlineS.Decision) * time.Second)
	effects := optionEffects(gate.Options)
	if gate.Kind != contract.GateKindDecision || gate.DefaultOption != "cancel" || gate.Deadline == nil ||
		*gate.Deadline != formatUTC(deadline) || len(effects) != 2 ||
		effects["go"] != contract.GateEffectResume || effects["cancel"] != contract.GateEffectCancel {
		t.Fatalf("gate %+v; want a decision offering go and cancel, defaulting to cancel at %s", gate, formatUTC(deadline))
	}
	timeout := func() Input {
		return d.input(contract.EventKindGateAnswered, nil, driverSystem, contract.EventPayloadGateAnswered{GateID: gate.ID, Option: "cancel"})
	}
	d.now = deadline.Add(-time.Nanosecond)
	d.reject(timeout(), contract.RejectReasonNotAllowedActor)
	d.now = deadline
	out := d.accept(timeout())
	var byTimeout bool
	for _, ev := range out.Derived {
		if p, ok := ev.Payload.(contract.EventPayloadGateClosed); ok {
			byTimeout = p.ByTimeout
		}
		if _, ok := ev.Payload.(contract.EventPayloadStageRunCreated); ok {
			t.Fatal("the stopping default created a successor run")
		}
	}
	if !byTimeout || d.state.Task.Record.State != contract.TaskStateCancelled {
		t.Fatalf("task %s, gate closed by timeout %v; want cancelled by timeout", d.state.Task.Record.State, byTimeout)
	}
}
