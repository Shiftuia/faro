package outcomerule

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

type violation = contract.EventPayloadStageRunEndedFailureValidatorErrorsElem

// The test author's rules as core resolves dev.repo's write_tests on a first run: no_tests requires its reasons,
// test_right is not allowed before a return, and done forbids the members the other outcomes require.
var testsRules = contract.AgentSpecOutcomes{
	"done":       {Allowed: true, ForbiddenMembers: []string{"no_tests", "test_right"}},
	"no_tests":   {Allowed: true, RequiredMembers: []string{"no_tests"}, ForbiddenMembers: []string{"test_right"}},
	"test_right": {Allowed: false, RequiredMembers: []string{"test_right"}, ForbiddenMembers: []string{"no_tests"}},
}

// Each outcome is judged by its own rule: a required member null or missing, a forbidden member set and an outcome
// not allowed here each name their pointer and keyword; an outcome or a stage with no rule is not judged.
func TestViolationsJudgeAResultByItsOutcomesRule(t *testing.T) {
	reasons := map[string]any{"reasons": []any{"Documentation alone."}}
	for _, tc := range []struct {
		name    string
		rules   contract.AgentSpecOutcomes
		outcome contract.StageOutcome
		body    map[string]any
		want    []violation
	}{
		{"no_tests with its reasons", testsRules, "no_tests", map[string]any{"no_tests": reasons, "test_right": nil}, nil},
		{"no_tests with null reasons", testsRules, "no_tests", map[string]any{"no_tests": nil},
			[]violation{{Path: "/no_tests", Keyword: "required"}}},
		{"no_tests without the member", testsRules, "no_tests", map[string]any{},
			[]violation{{Path: "/no_tests", Keyword: "required"}}},
		{"done carrying test_right", testsRules, "done", map[string]any{"test_right": map[string]any{"reason": "AC-1 says 2."}},
			[]violation{{Path: "/test_right", Keyword: "forbidden"}}},
		{"done with both members null", testsRules, "done", map[string]any{"no_tests": nil, "test_right": nil}, nil},
		{"test_right before a return", testsRules, "test_right", map[string]any{"test_right": map[string]any{"reason": "r"}},
			[]violation{{Path: "/status", Keyword: "enum"}}},
		{"an outcome with no rule", testsRules, "blocked", map[string]any{"test_right": map[string]any{"reason": "r"}}, nil},
		{"a stage with no rules", nil, "done", map[string]any{"test_right": map[string]any{"reason": "r"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Violations(tc.rules, tc.outcome, tc.body)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Violations = %+v, want %+v", got, tc.want)
			}
		})
	}
}
