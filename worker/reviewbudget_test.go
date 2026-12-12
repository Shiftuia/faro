package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// section is a per-file patch with one hunk of lines signed "+" or "-".
func section(path, sign string, lines int) string {
	var b strings.Builder
	b.WriteString("diff --git a/" + path + " b/" + path + "\n--- a/" + path + "\n+++ b/" + path + "\n@@ -1 +1 @@\n")
	for range lines {
		b.WriteString(sign + "row of the file, long enough to count\n")
	}
	return b.String()
}

// diffOf is the reviewDiff of sections, one path each.
func diffOf(t *testing.T, parts map[string]string, order ...string) *reviewDiff {
	t.Helper()
	var text strings.Builder
	d := &reviewDiff{}
	for _, p := range order {
		text.WriteString(parts[p])
		d.paths = append(d.paths, p)
	}
	d.text = text.String()
	return d
}

func TestBudgetSummarisesDeletionsAndNamesWhatDoesNotFit(t *testing.T) {
	t.Parallel()
	parts := map[string]string{
		"gone/a.txt": section("gone/a.txt", "-", 12000), "gone/b.txt": section("gone/b.txt", "-", 12000),
		"src/main.go": section("src/main.go", "+", 3), "data/big.csv": section("data/big.csv", "+", 40000),
	}
	d := diffOf(t, parts, "gone/a.txt", "gone/b.txt", "src/main.go", "data/big.csv")
	got, err := d.within(800_000)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 800_000 {
		t.Fatalf("budgeted patch is %d bytes, over the room", len(got))
	}
	for _, want := range []string{"+++ b/src/main.go\n", "gone/a.txt  +0 -12000\n", "gone/b.txt  +0 -12000\n", "data/big.csv  +40000 -0\n", "omitted for size"} {
		if !strings.Contains(got, want) {
			t.Errorf("budgeted patch lacks %q", want)
		}
	}
	if strings.Count(got, "row of the file") != 3 {
		t.Error("budgeted patch carries lines of a summarised or omitted file")
	}
}

func TestBudgetKeepsASmallPatchWhole(t *testing.T) {
	t.Parallel()
	d := diffOf(t, map[string]string{"gone/a.txt": section("gone/a.txt", "-", 5)}, "gone/a.txt")
	if got, err := d.within(1 << 20); err != nil || got != d.text {
		t.Errorf("a patch within the room became (%q, %v)", got, err)
	}
}

// A file that loses a large section in one hunk and gains a fix in another keeps the fix and has the removal summarised.
func TestBudgetKeepsTheFixOfAFileWhoseOtherHunkOnlyRemoves(t *testing.T) {
	t.Parallel()
	mixed := "diff --git a/src/run.go b/src/run.go\n--- a/src/run.go\n+++ b/src/run.go\n@@ -1,2 +1,2 @@\n context\n-old call()\n+new call()\n"
	mixed += "@@ -100,9000 +100,0 @@\n" + strings.Repeat("-retired line of the section\n", 9000)
	d := diffOf(t, map[string]string{"src/run.go": mixed, "gone/a.txt": section("gone/a.txt", "-", 20000)}, "src/run.go", "gone/a.txt")
	got, err := d.within(400_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\n+new call()\n", "\n-old call()\n", "src/run.go  +0 -9000\n", "gone/a.txt  +0 -20000\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("budgeted patch lacks %q", want)
		}
	}
	if strings.Contains(got, "retired line") {
		t.Error("budgeted patch carries the removed hunk of the mixed file")
	}
}

// Small assets that fit alone never take the room of a test or source file that fits alone, a script test by its infix too.
func TestBudgetRanksSourceAndTestsBeforeAssets(t *testing.T) {
	t.Parallel()
	parts := map[string]string{
		"assets/a.csv": section("assets/a.csv", "+", 60), "assets/b.csv": section("assets/b.csv", "+", 60),
		"src/x_test.go": section("src/x_test.go", "+", 100), "web/widget.test.mjs": section("web/widget.test.mjs", "+", 100),
	}
	d := diffOf(t, parts, "assets/a.csv", "assets/b.csv", "web/widget.test.mjs", "src/x_test.go")
	room := noticeReserve + len(parts["src/x_test.go"]) + len(parts["web/widget.test.mjs"]) + len(omittedHeading) + 300
	got, err := d.within(room)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, parts["src/x_test.go"]) || !strings.Contains(got, parts["web/widget.test.mjs"]) {
		t.Error("a test file was omitted for assets that are smaller")
	}
	if !strings.Contains(got, "assets/a.csv  +60 -0\n") || !strings.Contains(got, "assets/b.csv  +60 -0\n") {
		t.Error("an asset is not listed omitted")
	}
}

