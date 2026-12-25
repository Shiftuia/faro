package step3_test

// The protected handoff through the pure core (task 20166). dev.repo v12 routes an implementer's protected_edit (faro's
// faro/result.protected-edit.v1, which the worker stores in place of a done result whose protected edits it dropped)
// and an integrate run's conflict_protected to write_tests, each on an edge bounded twice before the failure gate;
// write_tests takes the result as its input, rebased onto the conflict's main for a conflict, makes or refuses the
// change and the task continues through implement. A declaration may point the same edges at a decision gate, where
// the owner answers from a question faro builds. No return is opened: the handoff is no test_wrong.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

const (
	// protectedPath is the contract the scripted implementer edits and main conflicts on.
	protectedPath = "contracts/api.json"
	// protectedSchema is faro's result of a run whose protected edits went on.
	protectedSchema = contract.OutputContractFaroResultProtectedEditV1
)

// protectedEditBody is faro's protected-edit result of an implement run that ended outcome with its own body, having
// changed protectedPath.
func protectedEditBody(outcome string, own map[string]any) map[string]any {
	return map[string]any{"status": "protected_edit", "outcome": outcome, "result": own,
		"paths": []any{protectedPath}, "truncated": false,
		"diff": "diff --git a/" + protectedPath + " b/" + protectedPath + "\n--- a/" + protectedPath + "\n+++ b/" +
			protectedPath + "\n@@ -1 +1 @@\n-{\"version\": 1}\n+{\"version\": 2}\n"}
}

// conflictProtectedBody is an integrate result naming a conflict on protectedPath against main.
func conflictProtectedBody(main contract.GitSHA) map[string]any {
	body := integrateBody("conflict", main, "")
	body["status"], body["paths"] = "conflict_protected", []any{protectedPath}
	m := body["members"].([]any)[0].(map[string]any)
	m["status"], m["paths"] = "conflict_protected", []any{protectedPath}
	return body
}

// handOn ends impl, admitted, on protected_edit recording its code from base to commit, and returns the write_tests
// run that takes it.
func handOn(t *testing.T, d *devWorld, impl contract.UUID, base, commit contract.GitSHA) contract.UUID {
	t.Helper()
	d.finish(impl, protectedSchema, contract.StageOutcomeProtectedEdit, protectedEditBody("done", v9Body("done")),
		output(impl, base, commit))
	if g := d.openGate(); g != nil {
		t.Fatalf("protected_edit opened gate %+v, want write_tests\nhistory:\n%s", *g, strings.Join(d.log, "\n"))
	}
	return d.next(impl, "write_tests")
}

// wantDonePolicy requires job's rule for done to hold policy.
func wantDonePolicy(t *testing.T, what string, job contract.Job, policy contract.TreePolicy) {
	t.Helper()
	if p := job.Spec.Agent.Outcomes["done"].TreePolicy; p == nil || *p != policy {
		t.Fatalf("%s job's done policy %v, want %s", what, p, policy)
	}
}

