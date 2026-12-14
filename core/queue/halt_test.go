package queue

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
)

// An open gate whose timed default would cancel its task stays open while the halt holds, and the
// default fires once the halt is cleared.
func TestHaltDefersTimedGateDefaults(t *testing.T) {
	two := 2
	dl := contract.Timestamp("2026-11-26T00:00:30Z")
	snap := func(sw ops.Switch) Snapshot {
		return Snapshot{
			Now: "2026-11-26T00:01:00Z", Config: baseConfig(), Roles: baseRoles(), Switches: []ops.Switch{sw},
			OpenGates: []GateDeadline{{
				ID: "0193a1b2-0000-7000-8000-000000000031", TaskID: "0193a1b2-0000-7000-8000-000000000032",
				Kind: contract.GateKindDecision, DefaultOption: "cancel", Deadline: &dl, OpenedSeq: 3,
			}},
		}
	}
	halt := ops.Switch{ID: "0193a1b2-0000-7000-8000-000000000030", Kind: contract.SwitchKindPause, Value: &two,
		SetSeq: 7, CreatedAt: "2026-11-26T00:00:00Z"}
	d, _, err := Evaluate(snap(halt))
	if err != nil {
		t.Fatal(err)
	}
	if d != nil {
		t.Fatalf("a decision while halted: %+v", d)
	}
	cleared := contract.Timestamp("2026-11-26T00:00:50Z")
	halt.SupersededAt = &cleared
	d, _, err = Evaluate(snap(halt))
	if err != nil {
		t.Fatal(err)
	}
	if d == nil || d.Event.Kind != contract.EventKindGateAnswered {
		t.Fatalf("after the halt cleared: %+v, want the gate's timed default", d)
	}
}
