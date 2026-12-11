package results_test

// implement's recheck outcome (task 8794) is data in faro/result.implement.v5, dev.repo v9's implement schema:
// result.implement.v4 with the outcome recheck and the required nullable member recheck, on recheck an object naming
// the flaky tests (1 to 20, each one line of 1 to 500 characters) and one evidence block (1 to 16000). Whether it is
// non-null exactly on recheck, and that recheck answers only a failed check on an unchanged tree, is core's rule.

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestRecheckIsAnImplementOutcomeNamingTheFlakyTests(t *testing.T) {
	s := parseShipped(t, "result.implement.v5.json")
	equal(t, "id", s.ID(), "faro/result.implement.v5")
	if keys, want := s.RoutingKeys(), []contract.StageOutcome{"done", "blocked", "test_wrong", "rerun", "recheck"}; !slices.Equal(keys, want) {
		t.Fatalf("routing keys %v, want %v", keys, want)
	}
	claim := func(edit map[string]any) map[string]any {
		c := map[string]any{"tests": []any{"./acceptance/step4 TestLeaseReclaim"},
			"evidence": "--- FAIL: TestLeaseReclaim (229.01s)\ngo test -count=5 ./acceptance/step4/: ok 5 of 5"}
		for k, v := range edit {
			if v == "absent" {
				delete(c, k)
				continue
			}
			c[k] = v
		}
		return c
	}
	names := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = "./acceptance/step4 TestCase" + strings.Repeat("x", i+1)
		}
		return out
	}
	for _, tc := range []struct {
		name    string
		status  string
		recheck any
		path    string // "" when the body fits, "any" for some violation
	}{
		{"recheck naming its flaky test", "recheck", claim(nil), ""},
		{"a null recheck on done", "done", nil, ""},
		{"twenty tests and evidence at its bound", "recheck", claim(map[string]any{"tests": names(20),
			"evidence": strings.Repeat("e", 16000)}), ""},
		{"the member missing", "done", "absent", "any"},
		{"no test named", "recheck", claim(map[string]any{"tests": []any{}}), "/recheck/tests"},
		{"more than twenty tests", "recheck", claim(map[string]any{"tests": names(21)}), "/recheck/tests"},
		{"a test name of two lines", "recheck", claim(map[string]any{"tests": []any{"a\nb"}}), "/recheck/tests/0"},
		{"a test name past its length", "recheck", claim(map[string]any{"tests": []any{strings.Repeat("t", 501)}}), "/recheck/tests/0"},
		{"no evidence", "recheck", claim(map[string]any{"evidence": "absent"}), "/recheck"},
		{"evidence past its length", "recheck", claim(map[string]any{"evidence": strings.Repeat("e", 16001)}), "/recheck/evidence"},
		{"a member besides the claim", "recheck", claim(map[string]any{"commit": "abc"}), "/recheck"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := s.Validate(returnBody(t, tc.status, map[string]any{"test_wrong": nil, "rerun": nil, "recheck": tc.recheck}), false)
			switch tc.path {
			case "":
				if len(errs) != 0 {
					t.Fatalf("violations %+v, want none", errs)
				}
			case "any":
				if len(errs) == 0 {
					t.Fatal("the body fits, want the recheck member required")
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
