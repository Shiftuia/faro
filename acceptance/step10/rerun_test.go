package step10_test

// implement's rerun through the writer, the dispatcher, the container worker and its harvest on local Git (task
// 4555; live hostres #3505: the merged tree's check failed under host load, implement found no defect and ended done
// with no change, refused harvest_refused(no_change)). Since task 48775 the merged tree's check is the merged_check
// stage, run when main moved since the change's check: an implement run that answers its red verdict and changes
// nothing may end rerun with its evidence, the harvest records no output, and the merged check runs again on the same
// merged commit; its pass lands that tree. The step3 suite resolves the outcome rules (done must change the tree after
// a red merged check, rerun leaves it unchanged) and the edge's bound; acceptance/harvest applies each policy.
//
// `rerun_test.go` (task 4555, rerun) runs `landingFlow` (its new `declaration` field; `declaredSchemas` loads the
// shipped schemas a declaration names) over `rerunDeclaration`: `landingDeclaration` with the shipped `dev.repo`
// implement (`result.implement.v3`) and its `rerun` edge. The first integrate's check exits 3 writing go test FAIL
// lines (one with a CRLF ending) before 20000 bytes of INFO lines: the `faro/result.integrate.v2` result's
// `check.fail_lines` must hold exactly those lines, in order, without line endings, while its `log_tail` holds none; a
// green landing has `fail_lines: []`. An unchanged `rerun` succeeds with no output or out ref, the next integrate
// lands the passed check's commit with the change's own summary (step3 resolves the outcome rules and the edge's
// bound; `acceptance/harvest` applies each tree policy).

import (
	"encoding/json"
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
	impl["input_from"] = []any{"implement", "check", "integrate", "merged_check"}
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

// A main that moved since the check sends the merged commit to the merged check, which fails; implement, starting on
// that merged commit, changes nothing and ends rerun: the run succeeds on rerun with no output and no out ref, and the
// merged check runs again at once on the same merged commit, with no check, review or delivery between; it passes, and
// integrate lands exactly that tree, reusing it, with the change's own summary.
func TestARerunAfterARedMergedCheckLandsTheMergedTree(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := landingFixture(t, integrating())
		var m1 string
		out := runLandingFlow(t, f, landingFlow{repo: repo, declaration: rerunDeclaration(t), mergedExits: []string{"3"},
			tasks: []landingTask{{title: "Add a note", steps: []agentStep{changing(), rerunning(unchanged)}}},
			beforeIntegrate: func(t *testing.T, _ fakePodman, n int, _ contract.Job) {
				if n == 0 {
					m1 = laptopPush(t, repo, map[string]string{"laptop.txt": "pushed from the laptop\n"}, "the owner's push")
				}
			},
			beforeMergedCheck: func(t *testing.T, fake fakePodman, n int, _ contract.Job) {
				if n == 0 {
					fake.put(t, "check-stdout", "--- FAIL: TestLeaseReclaim (229.01s)\nFAIL\n")
					return
				}
				fake.put(t, "check-stdout", "ok\n")
			}})
		d := out.details[0]
		runs := wantStages(t, d, "implement", "check", "deliver", "integrate", "merged_check", "implement", "merged_check",
			"integrate")
		merged := wantUnchecked(t, repo, runs[3], m1)
		equal(t, "the red merged check's commit", string(checkVerdict(t, runs[4], contract.CheckStatusFailed).Commit), merged)

		rerun := runs[5]
		if rerun.State != contract.StageRunStateSucceeded || rerun.RoutingKey == nil || *rerun.RoutingKey != "rerun" ||
			rerun.Output != nil {
			t.Fatalf("rerun run %s(%s) key %v with output %v, want succeeded on rerun with none", rerun.State,
				optional(rerun.FailureClass), rerun.RoutingKey, rerun.Output)
		}
		if got := refIn(t, repo.Path, outRefOf(rerun.ID)); got != "" {
			t.Errorf("the rerun left an out ref at %s", got)
		}
		if co := out.jobs[runs[6].ID].Repos[0].Checkout; co == nil || string(co.Commit) != merged || co.FromRun != runs[3].ID {
			t.Fatalf("second merged check checkout %+v, want integrate run %s's merged commit %s", co, runs[3].ID, merged)
		}
		equal(t, "the second merged check's commit", string(checkVerdict(t, runs[6], contract.CheckStatusPassed).Commit), merged)

		commit := wantLanded(t, integrateOutcome(t, runs[7], contract.IntegrateStatusLanded), 1, runs[6].ID)
		live := string(*repo.LivePath)
		equal(t, "landed parents", parentsOf(t, live, commit), m1)
		equal(t, "the landed tree, the merged check's", treeOf(t, live, commit), treeOf(t, string(repo.Path), merged))
		equal(t, "the landing's change", git(t, live, "diff", "--name-only", m1, commit), "notes/change.txt")
		equal(t, "landing message", strings.TrimSpace(git(t, live, "log", "-1", "--format=%B", commit)), commitMessage(d.Task, changeSummary))
		equal(t, "the remote's main", mainHead(t, repo), commit)
		equal(t, "live main", liveMain(t, repo), commit)
		if o := d.Task.Outcome; o == nil || o.Code != "landed" {
			t.Fatalf("outcome %+v, want landed", o)
		}
		if len(d.Gates) != 0 {
			t.Fatalf("gates %+v, want none", d.Gates)
		}
		wantNoIntegrateContainer(t, f, d)
		wantOnlyFastForwards(t, repo)
		equal(t, "task branches left", taskBranches(t, repo), "")
	})
}
