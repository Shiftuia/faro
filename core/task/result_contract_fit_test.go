package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// endedWithKey is a succeeded end whose result schema, routing key and body are chosen independently.
func (d *applyDriver) endedWithKey(run contract.UUID, schema contract.OutputContract, key contract.StageOutcome, body map[string]any) Input {
	return d.ended(run, contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateSucceeded,
		Result: &contract.EventPayloadStageRunEndedResult{Schema: schema, RoutingKey: key, Body: body}})
}

// A result fits its stage only on that stage's result schema, with a routing key the stage has an edge for and a
// body status equal to that key; anything else takes the invalid_output path (X-3).
func TestAResultOffItsStagesSchemaOrRoutingKeyIsUnfit(t *testing.T) {
	delivery := contract.OutputContractFaroDeliveryV2
	for _, tc := range []struct {
		name    string
		deliver bool
		schema  contract.OutputContract
		key     contract.StageOutcome
		body    func() map[string]any
	}{
		{"execute: key done, body blocked", false, testResult, contract.StageOutcomeDone, blockedBody},
		{"execute: key blocked, body done", false, testResult, contract.StageOutcomeBlocked, researchDone},
		{"execute: delivery schema", false, delivery, contract.StageOutcomeDelivered, deliveredBody},
		{"execute: delivery schema, research key and body", false, delivery, contract.StageOutcomeDone, researchDone},
		{"deliver: key delivered, body rejected", true, delivery, contract.StageOutcomeDelivered, rejectedBody},
		{"deliver: key rejected, body delivered", true, delivery, contract.StageOutcomeRejected, deliveredBody},
		{"deliver: research schema", true, testResult, contract.StageOutcomeDone, researchDone},
		{"deliver: research schema, delivery key and body", true, testResult, contract.StageOutcomeDelivered, deliveredBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newApplyDriver(t, testEnv(t, false))
			var run contract.UUID
			if tc.deliver {
				run = d.startedDeliver()
			} else {
				run = d.startedExecute()
			}
			d.accept(d.endedWithKey(run, tc.schema, tc.key, tc.body()))
			mustBeUnfit(t, d, run)
		})
	}
}

// A recorded cancel wins over an unfit result: the run still fails invalid_output keeping nothing of it, and the
// task ends cancelled with no retry.
func TestAnUnfitResultUnderARecordedCancelCancelsTheTask(t *testing.T) {
	d := newApplyDriver(t, testEnv(t, false))
	run := d.startedExecute()
	d.accept(d.cancelled())
	out := d.accept(d.endedWithKey(run, testResult, contract.StageOutcomeDone, blockedBody()))
	rec := d.run(run)
	if rec.State != contract.StageRunStateFailed || rec.FailureClass == nil ||
		*rec.FailureClass != contract.FailureClassInvalidOutput || rec.Result != nil {
		t.Fatalf("run %s (class %v, result %v); want failed(invalid_output) keeping no result", rec.State, rec.FailureClass, rec.Result != nil)
	}
	if state := d.state.Task.Record.State; state != contract.TaskStateCancelled || len(d.state.Runs) != 1 {
		t.Fatalf("task %s with %d runs; want cancelled with no retry", state, len(d.state.Runs))
	}
	for _, ev := range out.Derived {
		if ev.Event.Kind == contract.EventKindStageRunCreated || ev.Event.Kind == contract.EventKindGateOpened {
			t.Fatalf("the cancelled task derived %s", ev.Event.Kind)
		}
	}
}