// An implement run ending protected_edit hands the test author the result: write_tests' job takes it whole as its
// input (faro's schema, the diff and the implementer's own result), checks out its recorded code and opens no test
// return; its done may then keep the tree, refusing. Its done with a change runs implement again on the author's
// tree, whose unchanged done is an empty commit.
func TestAProtectedEditHandsTheTestAuthorItsDiff(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	if rule := d.admitRule(impl, "done"); rule.ProtectedEdit == nil || *rule.ProtectedEdit != contract.StageOutcomeProtectedEdit {
		t.Fatalf("implement's rule for done %+v, want protected edits returned as protected_edit", rule)
	}
	author := handOn(t, d, impl, sha("1"), sha("2"))
	job := d.admit(author)
	stageResultFrom(t, job, impl, "implement", contract.StageOutcomeProtectedEdit)
	in := job.Spec.Agent.Inputs.StageResult
	if in.Schema != protectedSchema || in.Body["diff"] == nil || in.Body["result"] == nil {
		t.Fatalf("the author's input %+v, want faro's protected-edit result whole", in)
	}
	if c := job.Repos[0].Checkout; c == nil || c.Commit != sha("2") || c.FromRun != impl {
		t.Fatalf("the author's checkout %+v, want the implementer's code %s", c, sha("2"))
	}
	wantTestReturn(t, "handed write_tests", job, "", "")
	if !writesProtected(job) {
		t.Fatalf("handed write_tests job dev %+v, want writes_protected_paths", job.Dev)
	}
	wantDonePolicy(t, "handed write_tests", job, contract.TreePolicyAny)
	if job.Spec.Agent.Outcomes["test_right"].Allowed {
		t.Error("the handed author's job allows test_right, which answers only a test_wrong")
	}
	d.finish(author, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(author, sha("2"), sha("3")))
	again := d.next(author, "implement")
	job = d.admit(again)
	stageResultFrom(t, job, author, "write_tests", contract.StageOutcomeDone)
	if c := job.Repos[0].Checkout; c == nil || c.Commit != sha("3") {
		t.Fatalf("implement's checkout %+v, want the author's tree %s", c, sha("3"))
	}
	wantDonePolicy(t, "implement after the author", job, contract.TreePolicyEmptyCommit)
	wantTestReturn(t, "implement after the author", job, "", "")
}

// The author refuses by ending done on an unchanged tree, recording nothing: implement runs again on its own recorded
// code, the author's result its input.
func TestTheTestAuthorRefusesAHandedEditWithAnUnchangedDone(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	d.admit(impl)
	author := handOn(t, d, impl, sha("1"), sha("2"))
	d.admit(author)
	d.finish(author, testsSchema, contract.StageOutcomeDone, testsBody("done"), nil)
	again := d.next(author, "implement")
	job := d.admit(again)
	stageResultFrom(t, job, author, "write_tests", contract.StageOutcomeDone)
	if c := job.Repos[0].Checkout; c == nil || c.Commit != sha("2") || c.FromRun != impl {
		t.Fatalf("implement's checkout %+v, want its own recorded code %s", c, sha("2"))
	}
	wantDonePolicy(t, "implement after a refusal", job, contract.TreePolicyEmptyCommit)
}

// implement's protected_edit edge is bounded twice: the third protected_edit opens the edge-bound failure gate on
// that run instead of a third handoff.
func TestAThirdProtectedEditOpensTheEdgeBoundGate(t *testing.T) {
	d := newDevWorldV9(t)
	_, impl := v9Tests(t, d)
	commit := []contract.GitSHA{sha("2"), sha("3"), sha("4")}
	base := sha("1")
	for i := range 2 {
		d.admit(impl)
		author := handOn(t, d, impl, base, commit[i])
		base = commit[i]
		d.admit(author)
		d.finish(author, testsSchema, contract.StageOutcomeDone, testsBody("done"), nil)
		impl = d.next(author, "implement")
	}
	d.admit(impl)
	d.finish(impl, protectedSchema, contract.StageOutcomeProtectedEdit, protectedEditBody("done", v9Body("done")),
		output(impl, base, commit[2]))
	edgeBoundGate(t, d.world, impl)
}

// Core accepts protected_edit only as the declaration routes it: a result naming an outcome whose rule returns no
// protected edit (test_wrong), or any protected_edit under a declaration without the handoff (v8 as frozen), is
// failed(invalid_output) with the ladder's retry.
func TestAProtectedEditTheRulesDoNotReturnIsInvalidOutput(t *testing.T) {
	t.Run("from an outcome whose rule returns none", func(t *testing.T) {
		d := newDevWorldV9(t)
		_, impl := v9Tests(t, d)
		d.admit(impl)
		d.finish(impl, protectedSchema, contract.StageOutcomeProtectedEdit, protectedEditBody("test_wrong", v9Body("test_wrong")),
			output(impl, sha("1"), sha("2")))
		wantInvalidOutput(t, d, impl)
	})
	t.Run("under a declaration without the handoff", func(t *testing.T) {
		d := newDevWorldV8(t)
		tests := d.submit()
		d.admit(tests)
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		impl := d.next(tests, "implement")
		d.admit(impl)
		d.finish(impl, protectedSchema, contract.StageOutcomeProtectedEdit, protectedEditBody("done", implBody("done")),
			output(impl, sha("1"), sha("2")))
		wantInvalidOutput(t, d, impl)
	})
}

