package step9_test

import (
	"bytes"
	"encoding/json"
	"math/big"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// AC-5. A lower total survives as invocation evidence while both forms of
// resume keep billing from the highest total already known for that session.
// INV-8
func TestCostBaselineNeverRegresses(t *testing.T) {
	withProductionRunner(t, func(t *testing.T) {
		t.Run("retry", testRetryAfterLowerCost)
		t.Run("repair", testRepairAfterLowerCost)
	})
}

func testRetryAfterLowerCost(t *testing.T) {
	limit := withSession(fixture(t, "v1-five-hour-429"), "b2", "__FARO_SESSION__")
	first := reportCost(t, limit, "0.08")
	second := reportCost(t, bytes.ReplaceAll(limit, []byte("1794188400"), []byte("1794188460")), "0.05")
	third := withSession(research(t, fixture(t, "resume-ok")), "a1", "__FARO_SESSION__")
	f := fakeClaude(t,
		replay{stdout: first, code: 1, bindSession: true},
		replay{stdout: second, code: 1, bindSession: true},
		replay{stdout: reportCost(t, third, "0.09"), bindSession: true},
	)
	b := newWriterLab(t, f, false)
	wantTotals := []string{"0.08", "0.05", "0.09"}
	var session string
	for i, total := range wantTotals {
		cmd, job := b.claim(i+1, 1)
		if i > 0 {
			resume := job.Spec.Agent.Session
			eq(t, "retry mode", resume.Mode, contract.AgentSpecSessionModeResume)
			eq(t, "retry uses the confirmed session", resume.SessionID, session)
			literal := decimalText(resume.PreviousTotalCostUSD)
			base, ok := new(big.Rat).SetString(literal)
			if !ok || base.Cmp(big.NewRat(8, 100)) != 0 {
				t.Errorf("retry %d billing baseline = %s, want 0.08", i, literal)
			}
		}
		units := &unitFake{}
		must(t, b.worker(b.engine, units, bind().process).Handle(f.testContext(t), cmd, 1))
		must(t, units.err)
		record := b.run(job)
		eq(t, "committed invocation count", len(record.Invocations), 1)
		inv := record.Invocations[0]
		checkReportedTotal(t, inv, total)
		if i == 0 {
			eq(t, "initial session was confirmed", inv.SessionID != nil, true)
			session = *inv.SessionID
			checkCost(t, inv.Usage, 298, 93131, "0.08")
		}
		if i < 2 {
			eq(t, "recorded rate limit", record.FailureClass != nil && *record.FailureClass == contract.FailureClassLimit, true)
			if i == 1 {
				eq(t, "lower report charged no delta", inv.Usage.CostUSD == nil, true)
			}
			must(t, b.engine.ReconcileCapacity(t.Context()))
			b.now = b.now.Add(time.Minute)
			continue
		}
		eq(t, "last retry succeeded", record.State, contract.StageRunStateSucceeded)
		checkCost(t, inv.Usage, 4, 74, "0.01")
	}
	f.count(t, 3)
	b.checkChargeRows(2)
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
