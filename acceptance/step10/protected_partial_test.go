package step10_test

// A protected refusal keeps its tree (task 70469; live #70316, whose implementer finished the change and needed one
// edit of a contract-protected tool test) through the writer, the dispatcher, the container worker and its harvest on
// local Git. Under a rule that returns no protected edit (dev.repo v8's done, returnDeclaration), an implementer that
// writes its code beside an edit of the protected contract and ends done fails permission_violation naming the
// contract, but its whole tree is kept as a partial on its out ref with the protected paths, diff and its own reason,
// and one protected_partial failure gate asks the owner. approve_protected continues on a start Prepare built holding
// the edit, so an unchanged done lands one commit from the original base with both files; reject_protected continues
// with the edit reverted and the owner's reason as gate_answer, so the done records the code alone; cancel ends the
// task and leaves the ref to GC. A secret or a gitlink beside the protected edit keeps nothing, as before.

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// ownerReason is the owner's reason on a reject_protected answer.
const ownerReason = "The contract stays: AC-1 holds with the existing version field."

// codeAndContractEdit is the implementer's code beside its edit of the protected contract.
var codeAndContractEdit = map[string]string{"src/code.go": "package main // 70469\n", protectedContract: contractV2}

// protectedPartialFlow runs the v8 cut: write_tests writes the fixture test, implement writes codeAndContractEdit plus
// extra and ends done with implementerReason, and the protected gate is answered option with reason (nil: unanswered);
// then steps follow.
func protectedPartialFlow(t *testing.T, option contract.Key, reason string, extra map[string]string,
	then ...agentStep) (returnOutcome, contract.ConfigReposElem) {
	t.Helper()
	files := map[string]string{}
	for k, v := range codeAndContractEdit {
		files[k] = v
	}
	for k, v := range extra {
		files[k] = v
	}
	f, repo := contractFixture(t)
	steps := append([]agentStep{
		{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
		{"implement", editFiles(files), doneWithReason()},
	}, then...)
	return runReturnFlow(t, f, returnFlow{repo: repo, steps: steps, failureAnswer: option, failureReason: reason}), repo
}

// wantProtectedPartial requires run to have failed permission_violation naming the contract with no output, keeping a
// partial on its out ref, still there: one commit on base holding the code and the contract edit, its protected_edit
// naming the contract with its diff and the implementer's reason. It returns the partial.
func wantProtectedPartial(t *testing.T, out returnOutcome, repo contract.ConfigReposElem, run contract.StageRunRecord,
	base contract.GitSHA) contract.PartialOutput {
	t.Helper()
	if run.State != contract.StageRunStateFailed ||
		optional(run.FailureClass) != string(contract.FailureClassPermissionViolation) || run.Output != nil {
		t.Fatalf("implement %s(%s) with output %v, want failed(permission_violation) with none", run.State,
			optional(run.FailureClass), run.Output)
	}
	failure := runFailure(t, out, run)
	if len(failure.ValidatorErrors) != 1 || failure.ValidatorErrors[0].Path != protectedContract ||
		failure.ValidatorErrors[0].Keyword != "protected" {
		t.Errorf("the run's end failure %+v, want one protected error naming %s", failure, protectedContract)
	}
	p := run.PartialOutput
	if p == nil || p.ProtectedEdit == nil {
		t.Fatalf("the refused run's partial %+v, want one holding its protected edit", p)
	}
	equal(t, "the partial's base", p.Base, base)
	equal(t, "the partial's ref", p.Ref, outRefOf(run.ID))
	equal(t, "the partial's out ref after its run ended", refIn(t, repo.Path, p.Ref), string(p.Commit))
	equal(t, "the partial's parent", git(t, string(repo.Path), "rev-parse", string(p.Commit)+"^"), string(base))
	equal(t, "the partial's paths", changedPaths(t, repo.Path, string(base), string(p.Commit)),
		protectedContract+"\nsrc/code.go")
	pe := p.ProtectedEdit
	if len(pe.Paths) != 1 || pe.Paths[0] != protectedContract || pe.Truncated || pe.Reason != implementerReason ||
		!strings.Contains(pe.Diff, "+{\"version\": 2}") || !strings.Contains(pe.Diff, "-{\"version\": 1}") {
		t.Errorf("the partial's protected edit %+v, want %s with its diff and the implementer's reason", *pe, protectedContract)
	}
	return *p
}

// protectedGateOf requires the task's one gate to be the protected_partial failure gate on run, its question naming
// the contract and the implementer's reason, and returns it.
func protectedGateOf(t *testing.T, out returnOutcome, run contract.UUID) contract.GateRecord {
	t.Helper()
	if len(out.detail.Gates) != 1 {
		t.Fatalf("gates %+v, want the protected partial's one failure gate", out.detail.Gates)
	}
	g := out.detail.Gates[0]
	if g.Kind != contract.GateKindFailure || g.StageRunID == nil || *g.StageRunID != run ||
		g.Context.Source != contract.ContextSourceProtectedPartial {
		t.Fatalf("gate %+v, want a protected_partial failure gate on run %s", g, run)
	}
	for _, word := range []string{protectedContract, implementerReason} {
		if !strings.Contains(g.Question, word) {
			t.Errorf("gate question %q does not name %q", g.Question, word)
		}
	}
	return g
}

// wantProtectedContinuation requires run's job to check out the partial from from with continuation.protected
// holding verdict on the contract, the gate's answer as its gate_answer.
func wantProtectedContinuation(t *testing.T, out returnOutcome, run, from contract.UUID, partial contract.PartialOutput,
	verdict contract.JobReposElemCheckoutContinuationProtectedVerdict, option contract.Key, reason string) contract.Job {
	t.Helper()
	job := out.jobs[run]
	c := job.Repos[0].Checkout
	if c == nil || c.Commit != partial.Commit || c.FromRun != from || c.Continuation == nil || c.Continuation.Protected == nil {
		t.Fatalf("the continuation checks out %+v, want the partial %s from run %s with its protected verdict", c,
			partial.Commit, from)
	}
	if p := c.Continuation.Protected; p.Verdict != verdict || len(p.Paths) != 1 || p.Paths[0] != protectedContract {
		t.Fatalf("continuation protected %+v, want verdict %s on %s", *p, verdict, protectedContract)
	}
	if a := job.Spec.Agent.Inputs.GateAnswer; a == nil || a.Option != option || a.Reason == nil || string(*a.Reason) != reason {
		t.Fatalf("gate answer %+v, want %s with reason %q", a, option, reason)
	}
	if job.Dev == nil || job.Dev.Base == nil || *job.Dev.Base != partial.Base {
		t.Fatalf("the continuation's published dev %+v, want base %s", job.Dev, partial.Base)
	}
	return job
}

// approve_protected: the continuation finds the partial whole, on an approved dev.start that holds the contract edit
// alone on the original base; its unchanged done lands one commit from that base holding both files, and the check
// passes on it.
func TestApproveProtectedLandsTheEditWithTheCode(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		const approval = "The contract change is mine now."
		out, repo := protectedPartialFlow(t, "approve_protected", approval, nil, agentStep{"implement", unchanged, nil})
		runs := wantStages(t, out.detail, "write_tests", "implement", "implement", "check")
		impl, next := runs[1], runs[2]
		base := runs[0].Output.Commit
		partial := wantProtectedPartial(t, out, repo, impl, base)
		protectedGateOf(t, out, impl.ID)
		job := wantProtectedContinuation(t, out, next.ID, impl.ID, partial,
			contract.JobReposElemCheckoutContinuationProtectedVerdictApprove, "approve_protected", approval)
		equal(t, "the contract the continuation finds", out.found[next.ID][protectedContract], contractV2)
		equal(t, "the code the continuation finds", out.found[next.ID]["src/code.go"], codeAndContractEdit["src/code.go"])
		start := job.Dev.Start
		if start == nil || *start == base || *start == partial.Commit {
			t.Fatalf("the continuation's dev.start %v, want a start Prepare built holding the approved edit", start)
		}
		equal(t, "the approved start's change", changedPaths(t, repo.Path, string(base), string(*start)), protectedContract)
		if next.State != contract.StageRunStateSucceeded || next.Output == nil {
			t.Fatalf("the continuation %s(%s) with output %v, want succeeded with an output", next.State,
				optional(next.FailureClass), next.Output)
		}
		final := string(next.Output.Commit)
		equal(t, "the final output's base", next.Output.Base, base)
		equal(t, "the final commit's parent", git(t, string(repo.Path), "rev-parse", final+"^"), string(base))
		equal(t, "the final output's paths", changedPaths(t, repo.Path, string(base), final), protectedContract+"\nsrc/code.go")
		equal(t, "the landed contract", git(t, string(repo.Path), "show", final+":"+protectedContract), strings.TrimSpace(contractV2))
		wantChecked(t, out, runs[3], next.ID, next.Output.Commit)
	})
}

