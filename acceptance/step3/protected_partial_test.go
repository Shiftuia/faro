package step3_test

// A protected refusal keeps its tree (task 70469) through the pure core: an rw-main run whose harvest refused nothing
// but protected-path edits ends failed(permission_violation) carrying a partial_output with protected_edit (the paths,
// the sanitised diff and the run's own reason). That end never ladders: it opens one failure gate at once, source
// protected_partial, offering approve_protected, reject_protected and cancel in that order, reject_protected the shown
// default with no deadline. The answer drives the stage's next attempt, which continues from the partial with
// continuation.protected naming the verdict and the paths: approve only on an explicit approve_protected on that run,
// reject on reject_protected, its reason the job's gate_answer. cancel ends the task. A permission_violation that
// kept no partial ladders as before.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

const (
	// protectedReason is the scripted run's own account of its protected edit, its result's summary.
	protectedReason = "AC-1 needs the new enum value, so I added it to the contract."
	// protectedDiff is the partial's protected edit of protectedPath as git prints it.
	protectedDiff = "diff --git a/" + protectedPath + " b/" + protectedPath + "\n--- a/" + protectedPath + "\n+++ b/" +
		protectedPath + "\n@@ -1 +1 @@\n-{\"version\": 1}\n+{\"version\": 2}\n"
	// ownerReason is the owner's reason on a reject_protected answer.
	ownerReason = "The contract stays as it is: AC-1 holds with the existing version field."
)

// protectedOnly reports the failure options offered only on a protected_partial gate.
func protectedOnly(id string) bool {
	return id == string(contract.OptionsFailureApproveProtected) || id == string(contract.OptionsFailureRejectProtected)
}

// protectedPartialAt is the partial_output of a protected refusal of run: commit cut from base holding the whole tree,
// its protected edit of protectedPath with the run's reason.
func protectedPartialAt(run contract.UUID, base, commit contract.GitSHA) *contract.PartialOutput {
	p := partialAt(run, base, commit, nil)
	p.ProtectedEdit = &contract.PartialOutputProtectedEdit{Paths: []contract.RelPath{protectedPath}, Diff: protectedDiff,
		Reason: protectedReason}
	return p
}

// refusedProtected starts run (already admitted) and ends it failed(permission_violation) naming protectedPath,
// carrying partial (nil: none).
func (d *devWorld) refusedProtected(run contract.UUID, partial *contract.PartialOutput) result {
	d.t.Helper()
	d.advance(time.Second)
	d.accept(d.started(run, d.newLeaseRef(run)))
	d.advance(time.Minute)
	in := d.endedFailNaming(run, contract.FailureClassPermissionViolation, d.sig(), vErr(protectedPath, "protected"))
	p := in.Payload.(contract.EventPayloadStageRunEnded)
	p.Failure.PartialOutput = partial
	in.Payload = p
	return d.accept(in)
}

// answerProtected answers the open gate option with reason and claims implement, the stage whose run opened it,
// returning the new run.
func (d *devWorld) answerProtected(option contract.Key, reason string) contract.UUID {
	d.t.Helper()
	g := d.openGate()
	if g == nil {
		d.t.Fatalf("no open gate to answer %s\nhistory:\n%s", option, strings.Join(d.log, "\n"))
	}
	d.advance(time.Minute)
	in := d.answered(g.ID, option, reviewer)
	p := in.Payload.(contract.EventPayloadGateAnswered)
	p.Reason = ptr(contract.ReasonText(reason))
	in.Payload = p
	d.accept(in)
	d.mustTask(contract.TaskStateQueued)
	d.advance(time.Second)
	d.accept(d.claimed("implement"))
	return d.next("", "implement")
}

