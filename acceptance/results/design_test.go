package results_test

// The architect's result (task 17744) is data in faro/result.design.v1: done or blocked, the envelope question
// nullable, and design_md, the note in markdown, required and nullable, on done a block of 1 to 12000 characters.
// Whether the note is non-null exactly on done is the declaration's outcome rule (required_members). The review's
// faro/result.review.v3 is faro/result.review.v2 with the outcome redesign.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// designBody is a faro/result.design.v1 body of status whose design_md is note ("absent" removes it).
func designBody(t *testing.T, status string, note any) []byte {
	t.Helper()
	body := map[string]any{"status": status, "summary": "Designed the change.", "question": nil, "found": []any{}}
	if status == "blocked" {
		body["question"] = map[string]any{"text": "Which port owns the rule?", "default_option": "graph",
			"options": []any{map[string]any{"id": "graph", "label": "core/graph"}, map[string]any{"id": "task", "label": "core/task"}}}
	}
	if note != "absent" {
		body["design_md"] = note
	}
	raw, err := json.Marshal(body)
	must(t, err)
	return raw
}

func TestDesignResultCarriesABoundedNoteOrAQuestion(t *testing.T) {
	s := parseShipped(t, "result.design.v1.json")
	equal(t, "id", s.ID(), "faro/result.design.v1")
	if keys, want := s.RoutingKeys(), []contract.StageOutcome{"done", "blocked"}; !slices.Equal(keys, want) {
		t.Fatalf("routing keys %v, want %v", keys, want)
	}
	if !s.HasQuestion() {
		t.Fatal("result.design.v1 carries no envelope question, want blocked to ask one")
	}
	note := "# Design\n\n## Ports\n\n- core/graph owns the entry by tier.\n"
	for _, tc := range []struct {
		name   string
		status string
		note   any
		path   string // "" when the body fits, "any" for some violation
	}{
		{"done with its note", "done", note, ""},
		{"a note at its bound", "done", strings.Repeat("n", 12000), ""},
		{"blocked with a question and no note", "blocked", nil, ""},
		{"the note missing", "done", "absent", "any"},
		{"an empty note", "done", "", "/design_md"},
		{"a note past its bound", "done", strings.Repeat("n", 12001), "/design_md"},
		{"a note with a control character", "done", "# Design\x00", "/design_md"},
		{"a note that is no string", "done", 7, "/design_md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := s.Validate(designBody(t, tc.status, tc.note), false)
			switch tc.path {
			case "":
				if len(errs) != 0 {
					t.Fatalf("violations %+v, want none", errs)
				}
			case "any":
				if len(errs) == 0 {
					t.Fatal("the body fits, want design_md required")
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

// review.v3 adds redesign to review.v2's outcomes and keeps every other member: a v2 body fits v3, and redesign is a
// fitting status there and none in v2.
func TestReviewV3AddsRedesign(t *testing.T) {
	v2, v3 := parseShipped(t, "result.review.v2.json"), parseShipped(t, "result.review.v3.json")
	if keys, want := v3.RoutingKeys(), []contract.StageOutcome{"approve", "changes", "redesign", "blocked"}; !slices.Equal(keys, want) {
		t.Fatalf("review.v3 routing keys %v, want %v", keys, want)
	}
	if !v3.HasQuestion() {
		t.Fatal("review.v3 carries no envelope question, want blocked to ask one")
	}
	body := func(status string) []byte {
		raw, err := json.Marshal(map[string]any{"status": status, "summary": "Reviewed against every criterion.",
			"findings": []any{map[string]any{"path": "a.go", "line": 3, "severity": "blocking", "message": "The note is wrong."}},
			"question": nil, "found": []any{}})
		must(t, err)
		return raw
	}
	for _, status := range []string{"approve", "changes"} {
		if errs := v3.Validate(body(status), false); len(errs) != 0 {
			t.Errorf("a v2 %s body breaks v3: %+v", status, errs)
		}
	}
	if errs := v3.Validate(body("redesign"), false); len(errs) != 0 {
		t.Errorf("a redesign body breaks v3: %+v", errs)
	}
	if errs := v2.Validate(body("redesign"), false); len(errs) == 0 {
		t.Error("review.v2 accepts redesign, want it frozen without it")
	}
}
