package results_test

// Found items (task 3791) are data in four new result schemas, each its predecessor with the required member found:
// a list of at most 20 items, each {title, brief, tier, kind, repo} with title one line of 1 to 200 characters,
// brief a block of 1 to 8000, tier S, M or L, kind defect, debt or spec-gap and repo a key. The predecessors stay
// frozen for the tasks pinned to them; the status enums do not change. result.implement.v3 (task 4555) keeps found
// and adds the outcome rerun; its successor result.implement.v4 (task 5844) keeps both, and result.implement.v5
// (task 8794) adds the outcome recheck. result.review.v3 and result.design.v1 (task 17744) carry them as well.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// foundSchemas are the schemas that carry found items, the outcomes of each and a body of each without found.
var foundSchemas = []struct {
	file string
	id   contract.OutputContract
	keys []contract.StageOutcome
	body map[string]any
}{
	{"result.tests.v3.json", "faro/result.tests.v3", []contract.StageOutcome{"done", "blocked", "test_right", "no_tests"},
		map[string]any{"status": "done", "title": "Fixture tests", "summary": "Wrote the tests.", "changes_md": "Tests.",
			"checks": []any{}, "question": nil, "test_right": nil, "no_tests": nil}},
	{"result.implement.v4.json", "faro/result.implement.v4", []contract.StageOutcome{"done", "blocked", "test_wrong", "rerun"},
		map[string]any{"status": "done", "title": "Fixture change", "summary": "Changed the fixture.", "changes_md": "One change.",
			"checks": []any{}, "question": nil, "test_wrong": nil, "rerun": nil}},
	{"result.implement.v5.json", "faro/result.implement.v5", []contract.StageOutcome{"done", "blocked", "test_wrong", "rerun", "recheck"},
		map[string]any{"status": "done", "title": "Fixture change", "summary": "Changed the fixture.", "changes_md": "One change.",
			"checks": []any{}, "question": nil, "test_wrong": nil, "rerun": nil, "recheck": nil}},
	{"result.review.v2.json", "faro/result.review.v2", []contract.StageOutcome{"approve", "changes", "blocked"},
		map[string]any{"status": "approve", "summary": "Reviewed against every criterion.", "question": nil,
			"findings": []any{map[string]any{"path": "a.go", "line": 3, "severity": "non_blocking", "message": "Rename it."}}}},
	{"result.review.v3.json", "faro/result.review.v3", []contract.StageOutcome{"approve", "changes", "redesign", "blocked"},
		map[string]any{"status": "redesign", "summary": "The design note is wrong.", "question": nil,
			"findings": []any{map[string]any{"path": "a.go", "line": 3, "severity": "blocking", "message": "The note puts the rule in core."}}}},
	{"result.design.v1.json", "faro/result.design.v1", []contract.StageOutcome{"done", "blocked"},
		map[string]any{"status": "done", "summary": "Designed the change.", "design_md": "# Design\n", "question": nil}},
	{"result.dev.v2.json", "faro/result.dev.v2", []contract.StageOutcome{"done", "blocked"},
		map[string]any{"status": "done", "title": "Fixture change", "summary": "Changed the fixture.", "changes_md": "One change.",
			"checks": []any{}, "question": nil}},
}

// foundItem is a fitting found item with the members of edit replacing its own ("absent" removes one).
func foundItem(edit map[string]any) map[string]any {
	it := map[string]any{"title": "hostres: the reclaim loop leaks a lease on a restart",
		"brief": "store/reclaim.go:88: a daemon restart leaves the lease granted.\nFix: release it in phase B's rollback.",
		"tier":  "S", "kind": "defect", "repo": "hostres"}
	for k, v := range edit {
		if v == "absent" {
			delete(it, k)
			continue
		}
		it[k] = v
	}
	return it
}

func withFound(t *testing.T, body map[string]any, found any) []byte {
	t.Helper()
	b := make(map[string]any, len(body)+1)
	for k, v := range body {
		b[k] = v
	}
	if found != "absent" {
		b["found"] = found
	}
	raw, err := json.Marshal(b)
	must(t, err)
	return raw
}

func TestFoundItemsAreARequiredListInEachNewSchema(t *testing.T) {
	many := make([]any, 21)
	for i := range many {
		many[i] = foundItem(map[string]any{"title": "Item " + strings.Repeat("i", i+1)})
	}
	for _, s := range foundSchemas {
		t.Run(s.file, func(t *testing.T) {
			schema := parseShipped(t, s.file)
			equal(t, "id", schema.ID(), s.id)
			if !slices.Equal(schema.RoutingKeys(), s.keys) {
				t.Fatalf("routing keys %v, want %v", schema.RoutingKeys(), s.keys)
			}
			for _, tc := range []struct {
				name  string
				found any
				path  string // "" when the body fits, "any" for some violation
			}{
				{"no item", []any{}, ""},
				{"two items", []any{foundItem(nil), foundItem(map[string]any{"tier": "L", "kind": "spec-gap", "repo": "second-brain"})}, ""},
				{"debt of tier M", []any{foundItem(map[string]any{"tier": "M", "kind": "debt"})}, ""},
				{"twenty items", many[:20], ""},
				{"the member missing", "absent", "any"},
				{"null", nil, "/found"},
				{"twenty-one items", many, "/found"},
				{"an item without its repo", []any{foundItem(map[string]any{"repo": "absent"})}, "/found/0"},
				{"an item with another member", []any{foundItem(map[string]any{"priority": "p1"})}, "/found/0"},
				{"an unknown tier", []any{foundItem(map[string]any{"tier": "XL"})}, "/found/0/tier"},
				{"an unknown kind", []any{foundItem(map[string]any{"kind": "bug"})}, "/found/0/kind"},
				{"a title over two lines", []any{foundItem(map[string]any{"title": "Leak\non restart"})}, "/found/0/title"},
				{"an empty title", []any{foundItem(map[string]any{"title": ""})}, "/found/0/title"},
				{"a title past its length", []any{foundItem(map[string]any{"title": strings.Repeat("t", 201)})}, "/found/0/title"},
				{"an empty brief", []any{foundItem(map[string]any{"brief": ""})}, "/found/0/brief"},
				{"a brief past its length", []any{foundItem(map[string]any{"brief": strings.Repeat("b", 8001)})}, "/found/0/brief"},
				{"a brief with a control character", []any{foundItem(map[string]any{"brief": "leak\x00"})}, "/found/0/brief"},
				{"a repo with a space", []any{foundItem(map[string]any{"repo": "host res"})}, "/found/0/repo"},
				{"an item that is no object", []any{"store/reclaim.go:88 leaks"}, "/found/0"},
			} {
				errs := schema.Validate(withFound(t, s.body, tc.found), false)
				switch tc.path {
				case "":
					if len(errs) != 0 {
						t.Errorf("%s: violations %+v, want none", tc.name, errs)
					}
				case "any":
					if len(errs) == 0 {
						t.Errorf("%s: the body fits, want found required", tc.name)
					}
				default:
					if !slices.ContainsFunc(errs, func(e contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
						return string(e.Path) == tc.path
					}) {
						t.Errorf("%s: violations %+v, want one at %s", tc.name, errs, tc.path)
					}
				}
			}
		})
	}
}
