package step3_test

// Rebase and retry through the pure core: a failure gate on a check run also offers rebase_retry (effect
// rebase_resume), and no other gate does; its answer queues the check like retry, whose start job names the same input
// commit with rebase and the task's diff base, so Prepare checks the task's change on the main branch's current head.
// The rebased check records that commit as its output, which the delivery and a following implement take; a change
// that does not apply ends rebase_conflict, which opens a failure gate at once.

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// failureOptions is the contract's failure options in contract order for a gate no exhausted edge opened, those of
// effect rebase_resume only onCheck, none of effect edge_resume (one_more_traversal_test.go has edgeBoundOptions) and
// none a protected_partial gate alone offers (protected_partial_test.go).
func failureOptions(t *testing.T, onCheck bool) []contract.Option {
	t.Helper()
	var out []contract.Option
	for _, o := range gateKinds(t)["failure"].options {
		if o.effect == string(contract.GateEffectRebaseResume) && !onCheck || o.effect == string(contract.GateEffectEdgeResume) ||
			protectedOnly(o.id) {
			continue
		}
		out = append(out, contract.Option{ID: contract.Key(o.id), Label: contract.Label(o.label), Effect: contract.GateEffect(o.effect)})
	}
	return out
}

// rebaseOption is the id of the contract's one failure option of effect rebase_resume.
func rebaseOption(t *testing.T) contract.Key {
	t.Helper()
	var ids []contract.Key
	for _, o := range gateKinds(t)["failure"].options {
		if o.effect == string(contract.GateEffectRebaseResume) {
			ids = append(ids, contract.Key(o.id))
		}
	}
	if len(ids) != 1 || ids[0] != "rebase_retry" {
		t.Fatalf("failure options of effect rebase_resume %v, want rebase_retry alone", ids)
	}
	return ids[0]
}

// failRun starts run and ends it failed with class.
func (d *devWorld) failRun(run contract.UUID, class contract.FailureClass) result {
	d.t.Helper()
	d.advance(time.Second)
	d.accept(d.started(run, d.newLeaseRef(run)))
	d.advance(time.Minute)
	return d.accept(d.endedFail(run, class, d.sig(), nil))
}

// toCheckGate drives dev.repo-lite through an implement run recording out (base sha 0) and a check run that cannot
// start (toolchain_missing), which opens a failure gate at once, returning the implement and check runs.
func toCheckGate(t *testing.T, d *devWorld) (impl, check contract.UUID, out *contract.StageOutput) {
	t.Helper()
	impl = d.submit()
	d.admit(impl)
	out = output(impl, sha("0"), sha("1"))
	d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), out)
	check = d.next(impl, "check")
	d.admit(check)
	d.failRun(check, contract.FailureClassToolchainMissing)
	if g := d.openGate(); g == nil || g.Kind != contract.GateKindFailure || g.StageRunID == nil || *g.StageRunID != check {
		t.Fatalf("open gate %+v, want a failure gate on the check run %s", g, check)
	}
	return impl, check, out
}

// answerGate answers the open gate with option and claims the stage the task is queued at, returning its new run.
func (d *devWorld) answerGate(option contract.Key, stage contract.Key) contract.UUID {
	d.t.Helper()
	d.advance(time.Minute)
	d.accept(d.answered(d.openGate().ID, option, reviewer))
	d.mustTask(contract.TaskStateQueued)
	if cur := d.task().CurrentStage; cur == nil || *cur != stage {
		d.t.Fatalf("queued at %v, want %s, the stage whose run opened the gate", cur, stage)
	}
	d.advance(time.Second)
	d.accept(d.claimed(stage))
	return d.next("", stage)
}

// wantRebasing requires job to check commit from run from with the task's diff base base, rebasing exactly when rebase.
func wantRebasing(t *testing.T, job contract.Job, commit contract.GitSHA, from contract.UUID, base contract.GitSHA, rebase bool) {
	t.Helper()
	equal(t, "job kind", job.Kind, contract.StageKindCheck)
	wantCheckout(t, job, commit, from)
	c := job.Repos[0].Checkout
	if !rebase {
		if c.Rebase != nil || c.DiffBase != nil {
			t.Fatalf("check checkout %+v, want neither rebase nor a diff base on a check of the recorded tree", *c)
		}
		return
	}
	if c.Rebase == nil || !*c.Rebase || c.DiffBase == nil || *c.DiffBase != base {
		t.Fatalf("check checkout %+v, want rebase true and diff base %s, the base of the task's oldest output", *c, base)
	}
}

