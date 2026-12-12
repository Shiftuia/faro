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

func stageRun(stage contract.Key, base, commit string) Run {
	r := outRun(base, commit)
	r.Record.Stage = stage
	r.Record.State = contract.StageRunStateSucceeded
	return r
}

// A review's result with its routing key makes it a round an earlier-round lookup can find.
func reviewRun() Run {
	r := Run{Record: contract.StageRunRecord{Stage: "review", State: contract.StageRunStateSucceeded,
		Result: &contract.StageRunRecordResult{}, ResultSchema: new(contract.OutputContract), RoutingKey: new(contract.StageOutcome)}}
	return r
}

func TestEarlierRoundIsTheReviewOfAnOlderOutputOnTheSameDiffBase(t *testing.T) {
	def := contract.WorkTypeStage{ID: "review", InputFrom: []contract.Key{"implement"}}
	root := shaOf("0")
	runs := []Run{stageRun("implement", "0", "a"), reviewRun(), stageRun("implement", "0", "b")}
	rec, delta := earlierRound(runs, def, new(shaOf("b")), &root)
	if rec == nil || delta == nil || *delta != shaOf("a") {
		t.Fatalf("earlier round %v, delta base %v, want the review of commit a", rec, delta)
	}
	// An integrate conflict rebased the change onto a newer main: another diff base, so the round reviews it whole.
	runs = []Run{stageRun("implement", "0", "a"), reviewRun(), stageRun("implement", "m", "r")}
	main := shaOf("m")
	if rec, delta := earlierRound(runs, def, new(shaOf("r")), &main); rec != nil || delta != nil {
		t.Fatalf("a rebased round carries %v and %v, want neither", rec, delta)
	}
}

// A review rerun after a decision gate's answer reads the same output, so nothing new came after the earlier review.
func TestEarlierRoundIsNoneWhenTheReviewRerunsOnTheSameOutput(t *testing.T) {
	def := contract.WorkTypeStage{ID: "review", InputFrom: []contract.Key{"implement"}}
	root := shaOf("0")
	runs := []Run{stageRun("implement", "0", "a"), reviewRun()}
	if rec, delta := earlierRound(runs, def, new(shaOf("a")), &root); rec != nil || delta != nil {
		t.Fatalf("a rerun on the same output carries %v and %v, want neither", rec, delta)
	}
}
