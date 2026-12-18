package step3_test

// One more traversal through the pure core (task 5482): a failure gate an exhausted bounded edge opened (context source
// edge_bound) also offers one_more_traversal (effect edge_resume), and no other gate does. Its answer takes the
// exhausted edge once: the task is queued at the edge's target stage, whose run takes the gate run's result as its
// input like any traversal; the edge's next outcome past the bound opens its gate again. retry still reruns the stage
// whose run opened the gate (TestReviewChangesAreBoundedAndBlockedAsks).

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// edgeBoundOptions is the contract's failure options in contract order for a gate an exhausted edge opened: those of
// effect rebase_resume only onCheck, every other one but those a protected_partial gate alone offers.
func edgeBoundOptions(t *testing.T, onCheck bool) []contract.Option {
	t.Helper()
	var out []contract.Option
	for _, o := range gateKinds(t)["failure"].options {
		if o.effect == string(contract.GateEffectRebaseResume) && !onCheck || protectedOnly(o.id) {
			continue
		}
		out = append(out, contract.Option{ID: contract.Key(o.id), Label: contract.Label(o.label), Effect: contract.GateEffect(o.effect)})
	}
	return out
}

// traversalOption is the id of the contract's one failure option of effect edge_resume, which needs no
// extend_budget_s: one more traversal is a count, not a time budget.
func traversalOption(t *testing.T) contract.Key {
	t.Helper()
	var ids []contract.Key
	for _, o := range gateKinds(t)["failure"].options {
		if o.effect == string(contract.GateEffectEdgeResume) {
			ids = append(ids, contract.Key(o.id))
			if len(o.requires) != 0 {
				t.Fatalf("failure option %s requires %v, want nothing", o.id, o.requires)
			}
		}
	}
	if len(ids) != 1 || ids[0] != "one_more_traversal" {
		t.Fatalf("failure options of effect edge_resume %v, want one_more_traversal alone", ids)
	}
	return ids[0]
}

// reviewChangesThrice drives dev.repo to a review that ends changes three times, its edge to implement bounded at 2,
// returning the newest implement run, its output's commit and the review run whose changes opened the gate.
func reviewChangesThrice(t *testing.T, d *devWorld) (impl contract.UUID, commit contract.GitSHA, review contract.UUID) {
	t.Helper()
	_, impl, _, review = devToReview(t, d)
	commit = sha("2")
	for round, digit := range []string{"3", "4"} {
		d.admit(review)
		d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("a.go", round+1, "blocking", "Wrong.")), nil)
		impl = d.next(review, "implement")
		d.admit(impl)
		commit = sha(digit)
		d.finish(impl, implSchema, contract.StageOutcomeDone, implBody("done"), output(impl, sha("2"), commit))
		check := d.next(impl, "check")
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", commit), nil)
		review = d.next(check, "review")
	}
	d.admit(review)
	d.finish(review, reviewSchemaOf(d), "changes", reviewBody("changes", finding("a.go", 3, "blocking", "Still wrong.")), nil)
	edgeBoundGate(t, d.world, review, "review", "changes", "2")
	return impl, commit, review
}

// traverseOnce answers the open gate one_more_traversal and claims the stage the task is queued at, which must be
// target, returning its new run; the gate closes resolved with the option.
func (d *devWorld) traverseOnce(target contract.Key) contract.UUID {
	d.t.Helper()
	g := d.openGate()
	d.advance(time.Minute)
	r := d.accept(d.answered(g.ID, traversalOption(d.t), reviewer))
	d.mustTask(contract.TaskStateQueued)
	if cur := d.task().CurrentStage; cur == nil || *cur != target {
		d.t.Fatalf("queued at %v after one_more_traversal, want %s, the exhausted edge's target", cur, target)
	}
	changed := derivedOf[contract.EventPayloadTaskStateChanged](r.out)
	if len(changed) != 1 || changed[0].Cause != contract.StateCauseGateResolved || changed[0].GateID == nil || *changed[0].GateID != g.ID {
		d.t.Fatalf("task state changes %+v, want one caused by gate %s resolved", changed, g.ID)
	}
	for _, rec := range d.state.Gates {
		if rec.ID == g.ID && (rec.State != contract.GateStateResolved || rec.Answer == nil || rec.Answer.Option != "one_more_traversal") {
			d.t.Fatalf("gate %+v, want it resolved by one_more_traversal", rec)
		}
	}
	d.advance(time.Second)
	d.accept(d.claimed(target))
	return d.next("", target)
}

