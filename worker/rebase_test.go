package worker

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// lines is a nine-line file: the task edits its second and eighth lines, main its second.
func lines(second, eighth string) string {
	return "one\n" + second + "\nthree\nfour\nfive\nsix\nseven\n" + eighth + "\nnine\n"
}

// The task edits two lines of a file far apart, main one of them: the merge a conflict return starts from conflicts
// at that file alone, with markers around the shared line holding both sides, the task's other line as the change
// made it and every other line as main has it; a file only one side changed merges clean. The step10 suite keeps one
// conflict return end to end.
func TestAConflictMergeMarksOnlyTheConflictedLines(t *testing.T) {
	ctx := context.Background()
	clone, git := testClone(t)
	commit := func(files map[string]string, message string) contract.GitSHA {
		t.Helper()
		writeTree(t, clone, files)
		git("add", "-A")
		git("commit", "-q", "-m", message)
		return contract.GitSHA(git("rev-parse", "HEAD"))
	}
	base := commit(map[string]string{"src/lines.txt": lines("two", "eight")}, "nine lines")
	git("switch", "-q", "-c", "task")
	task := commit(map[string]string{"src/lines.txt": lines("two, as the task has it", "eight, as the task has it"),
		"notes/change.txt": "the agent's work\n"}, "the task")
	git("switch", "-q", "main")
	main := commit(map[string]string{"src/lines.txt": lines("two, as main has it", "eight")}, "main edits line two")

	w := &Worker{deps: Dependencies{GitTimeout: time.Minute}}
	tree, conflicted, err := w.mergeChange(ctx, clone, main, base, task)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(conflicted, []string{"src/lines.txt"}) {
		t.Fatalf("conflicted paths %q, want src/lines.txt alone", conflicted)
	}
	if got := git("show", tree+":notes/change.txt"); got != "the agent's work" {
		t.Errorf("the task's note in the merge %q, want it as the change made it", got)
	}
	merged := git("show", tree+":src/lines.txt") + "\n"
	before, rest, ok := strings.Cut(merged, "<<<<<<<")
	if !ok || strings.Count(merged, "<<<<<<<") != 1 || strings.Count(merged, ">>>>>>>") != 1 {
		t.Fatalf("merged lines %q, want exactly one conflict", merged)
	}
	conflict, after, _ := strings.Cut(rest, ">>>>>>>")
	after = after[strings.Index(after, "\n")+1:]
	if before != "one\n" {
		t.Errorf("the lines before the conflict %q, want main's first line alone", before)
	}
	if after != "three\nfour\nfive\nsix\nseven\neight, as the task has it\nnine\n" {
		t.Errorf("the lines after the conflict %q, want main's lines and the task's eighth", after)
	}
	for _, side := range []string{"two, as main has it\n", "two, as the task has it\n"} {
		if !strings.Contains(conflict, side) {
			t.Errorf("the conflict %q lacks %q", conflict, side)
		}
	}
}
