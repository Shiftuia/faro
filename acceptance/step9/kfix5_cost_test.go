package step9_test

import (
	"encoding/json"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// AC-5. A lower total survives as invocation evidence while a resume keeps
// billing from the highest total already known for that session. A retry's
// own CLI directory never holds an earlier attempt's session, so it starts
// fresh (X-51) and only a repair resumes. INV-8
func TestCostBaselineNeverRegresses(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		t.Run("repair", testRepairAfterLowerCost)
	})
}

func testRepairAfterLowerCost(t *testing.T) {
	first := changeResult(t, forSession(fixture(t, "resume-ok"), "a1"), func(event map[string]json.RawMessage) {
		delete(event, "structured_output")
		event["total_cost_usd"] = json.RawMessage("0.05")
	})
	second := reportCost(t, research(t, forSession(fixture(t, "resume-ok"), "a1")), "0.09")
	f := fakeClaude(t, replay{stdout: first}, replay{stdout: second})
	cmd, job := jobFixture(t, f, 1)
	job.Spec.Agent.Session = contract.AgentSpecSession{
		Mode: contract.AgentSpecSessionModeResume, SessionID: initialSession, PreviousTotalCostUSD: decimalPointer("0.08"),
	}
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
	checkOutcome(t, job, state.end, "")
	f.count(t, 2)
	eq(t, "collected invocation count", len(state.end.Invocations), 2)
	firstInv, repair := state.end.Invocations[0], state.end.Invocations[1]
	eq(t, "repair invocation kind", repair.Kind, contract.InvocationKindRepair)
	eq(t, "repair resumes the confirmed session", flag(t, f.argv(t, 2), "--resume"), initialSession)
	checkReportedTotal(t, firstInv, "0.05")
	eq(t, "lower report charged no delta", firstInv.Usage.CostUSD == nil, true)
	checkReportedTotal(t, repair, "0.09")
	checkCost(t, repair.Usage, 4, 74, "0.01")
}

func reportCost(t *testing.T, raw []byte, total string) []byte {
	t.Helper()
	return changeResult(t, raw, func(event map[string]json.RawMessage) {
		event["total_cost_usd"] = json.RawMessage(total)
	})
}

func decimalText(value *contract.Decimal) string {
	if value == nil {
		return "null"
	}
	return string(*value)
}
