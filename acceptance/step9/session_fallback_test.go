package step9_test

import (
	"encoding/json"
	"math/big"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// X-51. A retry asked to resume a session that left no transcript in this
// run's CLI directory (each attempt has its own) starts a fresh session and
// says why, instead of handing the CLI a session it cannot find and ending
// protocol_error.
func TestResumeOfMissingSessionStartsFresh(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, testResumeOfMissingSession)
}

func testResumeOfMissingSession(t *testing.T) {
	const lost = "0193a1b2-c3d4-7e5f-8a9b-0000000000ee"
	raw := withSession(research(t, fixture(t, "structured-ok")), "a1", "__FARO_SESSION__")
	f := fakeClaude(t, replay{stdout: raw, bindSession: true})
	cmd, job := jobFixture(t, f, 1)
	job.Attempt = 2
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: lost}
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})

	checkOutcome(t, job, state.end, "")
	f.count(t, 1)
	argv := f.argv(t, 1)
	eq(t, "missing session is not resumed", slices.Contains(argv, "--resume"), false)
	fresh := flag(t, argv, "--session-id")
	eq(t, "a fresh session replaces the missing one", fresh != lost && fresh != "", true)
	checkFallback(t, "stage_run.ended", state.end.Invocations, fresh)
	checkFallback(t, "exit.json", exitRecord(t, job).Invocations, fresh)
}

// X-51. A repair after a session fallback resumes the fresh session and is
// charged from that session's own total: the missing session's larger total
// never becomes its baseline, so no spend is dropped or shrunk. INV-8
func TestRepairAfterSessionFallbackChargesFromTheFreshSession(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, testRepairAfterSessionFallback)
}

func testRepairAfterSessionFallback(t *testing.T) {
	const lost = "0193a1b2-c3d4-7e5f-8a9b-0000000000ef"
	// The fresh turn writes its transcript, so the repair has a session to resume.
	unfit := changeResult(t, withSession(fixture(t, "structured-ok"), "a1", "__FARO_SESSION__"),
		func(event map[string]json.RawMessage) {
			delete(event, "structured_output")
			event["total_cost_usd"] = json.RawMessage("0.05")
		})
	repaired := reportCost(t, research(t, withSession(fixture(t, "resume-ok"), "a1", "__FARO_SESSION__")), "0.09")
	f := fakeClaude(t,
		replay{stdout: unfit, bindSession: true, transcript: "fresh session transcript\n"},
		replay{stdout: repaired, bindSession: true},
	)
	cmd, job := jobFixture(t, f, 1)
	job.Attempt = 2
	// The lost attempt ran long: its session's total is far above anything the
	// fresh session reports.
	job.Spec.Agent.Session = contract.AgentSpecSession{
		Mode: contract.AgentSpecSessionModeResume, SessionID: lost, PreviousTotalCostUSD: decimalPointer("0.80"),
	}
	_, state, _ := runWorker(t, f, cmd, job, &unitFake{})

	checkOutcome(t, job, state.end, "")
	f.count(t, 2)
	fresh := flag(t, f.argv(t, 1), "--session-id")
	eq(t, "the repair resumes the fresh session", flag(t, f.argv(t, 2), "--resume"), fresh)
	eq(t, "collected invocation count", len(state.end.Invocations), 2)
	first, repair := state.end.Invocations[0], state.end.Invocations[1]
	eq(t, "fallback invocation kind", first.Kind, contract.InvocationKindInitial)
	eq(t, "repair invocation kind", repair.Kind, contract.InvocationKindRepair)
	eq(t, "the repair did not fall back again", repair.SessionFallback == nil, true)
	checkCharged(t, "fresh turn", first, "0.05", "0.05")
	checkCharged(t, "repair", repair, "0.09", "0.04")
}

// checkCharged compares an invocation's reported session total and the change
// it was charged as exact amounts.
func checkCharged(t *testing.T, name string, inv contract.Invocation, total, change string) {
	t.Helper()
	checkReportedTotal(t, inv, total)
	if inv.Usage.CostUSD == nil {
		t.Fatalf("%s charged nothing, want %s", name, change)
	}
	got, ok := new(big.Rat).SetString(string(*inv.Usage.CostUSD))
	eq(t, name+" cost is an exact amount", ok, true)
	want, _ := new(big.Rat).SetString(change)
	eq(t, name+" charged "+string(*inv.Usage.CostUSD)+", want "+change, got.Cmp(want), 0)
}

func checkFallback(t *testing.T, where string, invocations []contract.Invocation, fresh string) {
	t.Helper()
	eq(t, where+" invocation count", len(invocations), 1)
	inv := invocations[0]
	eq(t, where+" invocation kind", inv.Kind, contract.InvocationKindInitial)
	eq(t, where+" invocation session present", inv.SessionID != nil, true)
	eq(t, where+" invocation session", *inv.SessionID, fresh)
	eq(t, where+" fallback present", inv.SessionFallback != nil, true)
	eq(t, where+" fallback reason", *inv.SessionFallback, contract.InvocationSessionFallbackSessionMissing)
}
