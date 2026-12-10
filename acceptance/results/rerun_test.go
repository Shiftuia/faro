package results_test

// implement's rerun outcome (task 4555) is data in faro/result.implement.v3, kept in the shipped
// faro/result.implement.v4 (dev.repo v7's implement schema, task 5844): result.implement.v2 with the outcome rerun and
// the required nullable member rerun, on rerun an object of three agent text blocks: what failed on the merged tree (1 to 4000 characters), what the run re-ran on the unchanged
// tree (1 to 4000) and the results (1 to 16000). Whether it is non-null exactly on rerun, and when rerun may be
// answered, is core's rule.

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestRerunIsAnImplementOutcomeWithItsEvidence(t *testing.T) {
	s := parseShipped(t, "result.implement.v4.json")
	equal(t, "id", s.ID(), "faro/result.implement.v4")
	if keys, want := s.RoutingKeys(), []contract.StageOutcome{"done", "blocked", "test_wrong", "rerun"}; !slices.Equal(keys, want) {
		t.Fatalf("routing keys %v, want %v", keys, want)
	}
	evidence := func(edit map[string]any) map[string]any {
		e := map[string]any{"failed": "acceptance/step4 TestLeaseReclaim on the merged tree.",
			"reran": "go test -count=1 ./acceptance/step4/\nmake check", "results": "ok\tacceptance/step4\t229.120s\nmake check: exit 0"}
		for k, v := range edit {
			if v == "absent" {
				delete(e, k)
				continue
			}
			e[k] = v
		}
		return e
	}
	for _, tc := range []struct {
		name   string
		status string
		rerun  any
		path   string // "" when the body fits, "any" for some violation
	}{
		{"rerun with its evidence", "rerun", evidence(nil), ""},
		{"a null rerun on done", "done", nil, ""},
		{"evidence at its bounds", "rerun", evidence(map[string]any{"failed": strings.Repeat("f", 4000),
			"reran": strings.Repeat("r", 4000), "results": strings.Repeat("o", 16000)}), ""},
		{"the member missing", "done", "absent", "any"},
		{"no failure named", "rerun", evidence(map[string]any{"failed": "absent"}), "/rerun"},
		{"no command named", "rerun", evidence(map[string]any{"reran": "absent"}), "/rerun"},
		{"no result named", "rerun", evidence(map[string]any{"results": "absent"}), "/rerun"},
		{"an empty failure", "rerun", evidence(map[string]any{"failed": ""}), "/rerun/failed"},
		{"a failure past its length", "rerun", evidence(map[string]any{"failed": strings.Repeat("f", 4001)}), "/rerun/failed"},
		{"commands past their length", "rerun", evidence(map[string]any{"reran": strings.Repeat("r", 4001)}), "/rerun/reran"},
		{"results past their length", "rerun", evidence(map[string]any{"results": strings.Repeat("o", 16001)}), "/rerun/results"},
		{"results with a control character", "rerun", evidence(map[string]any{"results": "exit 0\x00"}), "/rerun/results"},
		{"a member besides the evidence", "rerun", evidence(map[string]any{"commit": "abc"}), "/rerun"},
		{"evidence as one string", "rerun", "it was flaky", "/rerun"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := s.Validate(returnBody(t, tc.status, map[string]any{"test_wrong": nil, "rerun": tc.rerun}), false)
			switch tc.path {
			case "":
				if len(errs) != 0 {
					t.Fatalf("violations %+v, want none", errs)
				}
			case "any":
				if len(errs) == 0 {
					t.Fatal("the body fits, want the rerun member required")
				}
			default:
				if !slices.ContainsFunc(errs, func(e contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
					return string(e.Path) == tc.path
				}) {
					t.Fatalf("violations %+v, want one at %s", errs, tc.path)
				}
			}
		})
	}
}