// Every deleted path is named when the room allows, however long the list.
func TestBudgetNamesEveryDeletedPathWhenTheRoomAllows(t *testing.T) {
	t.Parallel()
	parts := map[string]string{"keep.go": section("keep.go", "+", 1)}
	order := []string{}
	for i := range 380 {
		p := fmt.Sprintf("legacy/%s/f%03d.txt", strings.Repeat("d", 120), i)
		parts[p] = section(p, "-", 80)
		order = append(order, p)
	}
	d := diffOf(t, parts, append(order, "keep.go")...)
	got, err := d.within(900_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range order {
		if !strings.Contains(got, p+"  +0 -80\n") {
			t.Fatalf("path %s is not listed", p)
		}
	}
}

// A nearly full source patch never hides the only omitted path: the lists' headings count against the room too.
func TestBudgetKeepsTheOmittedPathWhenASourcePatchNearlyFillsTheRoom(t *testing.T) {
	t.Parallel()
	parts := map[string]string{"src/big.go": section("src/big.go", "+", 1000), "data/x.csv": section("data/x.csv", "+", 1000)}
	d := diffOf(t, parts, "src/big.go", "data/x.csv")
	for slack := 0; slack < 1500; slack += 50 {
		room := noticeReserve + len(parts["src/big.go"]) + slack
		got, err := d.within(room)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) > room || !strings.Contains(got, "data/x.csv  +1000 -0\n") {
			t.Fatalf("room %d: patch of %d bytes does not name data/x.csv: %q", room, len(got), got[len(got)-300:])
		}
	}
}

// A script that loses lines and stops being executable keeps its mode change when its only hunk is summarised.
func TestBudgetKeepsTheModeChangeOfASummarisedFile(t *testing.T) {
	t.Parallel()
	hdr := "diff --git a/run.sh b/run.sh\nold mode 100755\nnew mode 100644\n--- a/run.sh\n+++ b/run.sh\n@@ -1,300 +1 @@\n"
	mode := hdr + strings.Repeat("-old row\n", 300)
	d := diffOf(t, map[string]string{"run.sh": mode, "data/big.csv": section("data/big.csv", "+", 30000)}, "run.sh", "data/big.csv")
	got, err := d.within(100_000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "run.sh  +0 -300  (old mode 100755, new mode 100644)\n") {
		t.Errorf("the mode change is lost in %q", got)
	}
}

// A path no room is left for is counted, and the patch never exceeds the room it was given.
func TestBudgetNeverExceedsAScarceRoom(t *testing.T) {
	t.Parallel()
	parts := map[string]string{}
	var order []string
	for i := range 400 {
		p := fmt.Sprintf("legacy/f%03d.txt", i)
		parts[p] = section(p, "-", 50)
		order = append(order, p)
	}
	d := diffOf(t, parts, order...)
	got, err := d.within(noticeReserve + 3000)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > noticeReserve+3000 || !strings.Contains(got, "more files") {
		t.Errorf("patch of %d bytes in a room of %d, want it within and the rest counted", len(got), noticeReserve+3000)
	}
}

func TestPatchWithAMismatchedPathListIsRefused(t *testing.T) {
	t.Parallel()
	d := &reviewDiff{text: section("a", "+", 100000), paths: []string{"a", "b"}}
	if _, err := d.within(1000); err == nil {
		t.Error("a path list of another length was accepted")
	}
}

// A file that becomes a symlink is one raw entry and two patch sections; with a large removal beside it the change
// is still budgeted, and git's own sections and paths agree.
func TestATypeChangeIsTwoSectionsOfOnePath(t *testing.T) {
	clone, git := testClone(t)
	writeTree(t, clone, map[string]string{"src/link.go": "package main\n", "gone/big.txt": strings.Repeat("old row of the section\n", 5000)})
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	base := contract.GitSHA(git("rev-parse", "HEAD"))
	git("rm", "-q", "gone/big.txt")
	if err := os.Remove(filepath.Join(clone, "src", "link.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.go", filepath.Join(clone, "src", "link.go")); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "change")
	commit := contract.GitSHA(git("rev-parse", "HEAD"))

	d, err := readReviewDiff(t.Context(), time.Minute, clone, base, commit)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.within(1000 + noticeReserve)
	if err != nil {
		t.Fatalf("a type change with a large removal beside it: %v", err)
	}
	if !strings.Contains(got, "gone/big.txt  +0 -5000\n") {
		t.Errorf("the removal is not summarised in %q", got)
	}
}

