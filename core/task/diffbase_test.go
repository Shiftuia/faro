package task

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func shaOf(c string) contract.GitSHA { return contract.GitSHA(strings.Repeat(c, 40)) }

func outRun(base, commit string) Run {
	return Run{Record: contract.StageRunRecord{Output: &contract.StageOutput{Base: shaOf(base), Commit: shaOf(commit)}}}
}

func TestDiffBaseOfRootsTheChainOfTheCheckedOutCommit(t *testing.T) {
	// write_tests b0->t, implement t->i, a conflict return i->j on main m, a rebased check m->r.
	runs := []Run{outRun("0", "a"), outRun("a", "b"), outRun("c", "d"), outRun("c", "e")}
	cases := []struct {
		name, commit, want string
	}{
		{"implement's first output", "b", "0"},
		{"an output recorded on main", "d", "c"},
		{"the rebased check's output, which is not implement's", "e", "c"},
		{"no output holds the commit", "f", ""},
	}
	for _, c := range cases {
		got := diffBaseOf(runs, shaOf(c.commit))
		if c.want == "" {
			if got != nil {
				t.Errorf("%s: diff base %s, want none", c.name, *got)
			}
			continue
		}
		if got == nil || *got != shaOf(c.want) {
			t.Errorf("%s: diff base %v, want %s", c.name, got, c.want)
		}
	}
}

func TestDiffBaseOfFollowsBasesThroughLaterOutputs(t *testing.T) {
	// i on pin 0, then a rebased check's output on main m (pin) built from i, then a retry building on it.
	runs := []Run{outRun("0", "i"), outRun("m", "r"), outRun("r", "s")}
	if got := diffBaseOf(runs, shaOf("s")); got == nil || *got != shaOf("m") {
		t.Fatalf("diff base %v, want the rebased check's main", got)
	}
	if got := diffBaseOf(runs, shaOf("i")); got == nil || *got != shaOf("0") {
		t.Fatalf("diff base %v, want implement's own root, not main", got)
	}
}
