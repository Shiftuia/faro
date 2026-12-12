package step10_test

// A later review round's prompt puts in front what the round judges (task 14505): the earlier round's findings and the
// delta since the commit that round read, then the whole change from the diff base, labelled context only. Its question
// is narrowed to whether the earlier blocking findings are fixed and whether the delta breaks an acceptance criterion;
// a new edge case elsewhere is non_blocking. Every review prompt, first round included, carries the severity rubric:
// inputs beyond realistic shipped sizes or configs, and chains of unlikely events, are non_blocking.

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// laterRun is the implement run whose output a later review round reads; earlierRun's output is what the first read.
const laterRun = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-0000000000e6")

// previousReviewRun is the earlier review round whose findings a later round reads.
const previousReviewRun = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-0000000000e7")

// The fixture change: round 1 read the feature alone; the fix after its findings adds a second function. The feature
// line is the same in both commits, so only the whole change from the diff base carries it.
const (
	featureLine  = "+func roundOneFeature() {}"
	fixLine      = "+func fixFromRoundTwo() {}"
	priorFinding = "PRIOR-FINDING the cap is never applied to the note"
)

// roundOutputs records in Faro's clone of repo a commit on main's head (round 1's input, under earlierRun's out ref)
// and one on top of it (the fix, under laterRun's), returning main's head and both commits.
func roundOutputs(t *testing.T, repo contract.ConfigReposElem) (base, roundOne, fixed string) {
	t.Helper()
	clone := string(repo.Path)
	base = git(t, clone, "rev-parse", "HEAD")
	git(t, clone, "switch", "-q", "-c", "rounds")
	commitFiles(t, clone, map[string]string{"src/feature.go": "package main\n\nfunc roundOneFeature() {}\n"}, "round one")
	roundOne = git(t, clone, "rev-parse", "HEAD")
	git(t, clone, "update-ref", outRefOf(earlierRun), roundOne)
	commitFiles(t, clone, map[string]string{
		"src/feature.go": "package main\n\nfunc roundOneFeature() {}\n\nfunc fixFromRoundTwo() {}\n"}, "round two")
	fixed = git(t, clone, "rev-parse", "HEAD")
	git(t, clone, "update-ref", outRefOf(laterRun), fixed)
	git(t, clone, "switch", "-q", "main")
	git(t, clone, "branch", "-q", "-D", "rounds")
	return base, roundOne, fixed
}

// reviewRoundPrompt runs one review of the fix against main's head, a later round when later is set (its job carrying
// the earlier round's result and, as delta_base, the commit that round read), and returns its prompt, main's head and
// that commit.
func reviewRoundPrompt(t *testing.T, later bool) (prompt, base, roundOne string) {
	t.Helper()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := devFixtureRepo(t)
		var fixed string
		base, roundOne, fixed = roundOutputs(t, repo)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{declaration: reviewDeclaration(t), repo: repo, memMiB: 4096,
			edit: func(*testing.T, string) {},
			startJob: func(job map[string]any) {
				co := map[string]any{"commit": fixed, "from_run": string(laterRun), "diff_base": base}
				if later {
					co["delta_base"] = roundOne
					inputs := job["spec"].(map[string]any)["agent"].(map[string]any)["inputs"].(map[string]any)
					inputs["previous_review"] = map[string]any{"stage": "review", "stage_run_id": string(previousReviewRun),
						"schema": "faro/result.review.v2", "routing_key": "changes",
						"body": map[string]any{"status": "changes", "summary": "One blocking finding.", "question": nil,
							"found": []any{}, "findings": []any{map[string]any{"path": "src/feature.go", "line": 3,
								"severity": "blocking", "message": priorFinding}}}}
				}
				job["repos"].([]any)[0].(map[string]any)["checkout"] = co
			}})
		succeededOnce(t, out.detail)
		prompt = string(read(t, filepath.Join(string(out.published.Paths.RunDir), "prompt.md")))
	})
	return prompt, base, roundOne
}

// paragraphWith reports whether one blank-line-separated paragraph of prompt holds every one of words, ignoring case.
func paragraphWith(prompt string, words ...string) bool {
	for _, p := range strings.Split(strings.ToLower(prompt), "\n\n") {
		all := true
		for _, w := range words {
			all = all && strings.Contains(p, strings.ToLower(w))
		}
		if all {
			return true
		}
	}
	return false
}

// The narrowed question and the severity rubric, as words one paragraph of the prompt holds.
var (
	narrowedQuestion = []string{"fixed", "delta", "acceptance criteri", "non_blocking"}
	severityRubric   = []string{"realistic", "unlikely", "non_blocking"}
)

// AC-1: a later round's prompt carries the earlier round's finding and names the commit that round read; the delta
// from it (the fix line alone) comes first, then the whole change from the diff base, after a label naming it context:
// the fix line is in both, the feature line, unchanged since round 1, only in the context. One paragraph asks whether
// the earlier blocking findings are fixed and whether the delta breaks an acceptance criterion, a new edge case
// elsewhere being non_blocking; another carries the severity rubric.
func TestALaterReviewRoundPromptPutsTheDeltaAndThePreviousFindingsBeforeTheContext(t *testing.T) {
	t.Parallel()
	prompt, base, roundOne := reviewRoundPrompt(t, true)
	for _, name := range []string{base, roundOne, priorFinding} {
		if !strings.Contains(prompt, name) {
			t.Errorf("round 2 prompt does not name %q", name)
		}
	}
	if n := strings.Count(prompt, "\n"+fixLine+"\n"); n != 2 {
		t.Fatalf("round 2 prompt holds the fix line %d times, want 2: once in the delta, once in the context", n)
	}
	if n := strings.Count(prompt, "\n"+featureLine+"\n"); n != 1 {
		t.Fatalf("round 2 prompt holds the round 1 feature line %d times, want 1: in the context alone", n)
	}
	fix, feature := strings.Index(prompt, "\n"+fixLine+"\n"), strings.Index(prompt, "\n"+featureLine+"\n")
	if fix > feature {
		t.Fatal("round 2 prompt carries the whole change before the delta; the delta the round judges comes first")
	}
	if !strings.Contains(strings.ToLower(prompt[fix:feature]), "context") {
		t.Error("nothing between the delta and the whole change labels the whole change as context")
	}
	if !paragraphWith(prompt, narrowedQuestion...) {
		t.Errorf("no paragraph of the round 2 prompt holds the narrowed question %q", narrowedQuestion)
	}
	if !paragraphWith(prompt, severityRubric...) {
		t.Errorf("no paragraph of the round 2 prompt holds the severity rubric %q", severityRubric)
	}
}

// AC-1: a first round, with no earlier review and no delta base, reviews the whole change once and is asked no
// narrowed question, but it carries the severity rubric too.
func TestAFirstReviewRoundPromptCarriesTheWholeChangeOnceAndTheSeverityRubric(t *testing.T) {
	t.Parallel()
	prompt, _, _ := reviewRoundPrompt(t, false)
	for _, line := range []string{fixLine, featureLine} {
		if n := strings.Count(prompt, "\n"+line+"\n"); n != 1 {
			t.Errorf("round 1 prompt holds %q %d times, want once, in the whole change", line, n)
		}
	}
	if strings.Contains(strings.ToLower(prompt), "delta") {
		t.Error("round 1 prompt speaks of a delta; there is no earlier round")
	}
	if !paragraphWith(prompt, severityRubric...) {
		t.Errorf("no paragraph of the round 1 prompt holds the severity rubric %q", severityRubric)
	}
}