// A failure gate offers rebase_retry exactly when its run is a check stage's: an exhausted check edge's gate and a
// check that could not start list every contract option in contract order; a research run's ladder gate and an
// implement run's gate leave it out, and answering it there is unknown_option with the gate still open.
func TestRebaseRetryIsOfferedOnlyOnACheckRunsFailureGate(t *testing.T) {
	option := rebaseOption(t)
	t.Run("an exhausted check edge", func(t *testing.T) {
		d := newDevWorld(t, "dev.repo-lite")
		impl := d.submit()
		d.admit(impl)
		out := output(impl, sha("0"), sha("1"))
		d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), out)
		for range 2 {
			check := d.next(impl, "check")
			d.admit(check)
			d.finish(check, checkSchema, contract.StageOutcomeFailed, checkBody("failed", out.Commit), nil)
			impl = d.next(check, "implement")
			d.admit(impl)
			d.finish(impl, devSchema, contract.StageOutcomeDone, devBody("done"), out)
		}
		third := d.next(impl, "check")
		d.admit(third)
		r := d.finish(third, checkSchema, contract.StageOutcomeFailed, checkBody("failed", out.Commit), nil)
		g := edgeBoundGate(t, d.world, third)
		opened := derivedOf[contract.EventPayloadGateOpened](r.out)
		if len(opened) != 1 || !jsonEqual(t, opened[0].Options, edgeBoundOptions(t, true)) || !jsonEqual(t, g.Options, edgeBoundOptions(t, true)) {
			t.Fatalf("check gate options %s, want the contract's %s", mustJSON(t, g.Options), mustJSON(t, edgeBoundOptions(t, true)))
		}
		equal(t, "default", string(g.DefaultOption), gateKinds(t)["failure"].deflt)
	})
	t.Run("a check that could not start", func(t *testing.T) {
		d := newDevWorld(t, "dev.repo-lite")
		toCheckGate(t, d)
		if g := d.openGate(); !jsonEqual(t, g.Options, failureOptions(t, true)) {
			t.Fatalf("check gate options %s, want the contract's %s", mustJSON(t, g.Options), mustJSON(t, failureOptions(t, true)))
		}
	})
	t.Run("a research run's ladder", func(t *testing.T) {
		w := newWorld(t)
		r := w.toRunning()
		w.accept(w.endedFail(r, contract.FailureClassAuth, w.sig(), nil))
		g := w.openGate()
		if !jsonEqual(t, g.Options, failureOptions(t, false)) {
			t.Fatalf("research gate options %s, want %s without rebase_retry", mustJSON(t, g.Options), mustJSON(t, failureOptions(t, false)))
		}
		w.advance(time.Minute)
		w.reject(w.answered(g.ID, option, reviewer), contract.RejectReasonUnknownOption)
		if open := w.openGate(); open == nil || open.ID != g.ID {
			t.Fatalf("open gate %+v after a refused rebase_retry, want %s still open", open, g.ID)
		}
		w.mustTask(contract.TaskStateBlocked)
	})
	t.Run("an implement run", func(t *testing.T) {
		d := newDevWorld(t, "dev.repo-lite")
		impl := d.submit()
		d.admit(impl)
		d.failRun(impl, contract.FailureClassToolchainMissing)
		g := d.openGate()
		if g == nil || g.StageRunID == nil || *g.StageRunID != impl || !jsonEqual(t, g.Options, failureOptions(t, false)) {
			t.Fatalf("implement gate %+v, want one on run %s with %s", g, impl, mustJSON(t, failureOptions(t, false)))
		}
		d.advance(time.Minute)
		d.reject(d.answered(g.ID, option, reviewer), contract.RejectReasonUnknownOption)
		d.mustTask(contract.TaskStateBlocked)
	})
}

// rebase_retry closes the gate resolved with its option and queues the check stage; the new check's start job names
// the newest implement output and its run, rebase true and the base of the task's oldest output as diff base. Neither
// the first check nor a later plain retry rebases: retry still checks the recorded tree.
func TestRebaseRetryQueuesTheCheckOnARebasingCheckout(t *testing.T) {
	d := newDevWorldV8(t)
	tests := d.submit()
	first := d.admit(tests)
	if first.Repos[0].Checkout != nil {
		t.Fatalf("write_tests checkout %+v, want none", first.Repos[0].Checkout)
	}
	d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
	impl := d.next(tests, "implement")
	d.admit(impl)
	d.finish(impl, implSchema, contract.StageOutcomeDone, implBody("done"), output(impl, sha("1"), sha("2")))
	check := d.next(impl, "check")
	wantRebasing(t, d.admit(check), sha("2"), impl, "", false)
	d.failRun(check, contract.FailureClassToolchainMissing)
	g := d.openGate()

	rebased := d.answerGate(rebaseOption(t), "check")
	closed := d.state.Gates[len(d.state.Gates)-1]
	if closed.ID != g.ID || closed.State != contract.GateStateResolved || closed.Answer == nil || closed.Answer.Option != "rebase_retry" {
		t.Fatalf("gate %+v, want %s resolved by rebase_retry", closed, g.ID)
	}
	wantRebasing(t, d.admit(rebased), sha("2"), impl, sha("b"), true)
	d.failRun(rebased, contract.FailureClassToolchainMissing)

	plain := d.answerGate("retry", "check")
	wantRebasing(t, d.admit(plain), sha("2"), impl, "", false)
}

