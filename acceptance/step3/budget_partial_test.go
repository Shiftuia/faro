package step3_test

// A run stopped by its time budget (task 68561) through the pure core on the shipped dev.repo: an implement run that
// ends failed(budget_exhausted) carrying a partial_output records it like a limit end's, and the task opens the failure
// gate (retry, extend_budget, cancel) instead of ending failed; the gate's question names the time the run ran and the
// budget it had. An extend_budget answer's run continues from the partial with the tier's wall budget plus the
// extension, so a second stop names that larger budget; a retry's run continues from the newest partial with the
// tier's budget alone.

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// outOfBudget starts run (already admitted) and ends it failed(budget_exhausted) after runningS seconds of agent time,
// carrying partial (nil: none).
func (d *devWorld) outOfBudget(run contract.UUID, partial *contract.PartialOutput, runningS int) result {
	d.t.Helper()
	d.advance(time.Second)
	d.accept(d.started(run, d.newLeaseRef(run)))
	d.advance(time.Minute)
	in := d.endedFail(run, contract.FailureClassBudgetExhausted, d.sig(), nil)
	p := in.Payload.(contract.EventPayloadStageRunEnded)
	p.Failure.PartialOutput, p.RunningS = partial, runningS
	in.Payload = p
	return d.accept(in)
}

// wantBudgetGate requires the open gate to be the failure gate on run's budget_exhausted, offering retry,
// extend_budget and cancel, its question naming ranS and budgetS, with the task blocked.
func wantBudgetGate(t *testing.T, d *devWorld, run contract.UUID, ranS, budgetS int) contract.GateRecord {
	t.Helper()
	g := d.openGate()
	if g == nil || g.Kind != contract.GateKindFailure || g.StageRunID == nil || *g.StageRunID != run ||
		g.Context.FailureClass == nil || *g.Context.FailureClass != contract.FailureClassBudgetExhausted {
		t.Fatalf("open gate %+v, want the failure gate on run %s's budget_exhausted", g, run)
	}
	d.mustTask(contract.TaskStateBlocked)
	offered := map[contract.Key]bool{}
	for _, o := range g.Options {
		offered[o.ID] = true
	}
	for _, id := range []contract.Key{"retry", "extend_budget", "cancel"} {
		if !offered[id] {
			t.Errorf("budget gate offers %+v, want %s among them", g.Options, id)
		}
	}
	for _, n := range []int{ranS, budgetS} {
		if !strings.Contains(g.Question, strconv.Itoa(n)) {
			t.Errorf("budget gate question %q does not name %d (ran %d s of a %d s budget)", g.Question, n, ranS, budgetS)
		}
	}
	return *g
}

// claimAfter answers gate g with option (extendS seconds with extend_budget, else nil) and claims implement, returning
// its new run's start job.
func (d *devWorld) claimAfter(g contract.GateRecord, option contract.Key, extendS *int) (contract.UUID, contract.Job) {
	d.t.Helper()
	d.advance(time.Minute)
	in := d.answered(g.ID, option, reviewer)
	p := in.Payload.(contract.EventPayloadGateAnswered)
	p.ExtendBudgetS = extendS
	in.Payload = p
	d.accept(in)
	d.mustTask(contract.TaskStateQueued)
	d.advance(time.Second)
	d.accept(d.claimed("implement"))
	run := d.next("", "implement")
	return run, d.admit(run)
}

// AC-1, AC-2: on the shipped dev.repo a budget stop keeps its partial and opens the failure gate naming the time run
// and the budget; extend_budget continues from the partial with the extension added to the run's wall budget, whose
// next stop names the extended budget; retry continues from the newest partial with the tier's budget again.
func TestABudgetStopKeepsItsPartialAndOpensTheGateNamingTimeAndBudget(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	_, impl := v9Tests(t, d)
	first := d.admit(impl)
	budget := first.Timeouts.WallS
	base := sha("1") // the tests' output, the stage's base

	partial := partialAt(impl, base, sha("c"), nil)
	d.outOfBudget(impl, partial, budget+1)
	if got := d.run(impl).PartialOutput; got == nil || got.Commit != partial.Commit {
		t.Fatalf("the budget-stopped run recorded partial %+v, want %+v", got, *partial)
	}
	if o := d.task().Outcome; o != nil {
		t.Fatalf("budget_exhausted ended the task with outcome %+v, want the failure gate", *o)
	}
	g := wantBudgetGate(t, d, impl, budget+1, budget)

	const extend = 1800
	extended, job := d.claimAfter(g, "extend_budget", ptr(extend))
	wantContinuation(t, job, partial.Commit, impl, base, nil)
	equal(t, "the extended run's wall budget", job.Timeouts.WallS, budget+extend)

	newer := partialAt(extended, base, sha("d"), nil)
	d.outOfBudget(extended, newer, budget+extend+1)
	g = wantBudgetGate(t, d, extended, budget+extend+1, budget+extend)

	_, job = d.claimAfter(g, "retry", nil)
	wantContinuation(t, job, newer.Commit, extended, base, nil)
	equal(t, "the retried run's wall budget", job.Timeouts.WallS, budget)
}

// AC-2: a budget stop that kept no partial (an unchanged tree, a refused scan) still opens the failure gate, and its
// retry starts fresh from the tests' output.
func TestABudgetStopWithoutAPartialGatesAndRetriesFresh(t *testing.T) {
	d := newDevWorld(t, "dev.repo")
	tests, impl := v9Tests(t, d)
	budget := d.admit(impl).Timeouts.WallS
	d.outOfBudget(impl, nil, budget+1)
	g := wantBudgetGate(t, d, impl, budget+1, budget)
	_, job := d.claimAfter(g, "retry", nil)
	wantFresh(t, job, tests)
}