// The #1516 case: review's changes edge to implement passed its bound of 2. The gate offers one_more_traversal
// beside the contract's other options; answering it queues implement, not review, whose job takes the exhausted
// review's changes as its stage result and continues from the newest implement output, with no owner answer or
// failure of its own. One more traversal is one: the next review that ends changes opens the gate again, on that run,
// offering the option again.
func TestOneMoreTraversalQueuesTheExhaustedEdgesTarget(t *testing.T) {
	d := newDevWorldV8(t)
	impl, commit, review := reviewChangesThrice(t, d)
	if g := d.openGate(); !jsonEqual(t, g.Options, edgeBoundOptions(t, false)) || string(g.DefaultOption) != gateKinds(t)["failure"].deflt {
		t.Fatalf("review edge gate options %s default %s, want the contract's %s without rebase_retry, default %s",
			mustJSON(t, g.Options), g.DefaultOption, mustJSON(t, edgeBoundOptions(t, false)), gateKinds(t)["failure"].deflt)
	}

	extra := d.traverseOnce("implement")
	job := d.admit(extra)
	stageResultFrom(t, job, review, "review", "changes")
	wantCheckout(t, job, commit, impl)
	if in := job.Spec.Agent.Inputs; in.GateAnswer != nil || in.PreviousFailure != nil || in.ExtendBudgetS != nil {
		t.Fatalf("traversed implement inputs %+v, want no gate answer, failure or budget: it is the edge's own run", in)
	}

	next := output(extra, commit, sha("5"))
	d.finish(extra, implSchema, contract.StageOutcomeDone, implBody("done"), next)
	check := d.next(extra, "check")
	d.admit(check)
	d.finish(check, checkSchema, contract.StageOutcomePassed, checkBody("passed", next.Commit), nil)
	again := d.next(check, "review")
	wantCheckout(t, d.admit(again), next.Commit, extra)
	r := d.finish(again, reviewSchemaOf(d), "changes", reviewBody("changes", finding("a.go", 4, "blocking", "Wrong again.")), nil)
	if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
		t.Fatalf("the review after one more traversal created %d runs, want none: the grant was one traversal", len(created))
	}
	g := edgeBoundGate(t, d.world, again, "review", "changes")
	if !jsonEqual(t, g.Options, edgeBoundOptions(t, false)) {
		t.Fatalf("second edge gate options %s, want %s", mustJSON(t, g.Options), mustJSON(t, edgeBoundOptions(t, false)))
	}
}

// An exhausted check edge (dev.repo-lite's failed checks back to implement): one_more_traversal queues implement with
// the failed check's result, continuing from the newest implement output; a pass then goes on to delivery as usual.
func TestOneMoreTraversalOnAnExhaustedCheckEdge(t *testing.T) {
	d := newDevWorld(t, "dev.repo-lite")
	impl := d.submit()
	d.admit(impl)
	out := output(impl, sha("0"), sha("1"))
	d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), out)
	var check contract.UUID
	for round, digit := range []string{"2", "3", ""} {
		check = d.next(impl, "check")
		d.admit(check)
		d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", out.Commit), nil)
		if round == 2 {
			break
		}
		impl = d.next(check, "implement")
		d.admit(impl)
		out = output(impl, out.Commit, sha(digit))
		d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), out)
	}
	g := edgeBoundGate(t, d.world, check, "check", "failed", "2")
	if !jsonEqual(t, g.Options, edgeBoundOptions(t, true)) {
		t.Fatalf("check edge gate options %s, want the contract's %s", mustJSON(t, g.Options), mustJSON(t, edgeBoundOptions(t, true)))
	}

	extra := d.traverseOnce("implement")
	job := d.admit(extra)
	stageResultFrom(t, job, check, "check", contract.StageOutcomeFailed)
	wantCheckout(t, job, out.Commit, impl)
	fixed := output(extra, out.Commit, sha("4"))
	d.finish(extra, devSchema, contract.StageOutcomeDone, devBody("done"), fixed)
	passed := d.next(extra, "check")
	wantCheckout(t, d.admit(passed), fixed.Commit, extra)
	d.finish(passed, checkSchema, contract.StageOutcomePassed, checkBody("passed", fixed.Commit), nil)
	d.next(passed, "deliver")
	if open := d.openGate(); open != nil {
		t.Fatalf("open gate %+v after a passing check, want none", *open)
	}
}

