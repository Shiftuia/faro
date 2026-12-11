package task

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func foundParent() contract.TaskRecord {
	return contract.TaskRecord{ID: "01a2531a-dc1e-7d86-aab4-4f53a05a045f", Seq: 7, Spec: contract.TaskSpec{
		Title: "Parent", WorkType: "dev.repo",
		Repos: []contract.TaskRepo{{RepoID: "faro", Kind: contract.RepoKindPrimary}},
	}}
}

func TestFoundSpecsFallBackToThePrimaryRepoForAnUnconfiguredOne(t *testing.T) {
	res := contract.EventPayloadStageRunEndedResult{Body: contract.EventPayloadStageRunEndedResultBody{
		"found": []any{map[string]any{"title": "T", "brief": "b.go:1: x", "tier": "S", "kind": "defect", "repo": "nowhere"}},
	}}
	specs := FoundSpecs(foundParent(), "run-1", res, func(k contract.Key) bool { return k == "faro" })
	if len(specs) != 1 || specs[0].Spec.Repos[0].RepoID != "faro" || !strings.Contains(specs[0].Spec.BriefMD, "nowhere") {
		t.Fatalf("specs %+v, want one in the primary repo naming the unconfigured one", specs)
	}
}

func TestFoundSpecsReadAFindingsLineWhateverTheNumberType(t *testing.T) {
	for _, line := range []any{stringer("40"), float64(40)} {
		res := contract.EventPayloadStageRunEndedResult{Body: contract.EventPayloadStageRunEndedResultBody{
			"found":    []any{},
			"findings": []any{map[string]any{"path": "a.go", "line": line, "severity": "non_blocking", "message": "Rename it.\nMore."}},
		}}
		specs := FoundSpecs(foundParent(), "run-1", res, func(contract.Key) bool { return true })
		if len(specs) != 1 || !strings.Contains(specs[0].Spec.BriefMD, "a.go:40: Rename it.") || strings.ContainsAny(specs[0].Spec.Title, "\n") {
			t.Fatalf("line %T: specs %+v", line, specs)
		}
	}
}

func TestFoundSpecsAreNoneWithoutAFoundMember(t *testing.T) {
	res := contract.EventPayloadStageRunEndedResult{Body: contract.EventPayloadStageRunEndedResultBody{
		"findings": []any{map[string]any{"path": "a.go", "line": 1, "severity": "non_blocking", "message": "x"}},
	}}
	if got := FoundSpecs(foundParent(), "run-1", res, func(contract.Key) bool { return true }); len(got) != 0 {
		t.Fatalf("a result of a schema released before found items asked for %+v", got)
	}
}

// stringer stands for json.Number, which the strict decoder leaves in a body.
type stringer string

func (s stringer) String() string { return string(s) }