// An integrate job routes conflict_protected under v12, never under a declaration without the handoff; its
// conflict_protected goes to write_tests, whose job takes the integrate result as its input, checks out the newest
// implement output and rebases onto the conflict's main from the task's diff base, so Prepare keeps the markers for
// it. The author's resolution then runs implement without a rebase, its unchanged done an empty commit.
func TestAConflictOnAProtectedPathGoesToTheTestAuthorRebased(t *testing.T) {
	d := newDevWorldV9(t)
	impl, integ := v9ToIntegrate(t, d)
	job := d.admit(integ)
	if spec := job.Spec.Integrate; spec == nil || len(spec.Members) != 1 || spec.Members[0].ConflictProtected == nil || !*spec.Members[0].ConflictProtected {
		t.Fatalf("v12's integrate job part %+v, want conflict_protected routed on member", spec)
	}
	d.finish(integ, integrateSchema, contract.StageOutcomeConflictProtected, conflictProtectedBody(sha("e")), nil)
	if g := d.openGate(); g != nil {
		t.Fatalf("conflict_protected opened gate %+v, want write_tests", *g)
	}
	author := d.next(integ, "write_tests")
	job = d.admit(author)
	stageResultFrom(t, job, integ, "integrate", contract.StageOutcomeConflictProtected)
	if c := job.Repos[0].Checkout; c == nil || c.Commit != sha("2") || c.FromRun != impl {
		t.Fatalf("the author's checkout %+v, want implement's output %s", c, sha("2"))
	}
	wantRebase(t, job, sha("e"), sha("b"))
	wantTestReturn(t, "write_tests after a protected conflict", job, "", "")
	d.finish(author, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(author, sha("e"), sha("f")))
	again := d.next(author, "implement")
	job = d.admit(again)
	wantNoRebase(t, job, "implement after the author's resolution")
	wantDonePolicy(t, "implement after the author's resolution", job, contract.TreePolicyEmptyCommit)

	v8 := newDevWorldV8(t)
	_, _, _, plain := toIntegrate(t, v8)
	if spec := v8.admit(plain).Spec.Integrate; spec == nil || len(spec.Members) != 1 || (spec.Members[0].ConflictProtected != nil && *spec.Members[0].ConflictProtected) {
		t.Fatalf("v8's integrate job part %+v, want conflict_protected not routed on member", spec)
	}
}

// integrate's conflict_protected edge is bounded twice: the third protected conflict opens the edge-bound failure
// gate on that integrate run.
func TestAThirdProtectedConflictOpensTheEdgeBoundGate(t *testing.T) {
	d := newDevWorldV9(t)
	_, integ := v9ToIntegrate(t, d)
	mains := []string{"e", "f", "a"}
	resolved, rebuilt := []string{"5", "6"}, []string{"7", "8"}
	for i, main := range mains {
		d.admit(integ)
		r := d.finish(integ, integrateSchema, contract.StageOutcomeConflictProtected, conflictProtectedBody(sha(main)), nil)
		if i == len(mains)-1 {
			edgeBoundGate(t, d.world, integ)
			if created := derivedOf[contract.EventPayloadStageRunCreated](r.out); len(created) != 0 {
				t.Fatalf("the exhausted bound created %d runs, want none", len(created))
			}
			return
		}
		author := d.next(integ, "write_tests")
		d.admit(author)
		d.finish(author, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(author, sha(main), sha(resolved[i])))
		again := d.next(author, "implement")
		d.admit(again)
		d.finish(again, implSchemaOf(d), contract.StageOutcomeDone, v9Body("done"), output(again, sha(resolved[i]), sha(rebuilt[i])))
		_, integ = reviewedAndDelivered(t, d, again, sha(rebuilt[i]))
	}
}

