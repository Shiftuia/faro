package worker

import (
	"context"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// checkSection is the Check section of the prompt an rw-main agent job with this stage, check argv and checkout gets.
func checkSection(t *testing.T, stage contract.Key, argv []string, checkout *contract.JobReposElemCheckout) string {
	t.Helper()
	const repo, commit = contract.Key("demo"), contract.GitSHA("1111111111111111111111111111111111111111")
	job := contract.Job{
		Stage: stage, Attempt: 1, Kind: contract.StageKindExecute, WorkspaceKind: contract.WorkspaceKindRwMain,
		Repos: []contract.JobReposElem{{RepoID: repo, MainBranch: "main", Checkout: checkout}},
		Dev:   &contract.DevSpec{CheckArgv: argv},
	}
	job.Spec.Agent = &contract.AgentSpec{Guidance: "Fixture guidance."}
	role := func(context.Context, contract.Job) (string, error) { return "Fixture role.", nil }
	prompt, err := agentStage{}.Prompt(t.Context(), job, role, prepare.Pins{repo: commit}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(prompt), "\n## Check\n")
	if !found {
		t.Fatalf("the %s prompt has no Check section:\n%s", stage, prompt)
	}
	section, _, _ = strings.Cut(section, "\n## ")
	return section
}

// An agent that reads the check as its own duty spends its wall budget on a suite the check stage runs anyway, so the
// section says who runs it and what the stage runs instead. It guides and forbids nothing.
func TestCheckSectionLeavesTheFullCheckToFaro(t *testing.T) {
	t.Parallel()
	section := checkSection(t, "implement", []string{"make", "check"}, nil)
	lower := strings.ToLower(section)
	for _, want := range []string{
		`["make","check"]`,
		"faro runs this command itself", "in the check stage", "after this stage ends", "in a clean container",
		"its result decides the task", "does not need to run it in full",
		"narrowest tests that cover your change", "the repository's own fast loop", "agents.md",
	} {
		if !strings.Contains(lower, strings.ToLower(want)) {
			t.Errorf("the Check section lacks %q:\n%s", want, section)
		}
	}
	for _, ban := range []string{"never", "must not", "do not", "forbidden"} {
		if strings.Contains(lower, ban) {
			t.Errorf("the Check section bans (%q) where it should guide:\n%s", ban, section)
		}
	}
}

// Every writable stage, a continued one included, reads the same section, and another repository's differs only in the
// argv: Faro knows no repository's test layout.
func TestCheckSectionIsTheSameForEveryStageAndRepository(t *testing.T) {
	t.Parallel()
	argv := []string{"make", "check"}
	want := checkSection(t, "implement", argv, nil)
	continued := &contract.JobReposElemCheckout{
		Commit: "2222222222222222222222222222222222222222", FromRun: "01a2bba2973e783b86e544280274763d",
		Continuation: &contract.JobReposElemCheckoutContinuation{Base: "1111111111111111111111111111111111111111", CLI: "claude", Model: "fixture-model"},
	}
	for name, got := range map[string]string{
		"write_tests":         checkSection(t, "write_tests", argv, nil),
		"continued implement": checkSection(t, "implement", argv, continued),
		"another repository":  strings.Replace(checkSection(t, "implement", []string{"scripts/test.sh", "--all"}, nil), `["scripts/test.sh","--all"]`, `["make","check"]`, 1),
	} {
		if got != want {
			t.Errorf("%s: Check section\n%s\nwant\n%s", name, got, want)
		}
	}
}
