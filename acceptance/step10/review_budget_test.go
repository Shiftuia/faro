package step10_test

// A review's input stays below the reviewer CLI's input limit however large the change: pure deletions are summarised
// by path instead of carried line by line, and what still does not fit is named by path with its line count, the
// source and test hunks kept (task 14282).

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// reviewerInputLimit is the largest input, in characters, the reviewer CLI accepts for one turn: more ends the turn
// input_too_large before the model reads anything.
const reviewerInputLimit = 1048576

// Shape of the fixture change: legacyFiles files of legacyLines lines each are deleted (about 1.6 MB of removed
// lines, as in a section's removal), and one generated data file of assetLines lines is added, alone larger than the
// limit; the source and its test change by a few lines.
const (
	legacyFiles = 64
	legacyLines = 1000
	assetLines  = 45000
	assetPath   = "assets/fixture.csv"
)

func legacyPath(i int) string { return fmt.Sprintf("legacy/section_%02d.txt", i) }

// hugeDeletionRepo is the dev fixture repo whose main also holds the legacy section the change deletes.
func hugeDeletionRepo(t *testing.T) contract.ConfigReposElem {
	t.Helper()
	files := map[string]string{
		"faro-contract.toml": devContract(devTable("build", `["docs/"]`, "1024")),
		"src/main.go":        "package main\n",
	}
	for i := range legacyFiles {
		var b strings.Builder
		for n := range legacyLines {
			fmt.Fprintf(&b, "legacy-line %02d/%04d of the retired section\n", i, n)
		}
		files[legacyPath(i)] = b.String()
	}
	return devRepo(t, files, nil)
}

func assetContent() string {
	var b strings.Builder
	for n := range assetLines {
		fmt.Fprintf(&b, "asset-row-%05d,0.125,ok\n", n)
	}
	return b.String()
}

// AC-1: a review whose change deletes a whole section and adds a file larger than the limit reaches its agent with a
// prompt below the reviewer's input limit. The deleted files are named, their removed lines are not carried; the
// oversized file is named with its line count and its lines are not carried; the reviewer is told what was omitted;
// the source and test hunks are carried whole.
func TestAHugeDeletionReviewPromptStaysBelowTheReviewerInputLimit(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		gitPath := lookGit(t)
		repo := hugeDeletionRepo(t)
		removed := make([]string, 0, legacyFiles)
		for i := range legacyFiles {
			removed = append(removed, legacyPath(i))
		}
		base, commit := earlierOutput(t, repo, map[string]string{
			"src/main.go":      "package main\n\nfunc main() { run() }\n",
			"src/main_test.go": "package main\n\nfunc TestRunKeepsTheSection(t *testing.T) {}\n",
			assetPath:          assetContent(),
		}, removed...)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		out := runDev(t, f, devRun{declaration: reviewDeclaration(t), repo: repo, memMiB: 4096,
			edit: func(*testing.T, string) {},
			startJob: func(job map[string]any) {
				repos := job["repos"].([]any)
				repos[0].(map[string]any)["checkout"] = map[string]any{"commit": commit, "from_run": string(earlierRun),
					"diff_base": base}
			}})
		succeededOnce(t, out.detail)
		job := out.published
		promptNames(t, *job, contract.RelPath(commit), contract.RelPath(earlierRun), contract.RelPath(base))
		prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))

		if n := utf8.RuneCountInString(prompt); n >= reviewerInputLimit {
			t.Fatalf("review prompt is %d characters, want fewer than the reviewer's limit %d", n, reviewerInputLimit)
		}
		for _, line := range []string{"+++ b/src/main.go", "+func main() { run() }", "+++ b/src/main_test.go",
			"+func TestRunKeepsTheSection(t *testing.T) {}"} {
			if !strings.Contains(prompt, "\n"+line+"\n") {
				t.Errorf("review prompt lacks the source or test patch line %q", line)
			}
		}
		for _, path := range removed {
			if !strings.Contains(prompt, path) {
				t.Errorf("review prompt does not name the deleted file %s", path)
			}
		}
		if strings.Contains(prompt, "legacy-line") {
			t.Error("review prompt carries the deleted files' removed lines; a pure deletion is summarised by path")
		}
		if strings.Contains(prompt, "asset-row-") {
			t.Errorf("review prompt carries the lines of %s, a file larger than the reviewer's whole input", assetPath)
		}
		if !promptLineNames(prompt, assetPath, strconv.Itoa(assetLines)) {
			t.Errorf("no prompt line names the omitted %s with its %d lines", assetPath, assetLines)
		}
		if !strings.Contains(strings.ToLower(prompt), "omitted") {
			t.Error("review prompt does not tell the reviewer that files were omitted for size")
		}
	})
}

// promptLineNames reports whether one line of prompt holds every one of parts.
func promptLineNames(prompt string, parts ...string) bool {
	for _, line := range strings.Split(prompt, "\n") {
		all := true
		for _, p := range parts {
			all = all && strings.Contains(line, p)
		}
		if all {
			return true
		}
	}
	return false
}
