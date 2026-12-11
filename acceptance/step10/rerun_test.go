package step10_test

// implement's rerun through the writer, the dispatcher, the container worker and its harvest on local Git (task
// 4555; live hostres #3505, stage run 01a25369-219e-73ba-b9ce-d922122bf9c4: integrate's check failed on the merged tree
// under host load, implement found no defect, re-ran the check green on the unchanged tree and ended done with no
// change, which the harvest refused as harvest_refused(no_change), stopping the task at a gate). An implement run that
// answers a red check on the merged tree and changes nothing may end rerun with its evidence: the harvest records no
// output and integrate lands the change already checked once more. A done result with no change is still refused, a
// rerun on a changed tree is refused, and a second red check on the merged tree opens the failure gate. The failed
// integrate result keeps the go test FAIL lines of the whole output, not only its tail.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// rerunDeclaration is landingDeclaration with dev.repo v8's implement stage (its result schema has rerun)
// and edge implement.rerun as shipped, active and named devProbe; test_wrong, which no script ends with, goes to the
// check as an ordinary edge since the declaration has no test author.
func rerunDeclaration(t *testing.T) []byte {
	t.Helper()
	var d, dev map[string]any
	must(t, json.Unmarshal(landingDeclaration(t), &d))
	must(t, json.Unmarshal(shipped.Released(t, "dev.repo", 8), &dev))
	var impl map[string]any
	for _, s := range dev["stages"].([]any) {
		if m := s.(map[string]any); m["id"] == "implement" {
			impl = m
		}
	}
	impl["input_from"] = []any{"implement", "check", "integrate"}
	delete(impl["agent"].(map[string]any), "protect_outputs_of")
	// Without a test author, no rule may name write_tests or return a protected edit to it.
	if rules, ok := impl["agent"].(map[string]any)["outcomes"].(map[string]any); ok {
		for _, r := range rules {
			delete(r.(map[string]any), "tree_policy_after")
			delete(r.(map[string]any), "protected_edit")
		}
	}
	d["stages"].([]any)[0] = impl
	edges := d["edges"].([]any)
	for _, e := range dev["edges"].([]any) {
		if m := e.(map[string]any); m["from"] == "implement" && m["on"] == "rerun" {
			edges = append(edges, m)
		}
	}
	if len(edges) != len(d["edges"].([]any))+1 {
		t.Fatal("the shipped dev.repo has no implement.rerun edge")
	}
	edges = append(edges, map[string]any{"from": "implement", "on": "test_wrong",
		"to": map[string]any{"stage": "check", "gate": nil, "end": nil}})
	d["edges"] = edges
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// changeSummary is the summary of the change's own implement run, which the landing's message carries.
const changeSummary = "Added the note."

// changing is the first implement step: it writes the note and ends done.
func changing() agentStep {
	return agentStep{stage: "implement", edit: addNote,
		result: map[string]any{"summary": changeSummary, "test_wrong": nil, "rerun": nil}}
}

// rerunning is an implement step ending rerun with its evidence after edit (unchanged for a true rerun).
func rerunning(edit func(t *testing.T, ws string)) agentStep {
	return agentStep{stage: "implement", edit: edit, result: map[string]any{"status": "rerun",
		"summary":    "The merged tree's check failed under host load; it passes re-run on the unchanged tree.",
		"test_wrong": nil, "rerun": map[string]any{
			"failed":  "TestLeaseReclaim in ./acceptance/step4 on the merged tree.",
			"reran":   "go test -count=1 ./acceptance/step4/\nmake check",
			"results": "ok\tfixture/acceptance/step4\t229.120s\nmake check: exit 0"}}}
}

// failLines are the go test FAIL lines of redMergedOutput, in its order.
var failLines = []string{
	"--- FAIL: TestLeaseReclaim (229.01s)",
	"    --- FAIL: TestLeaseReclaim/after_restart (0.00s)",
	"FAIL",
	"FAIL\tfixture/acceptance/step4\t229.120s",
	"\t--- FAIL: TestTable (0.00s)",
}

// redMergedOutput is a red check's output on the merged tree whose FAIL lines come before 20000 bytes of INFO lines, so
// none of them is in the 16384-byte tail; INFO lines that only mention FAIL, a CRLF ending and the make error are no
// FAIL lines.
func redMergedOutput() string {
	var b strings.Builder
	b.WriteString("=== RUN   TestLeaseReclaim\n--- FAIL: TestLeaseReclaim (229.01s)\n")
	b.WriteString("    reclaim_test.go:88: lease 01a2 still granted after 229 s\n")
	b.WriteString("    --- FAIL: TestLeaseReclaim/after_restart (0.00s)\r\n")
	b.WriteString("INFO reclaim: FAIL count=0\n")
	b.WriteString("FAIL\nFAIL\tfixture/acceptance/step4\t229.120s\n")
	b.WriteString("ok  \tfixture/store\t0.512s\n\t--- FAIL: TestTable (0.00s)\n")
	for b.Len() < 20000+300 {
		b.WriteString("INFO lease granted session=01a25369-219e-73ba-b9ce-d922122bf9c4 slot=4\n")
	}
	b.WriteString("make: *** [Makefile:6: check] Error 1\n")
	return b.String()
}

// redThenGreen is a beforeIntegrate hook: the first integrate run's check writes redMergedOutput, later ones "ok".
func redThenGreen(t *testing.T, fake fakePodman, n int, _ contract.Job) {
	if n == 0 {
		fake.put(t, "check-stdout", redMergedOutput())
		return
	}
	fake.put(t, "check-stdout", "ok\n")
}

// A red check on the merged tree returns to implement, which changes nothing and ends rerun: the run succeeds on rerun
// with no output and no out ref, and integrate runs again at once on the commit the check passed, with no check,
// review or delivery between, and lands it with the change's own summary; the failed result kept every FAIL line of
// the output though none was in its tail.
func TestARerunAfterARedMergedCheckLandsTheCheckedChange(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: rerunDeclaration(t), integrateExits: []string{"3"},
			tasks:           []landingTask{{title: "Add a note", steps: []agentStep{changing(), rerunning(unchanged)}}},
			beforeIntegrate: redThenGreen})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate", "implement", "integrate")

		failed := integrateOutcome(t, runs[3], contract.IntegrateStatusFailed)
		if failed.Check == nil || !slices.Equal(failed.Check.FailLines, failLines) {
			t.Fatalf("failed check %+v, want the FAIL lines %q", failed.Check, failLines)
		}
		if strings.Contains(failed.Check.LogTail, "FAIL") || len(failed.Check.LogTail) == 0 {
			t.Fatalf("the fixture's tail %q holds a FAIL line: the test proves nothing beyond the tail", failed.Check.LogTail)
		}
		wantReturnedInput(t, out, runs[4], runs[3])

		rerun := runs[4]
		if rerun.State != contract.StageRunStateSucceeded || rerun.RoutingKey == nil || *rerun.RoutingKey != "rerun" ||
			rerun.Output != nil {
			t.Fatalf("rerun run %s(%s) key %v with output %v, want succeeded on rerun with none", rerun.State,
				optional(rerun.FailureClass), rerun.RoutingKey, rerun.Output)
		}
		if got := refIn(t, repo.Path, outRefOf(rerun.ID)); got != "" {
			t.Errorf("the rerun left an out ref at %s", got)
		}
		checked := checkVerdict(t, runs[1], contract.CheckStatusPassed).Commit
		second := out.jobs[runs[5].ID]
		if co := second.Repos[0].Checkout; co == nil || co.Commit != checked || co.FromRun != runs[1].ID {
			t.Fatalf("second integrate checkout %+v, want check run %s's commit %s", co, runs[1].ID, checked)
		}

		commit := wantLanded(t, integrateOutcome(t, runs[5], contract.IntegrateStatusLanded), 1)
		live := string(*repo.LivePath)
		equal(t, "landed parents", parentsOf(t, live, commit), m0)
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m0, commit), "notes/change.txt")
		equal(t, "landing message", strings.TrimSpace(git(t, live, "log", "-1", "--format=%B", commit)), commitMessage(d.Task, changeSummary))
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		if o := d.Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		if len(d.Gates) != 0 {
			t.Fatalf("gates %+v, want none", d.Gates)
		}
		wantOnlyFastForwards(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}