// A rebased check that passes records the rebased commit as its output; the delivery takes that check's result, so the
// task's branch lands at the rebased commit.
func TestRebasedCheckIsWhatTheTaskDelivers(t *testing.T) {
	d := newDevWorld(t, "dev.repo-lite")
	toCheckGate(t, d)
	rebased := d.answerGate(rebaseOption(t), "check")
	d.admit(rebased)
	onMain := output(rebased, sha("8"), sha("9"))
	d.finish(rebased, checkSchema, contract.StageOutcomePassed, checkBody("passed", onMain.Commit), onMain)
	if got := d.run(rebased).Output; got == nil || !reflect.DeepEqual(*got, *onMain) {
		t.Fatalf("rebased check output %+v, want %+v", got, *onMain)
	}

	deliver := d.next(rebased, "deliver")
	dj := d.admit(deliver)
	if dj.Spec.Deliver == nil || dj.Spec.Deliver.SourceStageRunID != rebased ||
		dj.Spec.Deliver.Result.Body["commit"] != string(onMain.Commit) {
		t.Fatalf("deliver spec %+v, want the rebased check %s and its commit %s", dj.Spec.Deliver, rebased, onMain.Commit)
	}
	d.finish(deliver, contract.OutputContractFaroDeliveryV2, contract.StageOutcomeDelivered, localBranchBody(onMain.Commit), nil)
	d.mustTask(contract.TaskStateDone)
	outcomeIs(t, d.world, "checked")
	if ref := d.task().Outcome.DeliveryRef; ref == nil || !strings.HasSuffix(*ref, "@"+string(onMain.Commit)) {
		t.Fatalf("delivery ref %v, want the branch at the rebased commit %s", ref, onMain.Commit)
	}
}

// A rebased check that fails goes back to implement like any failed check, and that implement continues from the
// rebased commit, the newest output among its inputs, with the check's result as its input.
func TestImplementAfterARebasedCheckContinuesFromTheRebasedCommit(t *testing.T) {
	d := newDevWorld(t, "dev.repo-lite")
	toCheckGate(t, d)
	rebased := d.answerGate(rebaseOption(t), "check")
	d.admit(rebased)
	onMain := output(rebased, sha("8"), sha("9"))
	d.finish(rebased, checkSchema, contract.StageOutcomeFailed, checkBody("failed", onMain.Commit), onMain)
	if g := d.openGate(); g != nil {
		t.Fatalf("a first failed check opened gate %+v, want implement with traversals left", *g)
	}
	next := d.next(rebased, "implement")
	job := d.admit(next)
	wantCheckout(t, job, onMain.Commit, rebased)
	stageResultFrom(t, job, rebased, "check", contract.StageOutcomeFailed)
}

// A rebased check whose change does not apply on main ends rebase_conflict: no retry, a failure gate on that run at
// once naming the class, offering rebase_retry and retry again; the task stays blocked.
func TestRebaseConflictOpensAFailureGateAtOnce(t *testing.T) {
	d := newDevWorld(t, "dev.repo-lite")
	impl, _, out := toCheckGate(t, d)
	rebased := d.answerGate(rebaseOption(t), "check")
	d.admit(rebased)
	d.advance(time.Second)
	d.accept(d.started(rebased, d.newLeaseRef(rebased)))
	d.advance(time.Minute)
	sig := d.sig()
	res := d.accept(d.endedFail(rebased, contract.FailureClassRebaseConflict, sig, nil))
	mustFailureGate(t, d.world, res, rebased, contract.FailureClassRebaseConflict, sig)
	g := d.openGate()
	if !jsonEqual(t, g.Options, failureOptions(t, true)) {
		t.Fatalf("conflict gate options %s, want the contract's %s", mustJSON(t, g.Options), mustJSON(t, failureOptions(t, true)))
	}
	if r := d.run(rebased); r.Output != nil {
		t.Fatalf("failed rebased check recorded output %+v, want none", *r.Output)
	}
	again := d.answerGate(rebaseOption(t), "check")
	wantRebasing(t, d.admit(again), out.Commit, impl, sha("0"), true)
}
