package results_test

// The test return's two result schemas are data like any other: the implementer's names test_wrong among its
// outcomes with the disputed tests, the test author's test_right with its reason, each member required and nullable,
// checked by the one body check. Nothing about either reaches the validation of an unrelated schema.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/resultschema"
)

func parseShipped(t *testing.T, file string) *resultschema.Schema {
	t.Helper()
	// A schema only a released declaration still names (result.implement.v4, dev.repo v8's) is kept beside it.
	s, err := resultschema.Parse(file, shipped.ResultSchemaFile(t, "schemas/"+file))
	must(t, err)
	return s
}

// returnBody is a body of the dev result shape with status and the members extra adds or replaces ("absent" removes
// one).
func returnBody(t *testing.T, status string, extra map[string]any) []byte {
	t.Helper()
	b := map[string]any{"status": status, "title": "Fixture change", "summary": "Changed the fixture.",
		"changes_md": "One change.", "checks": []any{}, "question": nil, "found": []any{}}
	for k, v := range extra {
		if v == "absent" {
			delete(b, k)
			continue
		}
		b[k] = v
	}
	raw, err := json.Marshal(b)
	must(t, err)
	return raw
}

// The schemas are shape alone: whether a payload must be non-null on its outcome is core's rule for a declaration
// with the test return, so a null payload fits here on any status.
func TestTestReturnSchemasNameTheirOutcomesAndPayloads(t *testing.T) {
	wrong := map[string]any{"tests": []any{map[string]any{"test": "tests/fixture_test.go TestFixture", "reason": "AC-1 says 1."}},
		"evidence": "fixture_test.go:1: want 2\n\tgot 1"}
	right := map[string]any{"reason": "AC-1 says 2.\nThe test stands."}
	for _, tc := range []struct {
		file   string
		id     contract.OutputContract
		keys   []contract.StageOutcome
		status string
		extra  map[string]any
		path   string // "" when the body fits, "any" for some violation
	}{
		{"result.implement.v4.json", "faro/result.implement.v4", []contract.StageOutcome{"done", "blocked", "test_wrong", "rerun"},
			"test_wrong", map[string]any{"test_wrong": wrong, "rerun": nil}, ""},
		{"result.implement.v4.json", "faro/result.implement.v4", nil, "done", map[string]any{"test_wrong": nil, "rerun": nil}, ""},
		{"result.implement.v4.json", "faro/result.implement.v4", nil, "done", map[string]any{"test_wrong": "absent", "rerun": nil}, "any"},
		{"result.implement.v4.json", "faro/result.implement.v4", nil, "test_wrong",
			map[string]any{"test_wrong": map[string]any{"tests": []any{map[string]any{"test": "a\nb", "reason": "r"}}, "evidence": "e"},
				"rerun": nil}, "/test_wrong/tests/0/test"},
		{"result.implement.v4.json", "faro/result.implement.v4", nil, "test_wrong",
			map[string]any{"test_wrong": map[string]any{"tests": []any{map[string]any{"test": "t", "reason": "r"}}}, "rerun": nil},
			"/test_wrong"},
		{"result.implement.v4.json", "faro/result.implement.v4", nil, "test_right", map[string]any{"test_wrong": nil, "rerun": nil}, "/status"},
		{"result.tests.v3.json", "faro/result.tests.v3", []contract.StageOutcome{"done", "blocked", "test_right", "no_tests"},
			"test_right", map[string]any{"test_right": right, "no_tests": nil}, ""},
		{"result.tests.v3.json", "faro/result.tests.v3", nil, "done", map[string]any{"test_right": nil, "no_tests": nil}, ""},
		{"result.tests.v3.json", "faro/result.tests.v3", nil, "done", map[string]any{"test_right": "absent", "no_tests": nil}, "any"},
		{"result.tests.v3.json", "faro/result.tests.v3", nil, "test_wrong", map[string]any{"test_right": nil, "no_tests": nil}, "/status"},
	} {
		s := parseShipped(t, tc.file)
		equal(t, "id", s.ID(), tc.id)
		if tc.keys != nil && !slices.Equal(s.RoutingKeys(), tc.keys) {
			t.Fatalf("%s routing keys %v, want %v", tc.file, s.RoutingKeys(), tc.keys)
		}
		errs := s.Validate(returnBody(t, tc.status, tc.extra), false)
		switch tc.path {
		case "":
			if len(errs) != 0 {
				t.Errorf("%s %s %v: violations %+v, want none", tc.file, tc.status, tc.extra, errs)
			}
		case "any":
			if len(errs) == 0 {
				t.Errorf("%s %s %v fits, want the member required", tc.file, tc.status, tc.extra)
			}
		default:
			if !slices.ContainsFunc(errs, func(e contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
				return string(e.Path) == tc.path
			}) {
				t.Errorf("%s %s %v: violations %+v, want one at %s", tc.file, tc.status, tc.extra, errs, tc.path)
			}
		}
	}
}

