package main

import (
	"slices"
	"strings"
	"testing"
)

// Help and the usage a client syntax error prints both render commandTable, so a synopsis dropped from the
// rendering would vanish from both and still compare equal; every entry's name and arguments must be in a line.
func TestHelpShowsEachCommandWithItsArguments(t *testing.T) {
	lines := strings.Split(helpText(), "\n")
	for _, c := range commandTable() {
		want := strings.TrimSpace(c.name + " " + c.args)
		if !slices.ContainsFunc(lines, func(line string) bool { return strings.TrimPrefix(strings.TrimSpace(line), "faro ") == want }) {
			t.Errorf("help has no line for %q", want)
		}
	}
}

// The file-or-stdin form of task submit is the one synopsis an owner cannot guess, so it is pinned literally rather than
// derived from the table the rendering reads.
func TestHelpShowsTaskSubmitFileOrStdinSyntax(t *testing.T) {
	if !strings.Contains(helpText(), "faro task submit <spec.json|->") {
		t.Errorf("help lacks the task submit synopsis:\n%s", helpText())
	}
}