// ownerGated is the shipped dev.repo (v15) whose two protected_return edges point at a decision gate instead, as an
// owner's declaration may: unbounded, as every gate edge is.
func ownerGated(t *testing.T) []byte {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(shipped.WorkType(t, "dev.repo"), &d); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range d["edges"].([]any) {
		m := e.(map[string]any)
		if handoff, _ := m["protected_return"].(bool); handoff {
			m["to"] = map[string]any{"stage": nil, "gate": "decision", "end": nil}
			delete(m, "max_traversals")
			delete(m, "exhausted")
			n++
		}
	}
	if n != 2 {
		t.Fatalf("the shipped dev.repo declares %d protected_return edges, want 2", n)
	}
	return mustJSON(t, d)
}

// wantOwnerGate requires one open decision gate on run whose context is faro's protected_edit naming protectedPath,
// whose question names it too, offering owner_resolved and cancel alone with cancel the default.
func wantOwnerGate(t *testing.T, d *devWorld, run contract.UUID) contract.GateRecord {
	t.Helper()
	g := d.openGate()
	if g == nil || g.Kind != contract.GateKindDecision || g.StageRunID == nil || *g.StageRunID != run {
		t.Fatalf("open gate %+v, want a decision gate on run %s\nhistory:\n%s", g, run, strings.Join(d.log, "\n"))
	}
	if g.Context.Source != contract.ContextSourceProtectedEdit || g.Context.StageRunID == nil || *g.Context.StageRunID != run ||
		!slices.Equal(g.Context.ProtectedPaths, []contract.RelPath{protectedPath}) {
		t.Fatalf("gate context %+v, want source protected_edit on run %s naming %s", g.Context, run, protectedPath)
	}
	if !strings.Contains(g.Question, protectedPath) {
		t.Errorf("gate question %q does not name %s", g.Question, protectedPath)
	}
	var ids []string
	for _, o := range g.Options {
		ids = append(ids, string(o.ID))
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"cancel", "owner_resolved"}) || g.DefaultOption != "cancel" {
		t.Errorf("gate options %q default %s, want cancel and owner_resolved, cancel the default", ids, g.DefaultOption)
	}
	d.mustTask(contract.TaskStateBlocked)
	return *g
}

// The same handoff pointed at a decision gate asks the owner, with no code beyond the declaration (AC-4): a
// protected_edit and a conflict_protected each open a decision gate on their run, built by faro from the result's
// paths, and write_tests never runs. owner_resolved resumes the stage whose run opened the gate, with the answer as
// its input.
func TestAProtectedHandoffToADecisionGateAsksTheOwner(t *testing.T) {
	raw := ownerGated(t)
	t.Run("an implementer's protected edit", func(t *testing.T) {
		d := newDevWorldOf(t, "dev.repo", raw)
		_, impl := v9Tests(t, d)
		d.admit(impl)
		d.finish(impl, protectedSchema, contract.StageOutcomeProtectedEdit, protectedEditBody("done", v9Body("done")),
			output(impl, sha("1"), sha("2")))
		g := wantOwnerGate(t, d, impl)
		d.advance(time.Minute)
		d.accept(d.answered(g.ID, "owner_resolved", reviewer))
		d.advance(time.Second)
		d.accept(d.claimed("implement"))
		again := d.next(impl, "implement")
		if a := d.admit(again).Spec.Agent.Inputs.GateAnswer; a == nil || a.Option != "owner_resolved" {
			t.Fatalf("the resumed implement's gate answer %+v, want owner_resolved", a)
		}
	})
	t.Run("a conflict on a protected path", func(t *testing.T) {
		d := newDevWorldOf(t, "dev.repo", raw)
		_, integ := v9ToIntegrate(t, d)
		d.admit(integ)
		d.finish(integ, integrateSchema, contract.StageOutcomeConflictProtected, conflictProtectedBody(sha("e")), nil)
		wantOwnerGate(t, d, integ)
		if last := d.last(); last != integ {
			t.Fatalf("the protected conflict created run %s at %s, want none until the owner answers", last, d.run(last).Stage)
		}
	})
}
