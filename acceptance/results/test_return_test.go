package results_test

// The test return's two result schemas are data like any other: the implementer's names test_wrong among its
// outcomes with the disputed test, the test author's test_right with its reason, each member required and nullable,
// checked by the one body check. Nothing about either reaches the validation of an unrelated schema.

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/resultschema"
)

func parseShipped(t *testing.T, file string) *resultschema.Schema {
	t.Helper()
	s, err := resultschema.Parse(file, shipped.AllSchemas(t)["schemas/"+file])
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
	wrong := map[string]any{"test": "tests/fixture_test.go TestFixture", "reason": "AC-1 says 1.",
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
		{"result.implement.v3.json", "faro/result.implement.v3", []contract.StageOutcome{"done", "blocked", "test_wrong", "rerun"},
			"test_wrong", map[string]any{"test_wrong": wrong, "rerun": nil}, ""},
		{"result.implement.v3.json", "faro/result.implement.v3", nil, "done", map[string]any{"test_wrong": nil, "rerun": nil}, ""},
		{"result.implement.v3.json", "faro/result.implement.v3", nil, "done", map[string]any{"test_wrong": "absent", "rerun": nil}, "any"},
		{"result.implement.v3.json", "faro/result.implement.v3", nil, "test_wrong",
			map[string]any{"test_wrong": map[string]any{"test": "a\nb", "reason": "r", "evidence": "e"}, "rerun": nil}, "/test_wrong/test"},
		{"result.implement.v3.json", "faro/result.implement.v3", nil, "test_wrong",
			map[string]any{"test_wrong": map[string]any{"test": "t", "reason": "r"}, "rerun": nil}, "/test_wrong"},
		{"result.implement.v3.json", "faro/result.implement.v3", nil, "test_right", map[string]any{"test_wrong": nil, "rerun": nil}, "/status"},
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
