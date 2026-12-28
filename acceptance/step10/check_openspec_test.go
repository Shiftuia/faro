package step10_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func builtWidgetChange() map[string]string {
	return map[string]string{
		"openspec/changes/demo-change/proposal.md":           "## Why\n\nWidgets change.\n",
		"openspec/changes/demo-change/tasks.md":              "## 1. Widgets\n\n- [x] 1.1 Update widgets\n- [x] 1.2 Test widgets\n",
		"openspec/changes/demo-change/specs/widgets/spec.md": "# widgets\n\nNew.\n",
	}
}

func TestTheCheckLeavesADesignOnlyOpenSpecChangeOpen(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		checkUnfinishedChange(t, "- [ ] 1.1 Implement controls\n", false)
	})
}

func TestTheCheckArchivesOnlyTheCompletedOpenSpecChange(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		checkUnfinishedChange(t, "- [x] 1.1 Add controls\n- [ ] 1.2 Wire up controls\n", true)
	})
}

func checkUnfinishedChange(t *testing.T, tasks string, withBuilt bool) {
	t.Helper()
	f, repo := landingFixture(t, integrating())
	files := map[string]string{}
	wantArchives := 0
	if withBuilt {
		files = builtWidgetChange()
		wantArchives = 1
	}
	const change = "openspec/changes/add-controls/"
	files[change+"proposal.md"] = "## Why\n\nAdd controls.\n"
	files[change+"tasks.md"] = "## 1. Controls\n\n" + tasks
	files[change+"specs/controls/spec.md"] = "# controls\n\nProposed.\n"
	out := runLandingFlow(t, f, landingFlow{repo: repo, tasks: []landingTask{
		{title: "Propose controls", steps: []agentStep{{stage: "implement", edit: editFiles(files)}}},
	}})
	runs := wantStages(t, out.details[0], "implement", "check", "deliver", "integrate")
	impl, check := runs[0], runs[1]
	verdict := checkVerdict(t, check, contract.CheckStatusPassed)
	if got := commandsIn(t, f, check.ID, "openspec"); got != wantArchives {
		t.Errorf("ran openspec %d times, want %d", got, wantArchives)
	}
	equal(t, "repo check invocations", commandsIn(t, f, check.ID, checkArgv[0]), 1)

	summary := strings.ToLower(verdict.LogTail)
	reason := strings.Contains(summary, "unchecked") || strings.Contains(summary, "incomplete") || strings.Contains(summary, "unfinished")
	if !strings.Contains(summary, "add-controls") || !reason {
		t.Errorf("check summary %q, want add-controls and the reason it stayed open", verdict.LogTail)
	}

	if impl.Output == nil {
		t.Fatal("implement recorded no output")
	}
	clone, checked := string(repo.Path), string(verdict.Commit)
	if withBuilt {
		equal(t, "archived widgets", git(t, clone, "show", checked+":openspec/specs/widgets/spec.md"), "# widgets\n\nNew.")
		equal(t, "completed change removed", git(t, clone, "ls-tree", checked, "openspec/changes/demo-change"), "")
	} else if check.Output != nil || verdict.Commit != impl.Output.Commit {
		t.Errorf("check output %+v, commit %s, want no archive commit over %s", check.Output, checked, impl.Output.Commit)
	}
	equal(t, "changes to the proposal or its live spec", git(t, clone, "diff", "--name-only",
		string(impl.Output.Commit), checked, "--", change, "openspec/specs/controls"), "")
	landed := wantLanded(t, integrateOutcome(t, runs[3], contract.IntegrateStatusLanded), 1, check.ID)
	equal(t, "landed tree", treeOf(t, string(*repo.LivePath), landed), treeOf(t, clone, checked))
}
