package kfix_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// decimalOf returns a valid non-negative decimal literal of exactly n characters.
func decimalOf(n int) string { return "0." + strings.Repeat("1", n-2) }

func cost(inv contract.Invocation) string {
	if inv.Usage.CostUSD == nil {
		return "<nil>"
	}
	return string(*inv.Usage.CostUSD)
}

func failureClass(rec contract.StageRunRecord) string {
	if rec.FailureClass == nil {
		return "<nil>"
	}
	return string(*rec.FailureClass)
}

func costs(invs []contract.Invocation) []string {
	out := make([]string, len(invs))
	for i, inv := range invs {
		out[i] = cost(inv)
	}
	return out
}

// AC-3: a typed -0 is recorded as "0", the run ends exactly as it does with "0", and the stored rows
// satisfy the invocations CHECK constraints.
func TestNegativeZeroCostRecordedAsZero(t *testing.T) {
	baseline, baselineRun := runningFixture(t)
	baseOut := baseline.ended(baselineRun, withCost(t, "0"))
	baseRec := baseOut.State.Runs[0].Record
	equal(t, "baseline state", baseRec.State, contract.StageRunStateSucceeded)

	for _, literal := range []string{"-0", "-0.0", "-0e3"} {
		t.Run(literal, func(t *testing.T) {
			f, run := runningFixture(t)
			report := withCost(t, literal)
			out := f.ended(run, report)
			rec := out.State.Runs[0].Record
			if len(rec.Invocations) != 1 {
				t.Fatalf("recorded %d invocations, want 1", len(rec.Invocations))
			}
			equal(t, "recorded cost_usd", cost(rec.Invocations[0]), "0")
			// Same outcome as with "0".
			equal(t, "run state", rec.State, baseRec.State)
			equal(t, "failure class", failureClass(rec), failureClass(baseRec))
			equal(t, "result routing key", rec.RoutingKey, baseRec.RoutingKey)
			if string(jsonBytes(t, rec)) != string(jsonBytes(t, baseRec)) {
				t.Errorf("run record differs from the record produced by cost \"0\"")
			}
			equal(t, "task state", out.State.Task.Record.State, baseOut.State.Task.Record.State)
			equal(t, "derived events", len(out.Derived), len(baseOut.Derived))
			insertInvocations(t, rec.Invocations)
			// The caller's report is not rewritten.
			equal(t, "input cost after Apply", cost(report.Invocations[0]), literal)
		})
	}
}

// AC-3 negatives: costs that are already canonical stay verbatim, null stays null, and a genuinely
// negative cost is still invalid invocation metadata.
func TestCostCanonicalisationOnlyTouchesNegativeZero(t *testing.T) {
	t.Run("kept verbatim", func(t *testing.T) {
		for _, literal := range []string{"0", "0.91", "0e3", "12.5E-2"} {
			f, run := runningFixture(t)
			rec := f.ended(run, withCost(t, literal)).State.Runs[0].Record
			equal(t, "state for "+literal, rec.State, contract.StageRunStateSucceeded)
			equal(t, "cost for "+literal, costs(rec.Invocations), []string{literal})
		}
	})
	t.Run("null stays null", func(t *testing.T) {
		f, run := runningFixture(t)
		rec := f.ended(run, withCost(t, "")).State.Runs[0].Record
		equal(t, "state", rec.State, contract.StageRunStateSucceeded)
		equal(t, "costs", costs(rec.Invocations), []string{"<nil>"})
		insertInvocations(t, rec.Invocations)
	})
	t.Run("only the negative zero row changes", func(t *testing.T) {
		f, run := runningFixture(t)
		rec := f.ended(run, withCost(t, "0.5", "-0", "", "2")).State.Runs[0].Record
		equal(t, "state", rec.State, contract.StageRunStateSucceeded)
		equal(t, "costs", costs(rec.Invocations), []string{"0.5", "0", "<nil>", "2"})
		insertInvocations(t, rec.Invocations)
	})
	for _, literal := range []string{"-0.5", "-1", "-0.000001"} {
		t.Run("negative "+literal+" is invalid", func(t *testing.T) {
			f, run := runningFixture(t)
			rec := f.ended(run, withCost(t, "0.1", literal)).State.Runs[0].Record
			equal(t, "state", rec.State, contract.StageRunStateFailed)
			equal(t, "failure class", failureClass(rec), "protocol_error")
			equal(t, "kept costs", costs(rec.Invocations), []string{"0.1"})
		})
	}
}

// AC-4: a cost longer than 32 characters is invalid invocation metadata; exactly 32 is kept.
func TestOverLongCostIsProtocolError(t *testing.T) {
	const at32, at33 = 32, 33
	t.Run("33 characters", func(t *testing.T) {
		f, run := runningFixture(t)
		long := decimalOf(at33)
		report := withCost(t, "0.91", long, "0.5")
		if len(long) != at33 {
			t.Fatalf("fixture cost has %d characters", len(long))
		}
		rec := f.ended(run, report).State.Runs[0].Record
		equal(t, "state", rec.State, contract.StageRunStateFailed)
		equal(t, "failure class", failureClass(rec), "protocol_error")
		// The valid rows (n=1, n=3) and the transcript are kept; only the long row is dropped.
		equal(t, "kept costs", costs(rec.Invocations), []string{"0.91", "0.5"})
		if len(rec.Invocations) == 2 {
			equal(t, "kept invocation numbers", []int{rec.Invocations[0].N, rec.Invocations[1].N}, []int{1, 3})
		}
		if rec.Transcript == nil || *rec.Transcript != *report.Transcript {
			t.Errorf("transcript = %#v, want the report's %#v", rec.Transcript, report.Transcript)
		}
		insertInvocations(t, rec.Invocations)
	})
	t.Run("only an over-long row", func(t *testing.T) {
		f, run := runningFixture(t)
		rec := f.ended(run, withCost(t, decimalOf(at33))).State.Runs[0].Record
		equal(t, "state", rec.State, contract.StageRunStateFailed)
		equal(t, "failure class", failureClass(rec), "protocol_error")
		equal(t, "kept invocations", len(rec.Invocations), 0)
		if rec.Transcript == nil {
			t.Error("transcript was dropped with the invalid row")
		}
	})
	t.Run("much longer", func(t *testing.T) {
		f, run := runningFixture(t)
		rec := f.ended(run, withCost(t, decimalOf(400))).State.Runs[0].Record
		equal(t, "state", rec.State, contract.StageRunStateFailed)
		equal(t, "failure class", failureClass(rec), "protocol_error")
	})
	t.Run("32 characters", func(t *testing.T) {
		f, run := runningFixture(t)
		exact := decimalOf(at32)
		if len(exact) != at32 {
			t.Fatalf("fixture cost has %d characters", len(exact))
		}
		rec := f.ended(run, withCost(t, exact)).State.Runs[0].Record
		equal(t, "state", rec.State, contract.StageRunStateSucceeded)
		equal(t, "kept costs", costs(rec.Invocations), []string{exact})
		insertInvocations(t, rec.Invocations)
	})
}