// wantProtectedGate requires the task blocked on one open failure gate on run, opened by its protected partial: source
// protected_partial naming protectedPath, approve_protected, reject_protected and cancel in that order with the
// contract's labels and effects, reject_protected the default, no deadline, and a question naming the path and the
// run's reason before the diff. No run follows it.
func wantProtectedGate(t *testing.T, d *devWorld, run contract.UUID) contract.GateRecord {
	t.Helper()
	g := d.openGate()
	if g == nil || g.Kind != contract.GateKindFailure || g.StageRunID == nil || *g.StageRunID != run {
		t.Fatalf("open gate %+v, want a failure gate on run %s\nhistory:\n%s", g, run, strings.Join(d.log, "\n"))
	}
	if g.Context.Source != contract.ContextSourceProtectedPartial || g.Context.StageRunID == nil || *g.Context.StageRunID != run ||
		!slices.Equal(g.Context.ProtectedPaths, []contract.RelPath{protectedPath}) {
		t.Fatalf("gate context %+v, want source protected_partial on run %s naming %s", g.Context, run, protectedPath)
	}
	var want []contract.Option
	for _, id := range []string{"approve_protected", "reject_protected", "cancel"} {
		for _, o := range gateKinds(t)["failure"].options {
			if o.id == id {
				want = append(want, contract.Option{ID: contract.Key(o.id), Label: contract.Label(o.label), Effect: contract.GateEffect(o.effect)})
			}
		}
	}
	if len(want) != 3 || !jsonEqual(t, g.Options, want) {
		t.Errorf("gate options %s, want %s", mustJSON(t, g.Options), mustJSON(t, want))
	}
	if g.DefaultOption != contract.Key(contract.OptionsFailureRejectProtected) || g.Deadline != nil {
		t.Errorf("gate default %s deadline %v, want reject_protected and none", g.DefaultOption, g.Deadline)
	}
	path, reason, diff := strings.Index(g.Question, protectedPath), strings.Index(g.Question, protectedReason),
		strings.Index(g.Question, "+{\"version\": 2}")
	if path < 0 || reason < 0 || diff < 0 || reason > diff {
		t.Errorf("gate question %q, want the path and the run's reason, then the diff", g.Question)
	}
	d.mustTask(contract.TaskStateBlocked)
	if last := d.last(); last != run {
		t.Fatalf("the protected refusal created run %s at %s, want none until the owner answers", last, d.run(last).Stage)
	}
	return *g
}

// wantProtectedVerdict requires job to continue from the partial 9 of run from on base 1 with continuation.protected
// holding verdict and protectedPath, and to carry the gate answer option with reason.
func wantProtectedVerdict(t *testing.T, job contract.Job, from contract.UUID,
	verdict contract.JobReposElemCheckoutContinuationProtectedVerdict, option contract.Key, reason string) {
	t.Helper()
	wantContinuation(t, job, sha("9"), from, sha("1"), nil)
	k := job.Repos[0].Checkout.Continuation
	if k.Protected == nil || k.Protected.Verdict != verdict || !slices.Equal(k.Protected.Paths, []contract.RelPath{protectedPath}) {
		t.Fatalf("continuation protected %+v, want verdict %s on %s", k.Protected, verdict, protectedPath)
	}
	a := job.Spec.Agent.Inputs.GateAnswer
	if a == nil || a.Option != option || a.Reason == nil || string(*a.Reason) != reason {
		t.Fatalf("gate answer %+v, want %s with the owner's reason %q", a, option, reason)
	}
}

// The protected refusal records its partial, protected edit included, and opens the owner's gate at once: no retry.
func TestAProtectedPartialOpensTheOwnersGateAtOnce(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	partial := protectedPartialAt(impl, sha("1"), sha("9"))
	d.refusedProtected(impl, partial)
	rec := d.run(impl)
	if rec.State != contract.StageRunStateFailed || optional(rec.FailureClass) != string(contract.FailureClassPermissionViolation) ||
		rec.Output != nil {
		t.Fatalf("the refused run %s(%s) with output %v, want failed(permission_violation) with none", rec.State,
			optional(rec.FailureClass), rec.Output)
	}
	if !jsonEqual(t, rec.PartialOutput, partial) {
		t.Fatalf("the refused run's partial_output %s, want %s", mustJSON(t, rec.PartialOutput), mustJSON(t, partial))
	}
	wantProtectedGate(t, d, impl)
}

