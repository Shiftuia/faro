package results_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/resultschema"
)

// A result schema loads only inside the agent profile: the keywords the wire subset can carry or the worker checks
// in Go, a root that routes by a `status` string enum, the envelope's question and a file named for its `$id`.
// Anything else is refused at load, naming the file. INV-2, INV-3
func TestResultSchemaProfileAtLoad(t *testing.T) {
	good := second(t)[triageSchema]
	s := parseTriage(t)
	equal(t, "id", s.ID(), contract.OutputContract(triageID))
	equal(t, "sha256", string(s.SHA256()), digest(t, good))
	equal(t, "bytes kept as read", string(s.JSON()), string(good))
	want := []contract.StageOutcome{"accepted", "rejected", "unclear"}
	if !slices.Equal(s.RoutingKeys(), want) {
		t.Fatalf("routing keys %v, want %v (the status enum, in order)", s.RoutingKeys(), want)
	}

	props := func(d map[string]any) map[string]any { return object(t, d["properties"]) }
	prop := func(d map[string]any, name string) map[string]any { return object(t, props(d)[name]) }
	for _, tc := range []struct {
		name, keyword string
		edit          func(map[string]any)
	}{
		{"pattern", "pattern", func(d map[string]any) { prop(d, "label")["pattern"] = "^[a-z]+$" }},
		{"format", "format", func(d map[string]any) { prop(d, "reason")["format"] = "date-time" }},
		{"oneOf", "oneOf", func(d map[string]any) {
			q := prop(d, "question")
			q["oneOf"], q["anyOf"] = q["anyOf"], nil
			delete(q, "anyOf")
		}},
		{"not", "not", func(d map[string]any) { prop(d, "reason")["not"] = map[string]any{"const": ""} }},
		{"minimum", "minimum", func(d map[string]any) {
			props(d)["count"] = map[string]any{"type": "integer", "minimum": 0}
			d["required"] = append(d["required"].([]any), "count")
		}},
		{"patternProperties", "patternProperties", func(d map[string]any) {
			d["patternProperties"] = map[string]any{"^x": map[string]any{"type": "string"}}
		}},
		{"an unknown annotation", "x-faro-rule", func(d map[string]any) { prop(d, "reason")["x-faro-rule"] = "prose" }},
		{"an unknown text rule", "x-faro-text", func(d map[string]any) { prop(d, "label")["x-faro-text"] = "paragraph" }},
		{"an open root", "additionalProperties", func(d map[string]any) { d["additionalProperties"] = true }},
		{"an open nested object", "additionalProperties", func(d map[string]any) {
			props(d)["meta"] = map[string]any{"type": "object", "properties": map[string]any{"by": map[string]any{"type": "string"}}, "required": []any{"by"}}
			d["required"] = append(d["required"].([]any), "meta")
		}},
		{"a foreign $ref", "$ref", func(d map[string]any) { props(d)["owner"] = map[string]any{"$ref": "faro/common.v1#/$defs/key"} }},
		{"a status without enum", "status", func(d map[string]any) { delete(prop(d, "status"), "enum") }},
		{"a status that is not a string", "status", func(d map[string]any) { prop(d, "status")["type"] = "integer" }},
		{"no status", "status", func(d map[string]any) {
			delete(props(d), "status")
			d["required"] = slices.DeleteFunc(d["required"].([]any), func(v any) bool { return v == "status" })
		}},
		{"a status that is not required", "status", func(d map[string]any) {
			d["required"] = slices.DeleteFunc(d["required"].([]any), func(v any) bool { return v == "status" })
		}},
		{"a routing key that is no key", "status", func(d map[string]any) { prop(d, "status")["enum"] = []any{"accepted", "not a key"} }},
		{"a question of its own", "question", func(d map[string]any) {
			props(d)["question"] = map[string]any{"anyOf": []any{map[string]any{"$ref": "#/$defs/q"}, map[string]any{"type": "null"}}}
			d["$defs"] = map[string]any{"q": map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}, "required": []any{}}}
		}},
		{"a question that cannot be null", "question", func(d map[string]any) {
			props(d)["question"] = map[string]any{"$ref": "faro/result-envelope.v1#/$defs/question"}
		}},
		{"an array root", "type", func(d map[string]any) { d["type"] = "array" }},
		// The text rule reads a node's one type; a list of types or none at all would leave a string unchecked.
		{"a list of types", "type", func(d map[string]any) { props(d)["note"] = map[string]any{"type": []any{"string", "null"}} }},
		{"an untyped member", "type", func(d map[string]any) { props(d)["note"] = map[string]any{"description": "Anything."} }},
		{"an untyped anyOf branch", "type", func(d map[string]any) {
			props(d)["note"] = map[string]any{"anyOf": []any{map[string]any{"maxLength": 3}, map[string]any{"type": "null"}}}
		}},
		{"an id outside faro/", "$id", func(d map[string]any) { d["$id"] = "result.triage.v1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resultschema.Parse(triageFile, edited(t, good, tc.edit))
			if err == nil {
				t.Fatalf("Parse accepted a schema with %s", tc.name)
			}
			if !strings.Contains(err.Error(), triageFile) || !strings.Contains(err.Error(), tc.keyword) {
				t.Errorf("Parse error %q names neither %s nor %s", err, triageFile, tc.keyword)
			}
		})
	}
	t.Run("a file named for another id", func(t *testing.T) {
		if _, err := resultschema.Parse("result.triage.v2.json", good); err == nil || !strings.Contains(err.Error(), triageID) {
			t.Fatalf("Parse of %s under another name = %v, want a refusal naming %s", triageID, err, triageID)
		}
	})
	t.Run("a repeated member", func(t *testing.T) {
		twice := bytes.Replace(good, []byte(`"title":`), []byte(`"title": "again", "title":`), 1)
		if _, err := resultschema.Parse(triageFile, twice); err == nil {
			t.Fatal("Parse accepted a schema that repeats a member (INV-4)")
		}
	})
}

