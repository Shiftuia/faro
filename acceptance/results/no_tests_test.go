package results_test

// The test author's no_tests outcome is data in the shipped faro/result.tests.v2, dev.repo v4's test author schema: its payload member is required and
// nullable, and on no_tests holds one or more reasons, each a block of agent text. Whether it is non-null exactly on
// no_tests is core's rule, as for test_right.

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// noTestsBody is a faro/result.tests.v2 body of status whose no_tests member is noTests ("absent" removes it).
func noTestsBody(t *testing.T, status string, noTests any) []byte {
	t.Helper()
	return returnBody(t, status, map[string]any{"test_right": nil, "no_tests": noTests})
}

func TestNoTestsIsATestAuthorOutcomeWithItsReasons(t *testing.T) {
	s := parseShipped(t, "result.tests.v2.json")
	equal(t, "id", s.ID(), "faro/result.tests.v2")
	if keys, want := s.RoutingKeys(), []contract.StageOutcome{"done", "blocked", "test_right", "no_tests"}; !slices.Equal(keys, want) {
		t.Fatalf("routing keys %v, want %v", keys, want)
	}
	reasons := func(list ...any) map[string]any { return map[string]any{"reasons": list} }
	docOnly := reasons("The findings change documentation alone.", "AGENTS.md: tests never assert documentation text.")
	for _, tc := range []struct {
		name    string
		status  string
		noTests any
		path    string // "" when the body fits, "any" for some violation
	}{
		{"no_tests with its reasons", "no_tests", docOnly, ""},
		{"test_right as in v1", "test_right", nil, ""},
		{"one reason", "no_tests", reasons("Docs only."), ""},
		{"a null payload on done", "done", nil, ""},
		{"the member missing", "done", "absent", "any"},
		{"no reason", "no_tests", reasons(), "/no_tests/reasons"},
		{"an empty reason", "no_tests", reasons(""), "/no_tests/reasons/0"},
		{"a reason that is no string", "no_tests", reasons(7), "/no_tests/reasons/0"},
		{"a reason with a control character", "no_tests", reasons("Docs\x00only."), "/no_tests/reasons/0"},
		{"a reason past its length", "no_tests", reasons(strings.Repeat("r", 2001)), "/no_tests/reasons/0"},
		{"a member besides the reasons", "no_tests", map[string]any{"reasons": []any{"Docs only."}, "tests": "none"}, "/no_tests"},
		{"reasons as one string", "no_tests", map[string]any{"reasons": "Docs only."}, "/no_tests/reasons"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := s.Validate(noTestsBody(t, tc.status, tc.noTests), false)
			switch tc.path {
			case "":
				if len(errs) != 0 {
					t.Fatalf("violations %+v, want none", errs)
				}
			case "any":
				if len(errs) == 0 {
					t.Fatal("the body fits, want the no_tests member required")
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