// wrongList is a faro/result.implement.v4 test_wrong of n tests, the members of edit replacing the first test's own
// ("absent" removes one).
func wrongList(n int, edit map[string]any) map[string]any {
	tests := make([]any, 0, n)
	for i := range n {
		tests = append(tests, map[string]any{"test": fmt.Sprintf("acceptance/fixture/fixture_test.go TestFixture%02d", i+1),
			"reason": fmt.Sprintf("Test %d contradicts AC-1: the brief asks for success.", i+1)})
	}
	if n > 0 {
		first := tests[0].(map[string]any)
		for k, v := range edit {
			if v == "absent" {
				delete(first, k)
				continue
			}
			first[k] = v
		}
	}
	return map[string]any{"tests": tests, "evidence": "fixture_test.go:12: want an error\n\tgot nil\nAC-1: the call succeeds."}
}

// The live defect of task 5623: the implementer found dozens of contradicting tests, and result.implement.v3's
// test_wrong held one test of at most 500 characters, so every result naming them all broke the schema.
// faro/result.implement.v4's test_wrong lists the tests, 1 to 50, each {test, reason} with test one line of 1 to 500
// characters and reason a block of 1 to 4000, under one evidence block of 1 to 32000.
func TestTestWrongListsEveryWrongTestWithItsReason(t *testing.T) {
	s := parseShipped(t, "result.implement.v4.json")
	equal(t, "id", s.ID(), "faro/result.implement.v4")
	for _, tc := range []struct {
		name  string
		wrong any
		path  string // "" when the body fits, else the path of a violation
	}{
		{"twenty tests", wrongList(20, nil), ""},
		{"one test", wrongList(1, nil), ""},
		{"fifty tests", wrongList(50, nil), ""},
		{"fifty-one tests", wrongList(51, nil), "/test_wrong/tests"},
		{"no test", wrongList(0, nil), "/test_wrong/tests"},
		{"a test over 500 characters", wrongList(20, map[string]any{"test": strings.Repeat("t", 501)}), "/test_wrong/tests/0/test"},
		{"a test of 500 characters", wrongList(20, map[string]any{"test": strings.Repeat("t", 500)}), ""},
		{"an empty test name", wrongList(2, map[string]any{"test": ""}), "/test_wrong/tests/0/test"},
		{"a test without its reason", wrongList(2, map[string]any{"reason": "absent"}), "/test_wrong/tests/0"},
		{"a reason over 4000 characters", wrongList(2, map[string]any{"reason": strings.Repeat("r", 4001)}), "/test_wrong/tests/0/reason"},
		{"a member of the test's own", wrongList(2, map[string]any{"evidence": "per test"}), "/test_wrong/tests/0"},
		{"evidence over 32000 characters", map[string]any{"tests": wrongList(1, nil)["tests"], "evidence": strings.Repeat("e", 32001)},
			"/test_wrong/evidence"},
		{"no evidence", map[string]any{"tests": wrongList(3, nil)["tests"]}, "/test_wrong"},
		{"v3's single test", map[string]any{"test": "a_test.go TestA", "reason": "r", "evidence": "e"}, "/test_wrong"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := s.Validate(returnBody(t, "test_wrong", map[string]any{"test_wrong": tc.wrong, "rerun": nil}), false)
			if tc.path == "" {
				if len(errs) != 0 {
					t.Fatalf("violations %+v, want none", errs)
				}
				return
			}
			if !slices.ContainsFunc(errs, func(e contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
				return string(e.Path) == tc.path
			}) {
				t.Fatalf("violations %+v, want one at %s", errs, tc.path)
			}
		})
	}
}

// A schema of its own whose member is named after one of its outcomes validates by its own keywords alone: a passed
// body counting zero failures fits, as it did before the test return's outcomes had payloads.
func TestAMemberNamedAfterAnOutcomeIsAnOrdinaryMember(t *testing.T) {
	const file = "result.tally.v1.json"
	raw := []byte(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "faro/result.tally.v1",
  "type": "object",
  "additionalProperties": false,
  "required": ["status", "passed", "failed", "test_wrong", "test_right"],
  "properties": {
    "status": {"type": "string", "enum": ["passed", "failed", "test_wrong", "test_right"]},
    "passed": {"type": "integer"},
    "failed": {"type": "integer"},
    "test_wrong": {"type": "integer"},
    "test_right": {"type": "integer"}
  }
}`)
	s, err := resultschema.Parse(file, raw)
	must(t, err)
	for _, status := range []string{"passed", "failed", "test_wrong", "test_right"} {
		body := []byte(`{"status":"` + status + `","passed":3,"failed":0,"test_wrong":0,"test_right":0}`)
		if errs := s.Validate(body, false); len(errs) != 0 {
			t.Errorf("status %s with every count 0: violations %+v, want none", status, errs)
		}
	}
}