// The wire copy research's schema derives at load is what the CLI received from the generated copy before C3:
// the envelope's question inlined as #/$defs/question, x-faro-text and length bounds dropped. Only the root
// description changed (it named the retired codegen step). Comparing by value keeps member order out of it.
func TestResearchWireIsTheGolden(t *testing.T) {
	s := parseResearch(t)
	equal(t, "id", s.ID(), contract.OutputContract("faro/result.research.v2"))
	if !slices.Equal(s.RoutingKeys(), []contract.StageOutcome{"done", "blocked"}) {
		t.Fatalf("research routing keys %v, want [done blocked]", s.RoutingKeys())
	}
	if !json.Valid(s.Wire()) {
		t.Fatalf("wire is not JSON: %s", s.Wire())
	}
	golden := read(t, filepath.Join("testdata", "result.research.v2.wire.json"))
	if got, want := canonical(t, s.Wire()), canonical(t, golden); got != want {
		t.Fatalf("derived research wire differs from the golden:\n got %s\nwant %s", got, want)
	}
}

// The agent text rule is one generic rule over every string of any schema: valid UTF-8 without NUL, C0, DEL or C1,
// tab and line breaks only under block (the default), the key rule under key, lengths in characters. Checked here
// on a schema that is not research's, envelope question included. INV-2
func TestAgentTextRuleOnAnySchema(t *testing.T) {
	s := parseTriage(t)
	body := func(edit func(map[string]any)) []byte {
		b := map[string]any{"status": "accepted", "label": "ok", "reason": "Fine.", "tags": []any{"a", "b-c.d"}, "question": nil}
		if edit != nil {
			edit(b)
		}
		raw, err := json.Marshal(b)
		must(t, err)
		return raw
	}
	question := func(text, id, label string) map[string]any {
		return map[string]any{"text": text, "options": []any{map[string]any{"id": id, "label": label}}, "default_option": id}
	}
	for _, tc := range []struct {
		name string
		body []byte
		path string // "" when the body fits
	}{
		{"fits", body(nil), ""},
		{"block keeps tab and line breaks", body(func(b map[string]any) { b["reason"] = "one\ttwo\r\nthree" }), ""},
		{"line at 8 characters", body(func(b map[string]any) { b["label"] = "абвгдежз" }), ""},
		{"line of 9 characters", body(func(b map[string]any) { b["label"] = "абвгдежзи" }), "/label"},
		{"empty line", body(func(b map[string]any) { b["label"] = "" }), "/label"},
		{"newline in line", body(func(b map[string]any) { b["label"] = "a\nb" }), "/label"},
		{"tab in line", body(func(b map[string]any) { b["label"] = "a\tb" }), "/label"},
		{"NUL in block", body(func(b map[string]any) { b["reason"] = "a\x00b" }), "/reason"},
		{"C0 in block", body(func(b map[string]any) { b["reason"] = "a\x1bb" }), "/reason"},
		{"DEL in block", body(func(b map[string]any) { b["reason"] = "a\x7fb" }), "/reason"},
		{"C1 in block", body(func(b map[string]any) { b["reason"] = "a\u0085b" }), "/reason"},
		{"space in key", body(func(b map[string]any) { b["tags"] = []any{"two words"} }), "/tags/0"},
		{"control in key", body(func(b map[string]any) { b["tags"] = []any{"ok", "a\x01"} }), "/tags/1"},
		{"key of 65 characters", body(func(b map[string]any) { b["tags"] = []any{strings.Repeat("k", 65)} }), "/tags/0"},
		{"key of 64 characters", body(func(b map[string]any) { b["tags"] = []any{strings.Repeat("ключ", 16)} }), ""},
		{"too many items", body(func(b map[string]any) { b["tags"] = []any{"a", "b", "c", "d"} }), "/tags"},
		{"status outside the enum", body(func(b map[string]any) { b["status"] = "maybe" }), "/status"},
		{"envelope question fits", body(func(b map[string]any) {
			b["status"], b["question"] = "unclear", question("Which?\nPick one.", "go", "Go on")
		}), ""},
		{"NUL in the question", body(func(b map[string]any) {
			b["status"], b["question"] = "unclear", question("Which\x00?", "go", "Go on")
		}), "/question/text"},
		{"space in an option id", body(func(b map[string]any) {
			b["status"], b["question"] = "unclear", question("Which?", "go on", "Go on")
		}), "/question/options/0/id"},
		{"newline in an option label", body(func(b map[string]any) {
			b["status"], b["question"] = "unclear", question("Which?", "go", "Go\non")
		}), "/question/options/0/label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broken := s.Validate(tc.body, false)
			if tc.path == "" {
				if len(broken) > 0 {
					t.Fatalf("a fitting body was refused: %v", broken)
				}
				return
			}
			if !slices.ContainsFunc(broken, func(v contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
				return v.Path == tc.path && v.Keyword != ""
			}) {
				t.Fatalf("violations %v, want one at %s", broken, tc.path)
			}
		})
	}
	t.Run("nullable and nested strings", nullableAndNestedText)
	for name, raw := range map[string][]byte{
		"invalid UTF-8":     []byte(`{"status":"accepted","label":"ok","reason":"a` + "\xff" + `b","tags":[],"question":null}`),
		"an unknown member": body(func(b map[string]any) { b["extra"] = true }),
		"a missing member":  body(func(b map[string]any) { delete(b, "reason") }),
		"no JSON":           []byte(`{"status":`),
	} {
		t.Run(name, func(t *testing.T) {
			if broken := s.Validate(raw, false); len(broken) == 0 {
				t.Fatalf("Validate accepted a body with %s", name)
			}
		})
	}
}