// reject_protected: the continuation finds the code with the contract as the base has it and the owner's reason as
// its gate answer; its unchanged done records the code alone, and the check passes on it.
func TestRejectProtectedContinuesWithTheEditReverted(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		out, repo := protectedPartialFlow(t, "reject_protected", ownerReason, nil, agentStep{"implement", unchanged, nil})
		runs := wantStages(t, out.detail, "write_tests", "implement", "implement", "check")
		impl, next := runs[1], runs[2]
		base := runs[0].Output.Commit
		partial := wantProtectedPartial(t, out, repo, impl, base)
		protectedGateOf(t, out, impl.ID)
		job := wantProtectedContinuation(t, out, next.ID, impl.ID, partial,
			contract.JobReposElemCheckoutContinuationProtectedVerdictReject, "reject_protected", ownerReason)
		if job.Dev.Start != nil {
			t.Fatalf("the rejected continuation's dev.start %s, want none: the stopped run had none", *job.Dev.Start)
		}
		equal(t, "the contract the continuation finds", out.found[next.ID][protectedContract], contractV1)
		equal(t, "the code the continuation finds", out.found[next.ID]["src/code.go"], codeAndContractEdit["src/code.go"])
		if next.State != contract.StageRunStateSucceeded || next.Output == nil {
			t.Fatalf("the continuation %s(%s) with output %v, want succeeded with an output", next.State,
				optional(next.FailureClass), next.Output)
		}
		final := string(next.Output.Commit)
		equal(t, "the final commit's parent", git(t, string(repo.Path), "rev-parse", final+"^"), string(base))
		equal(t, "the final output's paths", changedPaths(t, repo.Path, string(base), final), "src/code.go")
		wantChecked(t, out, runs[3], next.ID, next.Output.Commit)
	})
}

