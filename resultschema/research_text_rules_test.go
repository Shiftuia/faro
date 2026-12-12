package resultschema

import (
	"encoding/json"
	"strings"
	"testing"
)

// researchResult is a fitting research result, blocked on a question offering "go" with the stopping default.
func researchResult() map[string]any {
	return map[string]any{
		"status": "blocked", "title": "t", "summary": "s", "document_md": "# d",
		"sources":        []any{map[string]any{"kind": "repo_path", "ref": "docs/a.md", "note": "n"}},
		"findings":       []any{map[string]any{"finding": "f", "evidence": "e", "confidence": "high"}},
		"open_questions": []any{"q"},
		"question": map[string]any{"text": "Continue?", "default_option": "cancel",
			"options": []any{map[string]any{"id": "go", "label": "Go"}}},
	}
}

func researchItem(b map[string]any, array string) map[string]any {
	return b[array].([]any)[0].(map[string]any)
}

func researchQuestion(b map[string]any) map[string]any { return b["question"].(map[string]any) }

// The shipped research schema is the worker's one check of an agent's result: it refuses a control character in
// every string (tab and line breaks only in block text), the question's length bounds, an option id with an ASCII
// space and an agent option taking the fixed stopping option's id.
func TestResearchSchemaRefusesTextOutsideEachFieldsRule(t *testing.T) {
	s, err := Parse("result.research.v2.json", shipped(t, "result.research.v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(t *testing.T, name, value string, set func(map[string]any, string), want bool) {
		t.Helper()
		body := researchResult()
		set(body, value)
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Validate(raw, true); (len(got) == 0) != want {
			t.Errorf("%s %q: violations %v, want fitting %v", name, value, got, want)
		}
	}
	type field struct {
		name  string
		block bool
		set   func(map[string]any, string)
	}
	for _, f := range []field{
		{"title", false, func(b map[string]any, v string) { b["title"] = v }},
		{"summary", true, func(b map[string]any, v string) { b["summary"] = v }},
		{"document_md", true, func(b map[string]any, v string) { b["document_md"] = v }},
		{"sources[].ref", true, func(b map[string]any, v string) { researchItem(b, "sources")["ref"] = v }},
		{"sources[].note", true, func(b map[string]any, v string) { researchItem(b, "sources")["note"] = v }},
		{"findings[].finding", true, func(b map[string]any, v string) { researchItem(b, "findings")["finding"] = v }},
		{"findings[].evidence", true, func(b map[string]any, v string) { researchItem(b, "findings")["evidence"] = v }},
		{"open_questions[]", true, func(b map[string]any, v string) { b["open_questions"] = []any{v} }},
		{"question.text", true, func(b map[string]any, v string) { researchQuestion(b)["text"] = v }},
		{"question.options[].label", false, func(b map[string]any, v string) { researchItem(researchQuestion(b), "options")["label"] = v }},
		{"question.options[].id", false, func(b map[string]any, v string) { researchItem(researchQuestion(b), "options")["id"] = v }},
		{"question.default_option", false, func(b map[string]any, v string) { researchQuestion(b)["default_option"] = v }},
	} {
		for _, c := range []string{"\x00", "\x07", "\x7f", "\u0085"} {
			check(t, f.name, "до"+c+"после", f.set, false)
		}
		check(t, f.name, "до\t\r\nпосле", f.set, f.block)
	}
	text := func(b map[string]any, v string) { researchQuestion(b)["text"] = v }
	id := func(b map[string]any, v string) { researchItem(researchQuestion(b), "options")["id"] = v }
	label := func(b map[string]any, v string) { researchItem(researchQuestion(b), "options")["label"] = v }
	for _, tc := range []struct {
		name string
		set  func(map[string]any, string)
		max  int
	}{{"question.text", text, 4000}, {"question.options[].id", id, 64}, {"question.options[].label", label, 200}} {
		check(t, tc.name, "", tc.set, false)
		check(t, tc.name, "д", tc.set, true)
		check(t, tc.name, strings.Repeat("д", tc.max), tc.set, true)
		check(t, tc.name, strings.Repeat("д", tc.max+1), tc.set, false)
	}
	for _, tc := range []struct {
		id   string
		want bool
	}{{"continue research", false}, {"go-ahead.v1_x", true}, {"go ahead", true}, {"cancel", false}, {"cancel-later", true}} {
		check(t, "question.options[].id", tc.id, id, tc.want)
	}
}