// A permission_violation that kept no partial still takes the ladder's one retry, fresh, and opens no gate.
func TestAPermissionViolationWithoutAPartialStillRetries(t *testing.T) {
	d := newDevWorldV9(t)
	tests, impl := v9Tests(t, d)
	d.admit(impl)
	d.refusedProtected(impl, nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("gate %+v opened, want the ladder's retry", *g)
	}
	wantFresh(t, d.admitRetry(d.next(impl, "implement")), tests)
}

// approve_protected continues from the partial with the edits approved; the stage then goes on as after any done.
func TestApproveProtectedContinuesFromThePartialWithTheEditsApproved(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	d.refusedProtected(impl, protectedPartialAt(impl, sha("1"), sha("9")))
	wantProtectedGate(t, d, impl)
	next := d.answerProtected("approve_protected", "The contract change is mine now.")
	wantProtectedVerdict(t, d.admit(next), impl, contract.JobReposElemCheckoutContinuationProtectedVerdictApprove,
		"approve_protected", "The contract change is mine now.")
	d.finish(next, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(next, sha("1"), sha("2")))
	wantCheckout(t, d.admit(d.next(next, "check")), sha("2"), next)
}

// reject_protected continues from the partial with the edits to be reverted, the owner's reason its gate answer.
func TestRejectProtectedContinuesFromThePartialWithTheEditsReverted(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	d.refusedProtected(impl, protectedPartialAt(impl, sha("1"), sha("9")))
	wantProtectedGate(t, d, impl)
	next := d.answerProtected("reject_protected", ownerReason)
	wantProtectedVerdict(t, d.admit(next), impl, contract.JobReposElemCheckoutContinuationProtectedVerdictReject,
		"reject_protected", ownerReason)
}

// cancel ends the task with no further run.
func TestCancelOnAProtectedPartialEndsTheTask(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	d.refusedProtected(impl, protectedPartialAt(impl, sha("1"), sha("9")))
	g := wantProtectedGate(t, d, impl)
	d.advance(time.Minute)
	d.accept(d.answered(g.ID, "cancel", reviewer))
	d.mustTask(contract.TaskStateCancelled)
	if last := d.last(); last != impl {
		t.Fatalf("cancel created run %s at %s, want none", last, d.run(last).Stage)
	}
}

// The verdict is the newest answer on the run the continuation comes from: an approved continuation that is refused
// for protected edits again and rejected continues rejected, and one stopped at a limit with a plain partial carries no
// verdict at all.
func TestTheProtectedVerdictIsTheNewestAnswerOnTheContinuedRun(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	d.refusedProtected(impl, protectedPartialAt(impl, sha("1"), sha("9")))
	approved := d.answerProtected("approve_protected", "Accepted.")
	d.admit(approved)
	d.refusedProtected(approved, protectedPartialAt(approved, sha("1"), sha("9")))
	wantProtectedGate(t, d, approved)
	rejected := d.answerProtected("reject_protected", ownerReason)
	wantProtectedVerdict(t, d.admit(rejected), approved, contract.JobReposElemCheckoutContinuationProtectedVerdictReject,
		"reject_protected", ownerReason)
	d.limitedInAnHour(rejected, partialAt(rejected, sha("1"), sha("8"), nil))
	job := d.admitRetry(d.next(rejected, "implement"))
	wantContinuation(t, job, sha("8"), rejected, sha("1"), nil)
	if k := job.Repos[0].Checkout.Continuation; k.Protected != nil {
		t.Fatalf("continuation of a plain limit partial carries protected %+v, want none", *k.Protected)
	}
}