// The patch takes what the rest of the prompt leaves: a brief and stage inputs of a size the contract allows
// shrink it, and the whole prompt stays within the budget.
func TestReviewPromptStaysWithinTheBudgetWhateverTheRest(t *testing.T) {
	t.Parallel()
	parts := map[string]string{"src/main.go": section("src/main.go", "+", 3), "data/big.csv": section("data/big.csv", "+", 30000)}
	order := []string{"src/main.go", "data/big.csv"}
	for i := range 40 {
		p := fmt.Sprintf("legacy/f%02d.txt", i)
		parts[p] = section(p, "-", 2000)
		order = append(order, p)
	}
	diff := diffOf(t, parts, order...)
	base := contract.GitSHA(strings.Repeat("b", 40))
	for _, tc := range []struct{ brief, body, role int }{
		{1000, 0, 4}, {65536, 0, 4}, {1000, 1_200_000, 4}, {65536, 1_200_000, 4}, {1000, 0, 947_700},
	} {
		job := contract.Job{
			WorkspaceKind: contract.WorkspaceKindRoMain,
			Repos: []contract.JobReposElem{{RepoID: "r", Checkout: &contract.JobReposElemCheckout{
				Commit: contract.GitSHA(strings.Repeat("c", 40)), DiffBase: &base}}},
			Spec: contract.JobSpec{Agent: &contract.AgentSpec{Role: "review",
				Task: contract.AgentSpecTask{BriefMD: strings.Repeat("b", tc.brief)}}},
		}
		if tc.body > 0 {
			job.Spec.Agent.Inputs.StageResult = &contract.StageResult{Body: contract.StageResultBody{"summary": strings.Repeat("s", tc.body)}}
		}
		prompt, err := agentStage{}.Prompt(t.Context(), job, func(context.Context, contract.Job) (string, error) { return strings.Repeat("r", tc.role), nil },
			prepare.Pins{"r": base}, diff)
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		if len(prompt) > reviewInputBudget {
			t.Errorf("%+v: prompt of %d bytes, over the budget %d", tc, len(prompt), reviewInputBudget)
		}
		text := string(prompt)
		if tc.role == 4 && !strings.Contains(text, "+++ b/src/main.go\n") {
			t.Errorf("%+v: the source hunk was lost with room to spare", tc)
		}
		if tc.body > 0 && !strings.Contains(text, "bytes are omitted for size") {
			t.Errorf("%+v: the clipped stage inputs are not named", tc)
		}
		if tc.role > 4 && !strings.Contains(text, "The patch is omitted for size") {
			t.Errorf("%+v: the omitted patch is not named", tc)
		}
	}
	over := contract.Job{WorkspaceKind: contract.WorkspaceKindRoMain,
		Repos: []contract.JobReposElem{{RepoID: "r", Checkout: &contract.JobReposElemCheckout{Commit: base, DiffBase: &base}}},
		Spec:  contract.JobSpec{Agent: &contract.AgentSpec{Role: "review"}}}
	_, err := agentStage{}.Prompt(t.Context(), over, func(context.Context, contract.Job) (string, error) {
		return strings.Repeat("r", reviewInputBudget), nil
	},
		prepare.Pins{"r": base}, diff)
	if !errors.Is(err, prepare.ErrDevSettings) {
		t.Errorf("a prompt over the budget before the patch was %v, want ErrDevSettings", err)
	}
}

// A later round still applies the test_weakening and symptom-patch rules to the delta: the narrowed question must
// not call such an item an unrelated edge case (task 14505).
func TestALaterRoundPromptKeepsTheWeakeningAndSymptomPatchRulesOnTheDelta(t *testing.T) {
	t.Parallel()
	base := contract.GitSHA(strings.Repeat("b", 40))
	job := contract.Job{Repos: []contract.JobReposElem{{RepoID: "r", Checkout: &contract.JobReposElemCheckout{
		Commit: contract.GitSHA(strings.Repeat("c", 40)), DiffBase: &base, DeltaBase: &base}}}}
	diff := diffOf(t, map[string]string{"a.go": section("a.go", "+", 2)}, "a.go")
	diff.delta = diff
	var b strings.Builder
	if err := reviewPrompt(&b, job, diff); err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, p := range strings.Split(strings.ToLower(b.String()), "\n\n") {
		ok = ok || (strings.Contains(p, "test_weakening") && strings.Contains(p, "symptom-patch") && strings.Contains(p, "delta") && strings.Contains(p, "blocking"))
	}
	if !ok {
		t.Error("no paragraph of the later-round prompt keeps the test_weakening and symptom-patch rules on the delta")
	}
}