// A gate no exhausted edge opened leaves one_more_traversal out, and answering it there is unknown_option with the gate
// still open and the task blocked: a research run's ladder, a check that could not start, a review's decision.
func TestOneMoreTraversalIsOfferedOnlyOnAnEdgeBoundGate(t *testing.T) {
	option := traversalOption(t)
	refused := func(t *testing.T, w *world, g contract.GateRecord) {
		t.Helper()
		w.advance(time.Minute)
		w.reject(w.answered(g.ID, option, reviewer), contract.RejectReasonUnknownOption)
		if open := w.openGate(); open == nil || open.ID != g.ID {
			t.Fatalf("open gate %+v after a refused one_more_traversal, want %s still open", open, g.ID)
		}
		w.mustTask(contract.TaskStateBlocked)
	}
	t.Run("a research run's ladder", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		w.accept(w.endedFail(r, contract.FailureClassAuth, w.sig(), nil))
		g := w.openGate()
		if !jsonEqual(t, g.Options, failureOptions(t, false)) {
			t.Fatalf("ladder gate options %s, want %s", mustJSON(t, g.Options), mustJSON(t, failureOptions(t, false)))
		}
		refused(t, w, *g)
	})
	t.Run("a check that could not start", func(t *testing.T) {
		d := newDevWorld(t, "dev.repo-lite")
		toCheckGate(t, d)
		g := d.openGate()
		if !jsonEqual(t, g.Options, failureOptions(t, true)) {
			t.Fatalf("check gate options %s, want %s", mustJSON(t, g.Options), mustJSON(t, failureOptions(t, true)))
		}
		refused(t, d.world, *g)
	})
	t.Run("a review's decision", func(t *testing.T) {
		d := newDevWorldV8(t)
		_, _, _, review := devToReview(t, d)
		d.admit(review)
		d.finish(review, reviewSchemaOf(d), contract.StageOutcomeBlocked, reviewBody("blocked"), nil)
		g := d.openGate()
		if g == nil || g.Kind != contract.GateKindDecision {
			t.Fatalf("open gate %+v, want the review's decision gate", g)
		}
		refused(t, d.world, *g)
	})
}

// one_more_traversal carries no extend_budget_s: an answer pairing them is schema_invalid with the gate still open, and
// extend_budget on the same gate still needs its seconds and reruns the gate's own stage, not the edge's target.
func TestOneMoreTraversalTakesNoBudget(t *testing.T) {
	d := newDevWorldV8(t)
	_, _, review := reviewChangesThrice(t, d)
	g := d.openGate()
	d.advance(time.Minute)
	d.reject(d.answeredExt(g.ID, traversalOption(t), reviewer, ptr(1800)), contract.RejectReasonSchemaInvalid)
	d.reject(d.answeredExt(g.ID, "extend_budget", reviewer, nil), contract.RejectReasonSchemaInvalid)
	if open := d.openGate(); open == nil || open.ID != g.ID {
		t.Fatalf("open gate %+v after refused answers, want %s still open", open, g.ID)
	}
	d.accept(d.answeredExt(g.ID, "extend_budget", reviewer, ptr(1800)))
	if cur := d.task().CurrentStage; cur == nil || *cur != "review" {
		t.Fatalf("queued at %v after extend_budget, want review, the stage whose run %s opened the gate", cur, review)
	}
}
