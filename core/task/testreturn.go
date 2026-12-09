package task

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// returnState is where a task stands in its declaration's test return, read from the runs alone so that a
// decision gate between the author's run and its answer, and a halt, change nothing: a return is task state
// that history already holds, never a trailer or a harvest guess.
type returnState struct {
	// outstanding is the implementer run whose test_wrong sent the task to the author, until the author's
	// done or test_right answers it.
	outstanding *contract.UUID
	// edited is set once a run of the author since the return opened recorded an output: its tests then differ
	// from the ones the implementer disputed, whatever the answer says.
	edited bool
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
			(key == contract.StageOutcomeDone || key == graph.TestRight):
			st = returnState{answered: st.outstanding}
		case rec.Stage == tr.Author && st.outstanding != nil && rec.Output != nil:
			// A question that left an edit behind: the harvest compares a later test_right only with that run's tree.
			st.edited = true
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

// testReturnFits is the declaration's own rule for the two outcomes of a test return, true for every stage
// and declaration without one: the payload member is an object exactly on the outcome that names it, and
// test_right answers only an outstanding return whose tests the author has not edited, since the harvest's own
// unchanged check starts from the newest checkout, not from the tree the return disputed.
func testReturnFits(g *graph.Graph, gates []contract.GateRecord, runs []Run, stage contract.Key, res contract.EventPayloadStageRunEndedResult) bool {
	tr := g.TestReturn()
	if tr == nil {
		return true
	}
	// payloadFits: an object on the outcome that names the member, null or missing on every other.
	payloadFits := func(member string, on bool) bool {
		v := res.Body[member]
		if !on {
			return v == nil
		}
		_, ok := v.(map[string]any)
		return ok
	}
	switch stage {
	case tr.Implementer:
		return payloadFits("test_wrong", res.RoutingKey == tr.On)
	case tr.Author:
		right := res.RoutingKey == graph.TestRight
		st := testReturnState(g, gates, runs)
		return payloadFits("test_right", right) && (!right || returnAnswerable(st)) &&
			noTestsFits(res, st.outstanding != nil)
	}
	return true
}

// noTestsFits is the author's no_tests rule: the payload is an object with at least one reason exactly on the
// outcome that names it, and the outcome records no output (the tree is unchanged) and never answers an
// outstanding return (only done or test_right does). The schema bounds the reasons.
func noTestsFits(res contract.EventPayloadStageRunEndedResult, outstanding bool) bool {
	on := res.RoutingKey == graph.NoTests
	obj, ok := res.Body["no_tests"].(map[string]any)
	if !on {
		return res.Body["no_tests"] == nil
	}
	reasons, _ := obj["reasons"].([]any)
	return ok && !outstanding && res.Output == nil && len(reasons) > 0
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
		if *rec.RoutingKey != graph.NoTests || rec.Result == nil {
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

// returnAnswerable is whether test_right may answer the return st describes.
func returnAnswerable(st returnState) bool { return st.outstanding != nil && !st.edited }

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
