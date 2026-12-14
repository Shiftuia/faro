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
	rec, delta := earlierRound(runs, def, false, new(shaOf("b")), &root)
	if rec == nil || delta == nil || *delta != shaOf("a") {
		t.Fatalf("earlier round %v, delta base %v, want the review of commit a", rec, delta)
	}
	// An integrate conflict rebased the change onto a newer main: another diff base, so the round reviews it whole.
	runs = []Run{stageRun("implement", "0", "a"), reviewRun(), stageRun("implement", "m", "r")}
	main := shaOf("m")
	if rec, delta := earlierRound(runs, def, false, new(shaOf("r")), &main); rec != nil || delta != nil {
		t.Fatalf("a rebased round carries %v and %v, want neither", rec, delta)
	}
}

// A review rerun after a decision gate's answer reads the same output, so nothing new came after the earlier review.
func TestEarlierRoundIsNoneWhenTheReviewRerunsOnTheSameOutput(t *testing.T) {
	def := contract.WorkTypeStage{ID: "review", InputFrom: []contract.Key{"implement"}}
	root := shaOf("0")
	runs := []Run{stageRun("implement", "0", "a"), reviewRun()}
	if rec, delta := earlierRound(runs, def, false, new(shaOf("a")), &root); rec != nil || delta != nil {
		t.Fatalf("a rerun on the same output carries %v and %v, want neither", rec, delta)
	}
}

// A resumed task entered at check has no implement run: review reads the rebasing check's output, in round one and,
// once implement has run, in round two's earlier-round lookup.
func TestRoMainOutputFallsBackToTheNewestOutputOnlyForAResumedTask(t *testing.T) {
	inputFrom := []contract.Key{"implement"}
	runs := []Run{stageRun("check", "m", "r")}
	if got := roMainOutput(runs, inputFrom, false); got != nil {
		t.Fatalf("a task that was not resumed read %v, want none", got)
	}
	if got := roMainOutput(runs, inputFrom, true); got == nil || got.Output.Commit != shaOf("r") {
		t.Fatalf("a resumed task read %v, want the check's output", got)
	}
	runs = append(runs, stageRun("implement", "m", "i"))
	if got := roMainOutput(runs, inputFrom, true); got == nil || got.Output.Commit != shaOf("i") {
		t.Fatalf("a resumed task read %v, want implement's own output once it ran", got)
	}
}

func TestEarlierRoundOfAResumedTaskReadsTheRebasingCheckOutput(t *testing.T) {
	def := contract.WorkTypeStage{ID: "review", InputFrom: []contract.Key{"implement"}}
	main := shaOf("m")
	runs := []Run{stageRun("check", "m", "r"), reviewRun(), stageRun("implement", "r", "i")}
	rec, delta := earlierRound(runs, def, true, new(shaOf("i")), &main)
	if rec == nil || delta == nil || *delta != shaOf("r") {
		t.Fatalf("earlier round %v, delta base %v, want the review of the check's commit r", rec, delta)
	}
	if rec, delta := earlierRound(runs, def, false, new(shaOf("i")), &main); rec != nil || delta != nil {
		t.Fatalf("a task that was not resumed carries %v and %v, want neither", rec, delta)
	}
}
