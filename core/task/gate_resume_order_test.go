package task

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// blockedOnDecision ends the first execute run blocked on an agent question, opening a decision gate with the agent
// option "go".
func (d *applyDriver) blockedOnDecision() contract.GateRecord {
	d.t.Helper()
	body := blockedQuestion("go", [2]string{"go", "Go"})
	d.accept(d.endedWith(d.startedExecute(), testResult, body))
	return d.state.Gates[len(d.state.Gates)-1]
}

func (d *applyDriver) answered(gate contract.UUID, option contract.Key) Input {
	return d.input(contract.EventKindGateAnswered, nil, driverOwner, contract.EventPayloadGateAnswered{GateID: gate, Option: option})
}

// A resuming answer re-enters the queue in writer order: the task takes the answer's seq and time as its enqueue
// position, behind tasks queued while it was blocked, and keeps its own seq and creation time. A cancelling
// answer leaves the enqueue position alone.
func TestGateResumeReentersTheQueueAtTheAnswersSeq(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	gate := d.blockedOnDecision()
	before := *d.state.Task
	d.seq += 10
	d.now = d.now.Add(time.Minute)

	cancelled := *d
	cancelled.accept(cancelled.answered(gate.ID, "cancel"))
	if got := cancelled.state.Task.EnqueueSeq; got != before.EnqueueSeq {
		t.Fatalf("a cancel answer moved enqueue_seq from %d to %d", before.EnqueueSeq, got)
	}

	in := d.answered(gate.ID, "go")
	d.accept(in)
	after := d.state.Task
	if after.Record.State != contract.TaskStateQueued || after.EnqueueSeq != in.Event.Seq || after.Record.UpdatedAt != in.Event.Ts {
		t.Fatalf("resumed task %s at enqueue_seq %d updated %s, want queued at the answer's seq %d and time %s",
			after.Record.State, after.EnqueueSeq, after.Record.UpdatedAt, in.Event.Seq, in.Event.Ts)
	}
	if after.Record.Seq != before.Record.Seq || after.Record.CreatedAt != before.Record.CreatedAt {
		t.Fatal("a gate resume changed the task's own seq or creation time")
	}
}
