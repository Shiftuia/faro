package task

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A second integrate conflict, on a newer main, does not move the diff base back from the main commit the task's
// output already took in (a gate retry would otherwise merge from the task's original base again).
func TestOldestOutputBaseKeepsARebasedBaseThroughALaterConflict(t *testing.T) {
	sha := repeat40
	ok := contract.StageRunStateSucceeded
	schema, key := contract.OutputContractFaroResultIntegrateV2, contract.StageOutcomeConflict
	output := func(base string) Run {
		return Run{Record: contract.StageRunRecord{State: ok, Output: &contract.StageOutput{Base: contract.GitSHA(sha(base))}}}
	}
	conflict := func(main string) Run {
		res := contract.StageRunRecordResult{"main": sha(main)}
		return Run{Record: contract.StageRunRecord{State: ok, ResultSchema: &schema, RoutingKey: &key, Result: &res}}
	}
	for _, tc := range []struct {
		name string
		runs []Run
		want string
	}{
		{"no conflict", []Run{output("a")}, "a"},
		{"output on the conflict's main", []Run{output("a"), conflict("b"), output("b")}, "b"},
		{"output not on it", []Run{output("a"), conflict("b"), output("a")}, "a"},
		{"later conflict, no new output", []Run{output("a"), conflict("b"), output("b"), conflict("c")}, "b"},
		{"later conflict resolved", []Run{output("a"), conflict("b"), output("b"), conflict("c"), output("c")}, "c"},
	} {
		got := oldestOutputBase(tc.runs)
		if got == nil || string(*got) != sha(tc.want) {
			t.Errorf("%s: base %v, want %s", tc.name, got, sha(tc.want))
		}
	}
}