// cancel: the task ends cancelled with no further run, and the partial's ref stays for GC.
func TestCancelOnAProtectedPartialEndsTheTaskKeepingItsRef(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		out, repo := protectedPartialFlow(t, "cancel", "Not needed any more.", nil)
		runs := wantStages(t, out.detail, "write_tests", "implement")
		partial := wantProtectedPartial(t, out, repo, runs[1], runs[0].Output.Commit)
		protectedGateOf(t, out, runs[1].ID)
		if out.detail.Task.State != contract.TaskStateCancelled {
			t.Fatalf("task %s, want cancelled", out.detail.Task.State)
		}
		equal(t, "the partial's out ref after the cancel", refIn(t, repo.Path, partial.Ref), string(partial.Commit))
	})
}

// A protected edit beside a secret or a gitlink keeps nothing: the run fails as before, with no partial and no out
// ref, and no protected_partial gate opens.
func TestAProtectedEditBesideAnotherRefusalKeepsNothing(t *testing.T) {
	t.Parallel()
	source, _ := leakSource()
	for _, tc := range []struct {
		name  string
		extra map[string]string
		after func(t *testing.T, ws string)
		class contract.FailureClass
		// retried is whether the ladder runs implement once more before its gate.
		retried bool
	}{
		{"a secret", map[string]string{leakFile: source}, nil, contract.FailureClassSecretInOutput, false},
		{"a gitlink", nil, addNestedRepo, contract.FailureClassHarvestRefused, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := contractFixture(t)
				files := map[string]string{}
				for k, v := range codeAndContractEdit {
					files[k] = v
				}
				for k, v := range tc.extra {
					files[k] = v
				}
				edit := func(t *testing.T, ws string) {
					writeTree(t, ws, files)
					if tc.after != nil {
						tc.after(t, ws)
					}
				}
				steps := []agentStep{
					{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil},
					{"implement", edit, doneWithReason()},
				}
				stages := []contract.Key{"write_tests", "implement"}
				if tc.retried {
					steps = append(steps, agentStep{"implement", edit, doneWithReason()})
					stages = append(stages, "implement")
				}
				out := runReturnFlow(t, f, returnFlow{repo: repo, steps: steps})
				runs := wantStages(t, out.detail, stages...)
				wantFailedWithoutPartial(t, repo, runs[1], tc.class)
				for _, g := range out.detail.Gates {
					if g.Context.Source == contract.ContextSourceProtectedPartial {
						t.Errorf("gate %+v opened, want no protected_partial gate", g)
					}
				}
			})
		})
	}
}

// wantKeptForTheOwner requires run, the task's newest, to have failed permission_violation with no output, keeping a
// partial on its out ref whose protected edit names path, and the task's one gate to be the open protected_partial
// failure gate on it: no retry.
func wantKeptForTheOwner(t *testing.T, detail contract.TaskDetail, repo contract.ConfigReposElem, run contract.StageRunRecord,
	path contract.RelPath) {
	t.Helper()
	if run.State != contract.StageRunStateFailed ||
		optional(run.FailureClass) != string(contract.FailureClassPermissionViolation) || run.Output != nil {
		t.Fatalf("%s#%d %s(%s) with output %v, want failed(permission_violation) with none", run.Stage, run.Attempt,
			run.State, optional(run.FailureClass), run.Output)
	}
	p := run.PartialOutput
	if p == nil || p.ProtectedEdit == nil || !slices.Contains(p.ProtectedEdit.Paths, path) {
		t.Fatalf("%s#%d partial %+v, want one whose protected edit names %s", run.Stage, run.Attempt, p, path)
	}
	equal(t, "the refused run's partial ref", refIn(t, repo.Path, p.Ref), string(p.Commit))
	if runs := detail.StageRuns; runs[len(runs)-1].ID != run.ID {
		t.Fatalf("runs %q, want none after the protected refusal", ended(runs))
	}
	if g := detail.Gates; len(g) != 1 || g[0].Kind != contract.GateKindFailure || g[0].State != contract.GateStateOpen ||
		g[0].StageRunID == nil || *g[0].StageRunID != run.ID || g[0].Context.Source != contract.ContextSourceProtectedPartial {
		t.Fatalf("gates %+v, want one open protected_partial failure gate on %s#%d", g, run.Stage, run.Attempt)
	}
}