// Without the outcome nothing changes: an implement run that answers a red merged check with done and no change is
// refused harvest_refused(no_change), recording nothing, its one retry (task 8796) reads the reason in its job, and
// the retry refused the same way stops the task at a failure gate with main untouched.
func TestADoneWithNoChangeAfterARedMergedCheckIsStillRefused(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		unchangedDone := agentStep{stage: "implement", edit: unchanged, result: map[string]any{"test_wrong": nil, "rerun": nil}}
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: rerunDeclaration(t), integrateExits: []string{"3"},
			tasks:           []landingTask{{title: "Add a note", steps: []agentStep{changing(), unchangedDone, unchangedDone}}},
			beforeIntegrate: redThenGreen})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate", "implement", "implement")
		refused := runs[4]
		if refused.State != contract.StageRunStateFailed || optional(refused.FailureClass) != string(contract.FailureClassHarvestRefused) ||
			refused.Output != nil {
			t.Fatalf("unchanged done %s(%s) with output %v, want failed(harvest_refused) with none", refused.State,
				optional(refused.FailureClass), refused.Output)
		}
		if got := refIn(t, repo.Path, outRefOf(refused.ID)); got != "" {
			t.Errorf("the refused harvest left its out ref at %s", got)
		}
		wantRetried(t, out.jobs, d, repo, runs[4], runs[5], contract.FailureClassHarvestRefused, "no_change")
		equal(t, "the remote's main", mainHead(t, repo), m0)
		equal(t, "live main", liveMain(t, repo), m0)
	})
}

