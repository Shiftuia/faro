package task

import (
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// noTestsOutcome is the test author's outcome whose reasons the inputs.no_tests member of later jobs carries.
const noTestsOutcome contract.StageOutcome = "no_tests"

// recheckOutcome is the implementer's outcome whose recheck member names the flaky tests a landing files.
const recheckOutcome contract.StageOutcome = "recheck"

// returnState is where a task stands in its declaration's test return, read from the runs alone so that a
// decision gate between the author's run and its answer, and a halt, change nothing: a return is task state
// that history already holds, never a trailer or a harvest guess.
type returnState struct {
	// outstanding is the implementer run whose test_wrong sent the task to the author, until the author's
	// one of the return's answers ends it.
	outstanding *contract.UUID
	// answered is the implementer run whose return the author has answered, until an implementer run ends
	// with anything but a question: the one fresh run the answer creates, and its retries.
	answered *contract.UUID
}

// testReturnState walks runs in order. A test_wrong past the edge's bound opens its failure gate and creates
// no author run, so it opens no return, unless the owner answered that gate with one more traversal.
func testReturnState(g *graph.Graph, gates []contract.GateRecord, runs []Run) returnState {
	var st returnState
	tr := g.TestReturn()
	if tr == nil {
		return st
	}
	bound, _, _ := g.Bound(tr.Implementer, tr.On)
	taken := 0
	for _, r := range runs {
		rec := r.Record
		if rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil {
			continue
		}
		key := *rec.RoutingKey
		switch {
		case rec.Stage == tr.Implementer && key == contract.StageOutcomeBlocked:
			// A question leaves the return where it was.
		case rec.Stage == tr.Implementer:
			st = returnState{}
			if key == tr.On {
				if taken++; taken <= bound || edgeResumed(gates, rec.ID) {
					st.outstanding = ptr(rec.ID)
				}
			}
		case rec.Stage == tr.Author && st.outstanding != nil &&
			slices.Contains(tr.Answers, key):
			st = returnState{answered: st.outstanding}
		}
	}
	return st
}

// edgeResumed is whether the owner answered the gate that run opened with one more traversal of its edge.
func edgeResumed(gates []contract.GateRecord, run contract.UUID) bool {
	for _, g := range gates {
		if g.State != contract.GateStateResolved || g.Answer == nil || g.StageRunID == nil || *g.StageRunID != run {
			continue
		}
		if o, ok := findGateOption(g.Options, g.Answer.Option); ok && o.Effect == contract.GateEffectEdgeResume {
			return true
		}
	}
	return false
}

// testReturnOfJob is the return a job for a run of stage takes part in: the author's run while a return is
// outstanding answers it, and the implementer's run after the answer is its rerun.
func testReturnOfJob(g *graph.Graph, gates []contract.GateRecord, runs []Run, stage contract.Key) *contract.TestReturn {
	tr := g.TestReturn()
	if tr == nil {
		return nil
	}
	st := testReturnState(g, gates, runs)
	switch {
	case stage == tr.Author && st.outstanding != nil:
		return &contract.TestReturn{Side: contract.TestReturnSideAnswer, FromRun: *st.outstanding}
	case stage == tr.Implementer && st.answered != nil:
		return &contract.TestReturn{Side: contract.TestReturnSideRerun, FromRun: *st.answered}
	}
	return nil
}

// noTestsInput is the reasons a job of stage carries when the test author's newest succeeded run ended no_tests,
// nil for the author's own stage and for every declaration and task without one, so the review can judge them.
func noTestsInput(g *graph.Graph, runs []Run, stage contract.Key) *contract.NoTests {
	tr := g.TestReturn()
	if tr == nil || stage == tr.Author {
		return nil
	}
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.Stage != tr.Author || rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil {
			continue
		}
		if *rec.RoutingKey != noTestsOutcome || rec.Result == nil {
			return nil
		}
		body, _ := (*rec.Result)["no_tests"].(map[string]any)
		list, _ := body["reasons"].([]any)
		out := &contract.NoTests{StageRunID: rec.ID, Reasons: make([]string, 0, len(list))}
		for _, r := range list {
			if text, ok := r.(string); ok {
				out.Reasons = append(out.Reasons, text)
			}
		}
		return out
	}
	return nil
}

// returnDispute is the run whose test_wrong result an author run of stage answers, nil when stage's run
// answers none: its prompt carries that result however many questions came between.
func returnDispute(g *graph.Graph, gates []contract.GateRecord, runs []Run, stage contract.Key) *contract.StageRunRecord {
	tr := g.TestReturn()
	if tr == nil || stage != tr.Author {
		return nil
	}
	id := testReturnState(g, gates, runs).outstanding
	if id == nil {
		return nil
	}
	if i := findRunIndex(runs, *id); i >= 0 {
		return &runs[i].Record
	}
	return nil
}
