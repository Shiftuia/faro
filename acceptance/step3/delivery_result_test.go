package step3_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// X-55. Core routes a delivery.v2 rejection by its envelope alone: any reason under the key rule opens the failure
// gate naming it, whatever the adapter's detail holds, and a reason that is no key does not fit.
func TestCoreRoutesAnyRejectionKeyToAFailureGate(t *testing.T) {
	t.Run("a reason no Faro code names", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		body := deliveryBody("branch_exists")
		body["detail"] = map[string]any{"held": strings.Repeat("b", 40), "nested": []any{1, map[string]any{"x": nil}}}
		res := w.accept(w.endedWith(d, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeRejected, body))
		w.mustTask(contract.TaskStateBlocked)
		g := derivedOf[contract.EventPayloadGateOpened](res.out)
		if len(g) != 1 || g[0].Kind != contract.GateKindFailure || g[0].Context.Source != contract.ContextSourceDeliver ||
			g[0].Context.DeliveryRejection == nil || *g[0].Context.DeliveryRejection != "branch_exists" ||
			g[0].Context.StageRunID == nil || *g[0].Context.StageRunID != d || g[0].Question != "deliver rejected: branch_exists" {
			t.Fatalf("want one failure gate {deliver, branch_exists, the run} asking %q, got %+v", "deliver rejected: branch_exists", g)
		}
	})
	for name, rejection := range map[string]any{"a reason with a space": "branch exists", "no reason": nil, "a reason over 64 bytes": strings.Repeat("r", 65)} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			_, d := w.toDeliverRunning()
			body := deliveryBody("path_exists")
			body["rejection"] = rejection
			mustInvalidOutputPath(t, w, w.accept(w.endedWith(d, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeRejected, body)), d)
		})
	}
	t.Run("another target than the stage's", func(t *testing.T) {
		w := newWorld(t)
		_, d := w.toDeliverRunning()
		body := deliveryBody("path_exists")
		body["target"] = "elsewhere"
		mustInvalidOutputPath(t, w, w.accept(w.endedWith(d, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeRejected, body)), d)
	})
}

// X-57. A database written before delivery.v2 keeps its meaning: a deliver run whose stored result is delivery.v1
// and the failure gate it opened, naming a rejection from v1's closed list, load as they are, and the gate's retry
// creates the next deliver attempt.
func TestStoredDeliveryV1HistoryStaysValid(t *testing.T) {
	w := newWorld(t)
	_, d := w.toDeliverRunning()
	w.accept(w.endedWith(d, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeRejected, deliveryBody("push_refused")))
	run, gate := w.find(d), w.openGate()
	if run == nil || gate == nil {
		t.Fatal("no rejected deliver run with an open gate")
	}
	v1 := contract.StageRunRecordResult{"target": "vault", "status": "rejected", "ref": nil, "commit": nil, "blob": nil,
		"recovered": false, "rejection": "push_refused", "front_matter_errors": []any{}}
	run.ResultSchema, run.Result = ptr(contract.OutputContract("faro/delivery.v1")), &v1
	w.accept(w.answered(gate.ID, "retry", maintainer))
	w.accept(w.claimed("deliver"))
	next := w.run(w.last())
	if next.Stage != "deliver" || next.Attempt != 2 {
		t.Fatalf("retry of a delivery.v1 rejection created %s attempt %d, want deliver attempt 2", next.Stage, next.Attempt)
	}
}