// rerun asks for no change: on a changed tree the harvest refuses it as invalid_output, recording nothing; its one
// retry (task 8796) refused the same way opens a failure gate and integrate never runs again.
func TestARerunOnAChangedTreeIsRefused(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		edit := editFiles(map[string]string{"notes/fix.txt": "a fix after all\n"})
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: rerunDeclaration(t), integrateExits: []string{"3"},
			tasks:           []landingTask{{title: "Add a note", steps: []agentStep{changing(), rerunning(edit), rerunning(edit)}}},
			beforeIntegrate: redThenGreen})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate", "implement", "implement")
		refused := runs[4]
		if refused.State != contract.StageRunStateFailed || optional(refused.FailureClass) != string(contract.FailureClassInvalidOutput) ||
			refused.Output != nil {
			t.Fatalf("rerun on a changed tree %s(%s) with output %v, want failed(invalid_output) with none", refused.State,
				optional(refused.FailureClass), refused.Output)
		}
		if got := refIn(t, repo.Path, outRefOf(refused.ID)); got != "" {
			t.Errorf("the refused harvest left its out ref at %s", got)
		}
		wantRetried(t, out.jobs, d, repo, runs[4], runs[5], contract.FailureClassInvalidOutput, "changed")
		equal(t, "the remote's main", mainHead(t, repo), m0)
	})
}

// The merged tree's check failing again after the rerun opens the failure gate of integrate's failed edge on the
// second integrate run; the remote's main and the live_path's stay where they were and the task's branch is kept.
func TestASecondRedMergedCheckAfterARerunOpensAFailureGate(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		m0 := liveMain(t, repo)
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: rerunDeclaration(t), integrateExits: []string{"3", "3"},
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{changing(), rerunning(unchanged)}}},
			beforeIntegrate: func(t *testing.T, fake fakePodman, _ int, _ contract.Job) {
				fake.put(t, "check-stdout", redMergedOutput())
			}})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate", "implement", "integrate")
		integrateOutcome(t, runs[3], contract.IntegrateStatusFailed)
		second := integrateOutcome(t, runs[5], contract.IntegrateStatusFailed)
		if second.Check == nil || !slices.Equal(second.Check.FailLines, failLines) {
			t.Fatalf("second failed check %+v, want the FAIL lines %q", second.Check, failLines)
		}
		g := openFailureGate(d)
		if g == nil || g.StageRunID == nil || *g.StageRunID != runs[5].ID || g.Context.Source != contract.ContextSourceEdgeBound {
			t.Fatalf("open gate %+v, want a failure gate on the second integrate run from its edge's bound", g)
		}
		equal(t, "task state", d.Task.State, contract.TaskStateBlocked)
		equal(t, "the remote's main", mainHead(t, repo), m0)
		equal(t, "live main", liveMain(t, repo), m0)
		if taskBranches(t, repo) == "" {
			t.Error("no task branch is left in the live_path, want the delivered branch kept")
		}
	})
}