// The text rule follows every string a schema can describe: a nullable one inside an anyOf branch and one in an
// object inside an array, as well as a plain member. X-7
func nullableAndNestedText(t *testing.T) {
	raw := edited(t, second(t)[triageSchema], func(d map[string]any) {
		props := object(t, d["properties"])
		props["note"] = map[string]any{"anyOf": []any{
			map[string]any{"type": "string", "x-faro-text": "line"}, map[string]any{"type": "null"},
		}}
		props["steps"] = map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": []any{"what"},
			"properties": map[string]any{"what": map[string]any{"type": "string", "x-faro-text": "line"}},
		}}
		d["required"] = append(d["required"].([]any), "note", "steps")
	})
	s, err := resultschema.Parse(triageFile, raw)
	must(t, err)
	body := func(note any, step string) []byte {
		b := map[string]any{"status": "accepted", "label": "ok", "reason": "Fine.", "tags": []any{}, "question": nil,
			"note": note, "steps": []any{map[string]any{"what": step}}}
		out, err := json.Marshal(b)
		must(t, err)
		return out
	}
	for _, tc := range []struct {
		name string
		body []byte
		path string
	}{
		{"fits with a null note", body(nil, "Read."), ""},
		{"fits with a note", body("One line.", "Read."), ""},
		{"newline in the nullable line", body("a\nb", "Read."), "/note"},
		{"escape in the nullable line", body("a\x1bb", "Read."), "/note"},
		{"newline in a nested line", body(nil, "a\nb"), "/steps/0/what"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broken := s.Validate(tc.body, false)
			if tc.path == "" {
				if len(broken) > 0 {
					t.Fatalf("a fitting body was refused: %v", broken)
				}
				return
			}
			if !slices.ContainsFunc(broken, func(v contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
				return v.Path == tc.path && v.Keyword == "x-faro-text"
			}) {
				t.Fatalf("violations %v, want x-faro-text at %s", broken, tc.path)
			}
		})
	}
}

// A result schema has one check of a body: its schema, the agent text rule and the envelope's question rules
// together, as the worker runs it once. No second check that leaves part of that out exists beside it for a caller to pick, so a
// stopping run's last turn is held to what any other turn is. INV-3
func TestASchemaHasOneBodyCheck(t *testing.T) {
	body := reflect.TypeFor[[]byte]()
	var checks []string
	schema := reflect.TypeFor[*resultschema.Schema]()
	for i := range schema.NumMethod() {
		method := schema.Method(i)
		for in := 1; in < method.Type.NumIn(); in++ {
			if method.Type.In(in) == body {
				checks = append(checks, method.Name)
				break
			}
		}
	}
	if !slices.Equal(checks, []string{"Validate"}) {
		t.Fatalf("methods of resultschema.Schema that take a body: %v, want only Validate", checks)
	}
}
