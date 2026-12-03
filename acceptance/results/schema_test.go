package results_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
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
	t.Run("a text rule off a string", misplacedTextRule)
	t.Run("an anyOf that names no one node", ambiguousAnyOf)
	t.Run("an anyOf node with keywords of its own", anyOfExtras)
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
	t.Run("strings the schema leaves open", openStringsText)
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
		props["lines"] = map[string]any{"type": "array", "items": map[string]any{"anyOf": []any{
			map[string]any{"type": "string", "x-faro-text": "line"}, map[string]any{"type": "null"},
		}}}
		props["owner"] = map[string]any{"anyOf": []any{
			map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"by"},
				"properties": map[string]any{"by": map[string]any{"type": "string", "x-faro-text": "key"}},
			},
			map[string]any{"type": "null"},
		}}
		d["required"] = append(d["required"].([]any), "note", "steps", "lines", "owner")
	})
	s, err := resultschema.Parse(triageFile, raw)
	must(t, err)
	body := func(note any, step string, edit ...func(map[string]any)) []byte {
		b := map[string]any{"status": "accepted", "label": "ok", "reason": "Fine.", "tags": []any{}, "question": nil,
			"note": note, "steps": []any{map[string]any{"what": step}}, "lines": []any{"One.", nil}, "owner": nil}
		for _, e := range edit {
			e(b)
		}
		out, err := json.Marshal(b)
		must(t, err)
		return out
	}
	lines := func(l ...any) func(map[string]any) { return func(b map[string]any) { b["lines"] = l } }
	owner := func(by string) func(map[string]any) {
		return func(b map[string]any) { b["owner"] = map[string]any{"by": by} }
	}
	for _, tc := range []struct {
		name string
		body []byte
		path string
	}{
		{"fits with a null note", body(nil, "Read."), ""},
		{"fits with a note", body("One line.", "Read."), ""},
		{"fits with an owner", body(nil, "Read.", owner("dima")), ""},
		{"newline in the nullable line", body("a\nb", "Read."), "/note"},
		{"tab in the nullable line", body("a\tb", "Read."), "/note"},
		{"carriage return in the nullable line", body("a\rb", "Read."), "/note"},
		{"escape in the nullable line", body("a\x1bb", "Read."), "/note"},
		{"newline in a nested line", body(nil, "a\nb"), "/steps/0/what"},
		{"tab in a nullable line inside an array", body(nil, "Read.", lines(nil, "a\tb")), "/lines/1"},
		{"space in a key inside a nullable object", body(nil, "Read.", owner("two words")), "/owner/by"},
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

// The text rule is a rule over every string the body holds, not over the strings a schema node happens to
// describe: an array without items lets the agent put any value there, and each string in it, at any depth,
// object member names included, still gets the block baseline. X-7
func openStringsText(t *testing.T) {
	raw := edited(t, second(t)[triageSchema], func(d map[string]any) {
		object(t, d["properties"])["notes"] = map[string]any{"type": "array"}
		d["required"] = append(d["required"].([]any), "notes")
	})
	s, err := resultschema.Parse(triageFile, raw)
	must(t, err)
	body := func(notes ...any) []byte {
		b := map[string]any{"status": "accepted", "label": "ok", "reason": "Fine.", "tags": []any{}, "question": nil,
			"notes": notes}
		out, err := json.Marshal(b)
		must(t, err)
		return out
	}
	for _, tc := range []struct {
		name string
		body []byte
		path string // the violation's path, or a prefix of it for a member name; "" when the body fits
	}{
		{"fits", body("Plain.", 1, true, nil, map[string]any{"k": "v"}, []any{"x"}), ""},
		{"block allows tab and line breaks", body("a\tb\r\nc"), ""},
		{"NUL in an element", body("a\x00b"), "/notes/0"},
		{"escape in a later element", body("ok", "a\x1bb"), "/notes/1"},
		{"DEL in an element", body("a\x7fb"), "/notes/0"},
		{"C1 in an element", body("a\u0085b"), "/notes/0"},
		{"C1 in a nested array", body([]any{"ok", "a\u009bb"}), "/notes/0/1"},
		{"NUL in a member of an element", body(map[string]any{"k": "a\x00b"}), "/notes/0/k"},
		{"NUL in a member name", body(map[string]any{"a\x00b": 1}), "/notes/0"},
		{"C1 in a nested member name", body(map[string]any{"k": map[string]any{"a\u0085": "v"}}), "/notes/0/k"},
		// A member the agent names "question" is the envelope's question only where the schema declares one.
		{"NUL in a string named question", body(map[string]any{"question": "a\x00b"}), "/notes/0/question"},
		{"escape in an object named question", body(map[string]any{"question": map[string]any{"x": "\x1b"}}), "/notes/0/question/x"},
		{"C1 in a member name under question", body(map[string]any{"question": map[string]any{"text": "ok", "a\u0085": 1}}), "/notes/0/question"},
		{"NUL in a question text that is a list", body(map[string]any{"question": map[string]any{"text": []any{"a\x00"}}}), "/notes/0/question/text"},
		{"escape in an unknown option member", body(map[string]any{"question": map[string]any{
			"text": "ok", "options": []any{map[string]any{"id": "go", "label": "Go", "x": "a\x1b"}}, "default_option": "go",
		}}), "/notes/0/question/options/0"},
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
				return strings.HasPrefix(v.Path, tc.path) && v.Keyword == "x-faro-text"
			}) {
				t.Fatalf("violations %v, want x-faro-text at %s", broken, tc.path)
			}
		})
	}
	// The violations land in the stage_run_ended event, so one body yields them in one order on every run.
	t.Run("violations in a stable order", func(t *testing.T) {
		many := map[string]any{}
		for i, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
			many[name] = string(rune(i + 1))
		}
		raw := body(many)
		first := s.Validate(raw, false)
		if len(first) != len(many) {
			t.Fatalf("violations %v, want one per member", first)
		}
		for range 32 {
			if again := s.Validate(raw, false); !slices.Equal(again, first) {
				t.Fatalf("one body gave violations %v, then %v", first, again)
			}
		}
	})
}

// x-faro-text names the rule of a string node. On any other node it would describe no string, so the owner's
// rule would silently not apply: the load refuses it, naming the file and the node's JSON pointer.
func misplacedTextRule(t *testing.T) {
	good := second(t)[triageSchema]
	for _, tc := range []struct {
		name, pointer string
		node          map[string]any
	}{
		{"on a nullable wrapper", "/properties/extra", map[string]any{
			"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null"}}, "x-faro-text": "line",
		}},
		{"on the null branch", "/properties/extra/anyOf/1", map[string]any{
			"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "null", "x-faro-text": "line"}},
		}},
		{"on an array", "/properties/extra", map[string]any{
			"type": "array", "items": map[string]any{"type": "string"}, "x-faro-text": "key",
		}},
		{"on an object in an array, even the default", "/properties/extra/items", map[string]any{
			"type": "array", "items": map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"what"}, "x-faro-text": "block",
				"properties": map[string]any{"what": map[string]any{"type": "string"}},
			},
		}},
		{"on an integer", "/properties/extra", map[string]any{"type": "integer", "x-faro-text": "block"}},
		{"under a member whose name needs escaping", "/properties/extra/items/properties/a~1b~0c", map[string]any{
			"type": "array", "items": map[string]any{
				"type": "object", "additionalProperties": false, "required": []any{"a/b~c"},
				"properties": map[string]any{"a/b~c": map[string]any{"type": "boolean", "x-faro-text": "line"}},
			},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resultschema.Parse(triageFile, withExtra(t, good, tc.node))
			if err == nil {
				t.Fatalf("Parse accepted x-faro-text %s", tc.name)
			}
			for _, want := range []string{triageFile, "x-faro-text", tc.pointer} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Parse error %q does not name %s", err, want)
				}
			}
		})
	}
}

// The text rule reads the one node a string belongs to. An anyOf leaves that node unique only when the node
// carrying it has no type or rule of its own and every branch names one JSON type no other branch names
// (integer and number count as one, since a whole number fits both) without an anyOf of its own. Any other
// anyOf would let a string the owner ruled `line` be read under some other node, so the load refuses it, naming
// the file, anyOf and the node's JSON pointer. A nullable string, object or array still loads.
func ambiguousAnyOf(t *testing.T) {
	good := second(t)[triageSchema]
	str := func(rule string) map[string]any {
		n := map[string]any{"type": "string"}
		if rule != "" {
			n["x-faro-text"] = rule
		}
		return n
	}
	null := map[string]any{"type": "null"}
	for _, tc := range []struct {
		name, pointer string
		node          map[string]any
	}{
		{"two string branches", "/properties/extra", map[string]any{"anyOf": []any{
			map[string]any{"type": "string", "enum": []any{"a", "b"}}, str("line"), null,
		}}},
		{"two null branches", "/properties/extra", map[string]any{"anyOf": []any{str("line"), null, null}}},
		{"an integer and a number branch", "/properties/extra", map[string]any{"anyOf": []any{
			map[string]any{"type": "integer"}, map[string]any{"type": "number"},
		}}},
		{"an anyOf in a branch", "/properties/extra", map[string]any{"anyOf": []any{
			map[string]any{"anyOf": []any{str("line"), null}}, null,
		}}},
		{"a type beside anyOf", "/properties/extra", map[string]any{
			"type": "string", "x-faro-text": "line", "anyOf": []any{str("")},
		}},
		{"two string branches in items", "/properties/extra/items", map[string]any{
			"type": "array", "items": map[string]any{"anyOf": []any{str("key"), str("line")}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := resultschema.Parse(triageFile, withExtra(t, good, tc.node))
			if err == nil {
				t.Fatalf("Parse accepted %s", tc.name)
			}
			for _, want := range []string{triageFile, "anyOf", tc.pointer} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Parse error %q does not name %s", err, want)
				}
			}
		})
	}
	t.Run("distinct branches load", func(t *testing.T) {
		node := map[string]any{"anyOf": []any{
			str("line"), map[string]any{"type": "array", "items": str("key")}, map[string]any{"type": "integer"}, null,
		}}
		if _, err := resultschema.Parse(triageFile, withExtra(t, good, node)); err != nil {
			t.Fatalf("Parse refused an anyOf of distinct single-typed branches: %v", err)
		}
	})
}

// An anyOf node holds only anyOf, description and title: any keyword beside them (items or properties for its
// branches, a bound or enum) would apply to no branch the text rule reads, so the load refuses it, naming the file,
// anyOf, the keyword and the node's JSON pointer.
func anyOfExtras(t *testing.T) {
	good := second(t)[triageSchema]
	str := map[string]any{"type": "string"}
	null := map[string]any{"type": "null"}
	for _, keyword := range []string{"items", "properties", "enum", "maxLength", "required"} {
		t.Run(keyword, func(t *testing.T) {
			node := map[string]any{"anyOf": []any{str, null}}
			switch keyword {
			case "items":
				node[keyword] = map[string]any{"type": "string", "x-faro-text": "line"}
			case "properties":
				node[keyword] = map[string]any{"what": map[string]any{"type": "string", "x-faro-text": "line"}}
			case "enum":
				node[keyword] = []any{"a"}
			case "maxLength":
				node[keyword] = 3
			case "required":
				node[keyword] = []any{"what"}
			}
			_, err := resultschema.Parse(triageFile, withExtra(t, good, node))
			if err == nil {
				t.Fatalf("Parse accepted %s beside anyOf", keyword)
			}
			for _, want := range []string{triageFile, "anyOf", keyword, "/properties/extra"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Parse error %q does not name %s", err, want)
				}
			}
		})
	}
	t.Run("description and title load", func(t *testing.T) {
		node := map[string]any{"anyOf": []any{str, null}, "description": "An optional note.", "title": "Note"}
		if _, err := resultschema.Parse(triageFile, withExtra(t, good, node)); err != nil {
			t.Fatalf("Parse refused an anyOf with a description and title: %v", err)
		}
	})
}

// withExtra is the triage schema with node as one more required member, extra.
func withExtra(t *testing.T, good []byte, node map[string]any) []byte {
	t.Helper()
	return edited(t, good, func(d map[string]any) {
		object(t, d["properties"])["extra"] = node
		d["required"] = append(d["required"].([]any), "extra")
	})
}

// Research's shipped schema keeps loading and its results keep fitting under the one text rule: block members
// keep tabs and line breaks, line members refuse them, and every string refuses control characters. X-7
func TestResearchResultsStillFit(t *testing.T) {
	s := parseResearch(t)
	body := func(edit func(map[string]any)) []byte {
		b := shipped.ResearchDone[map[string]any](t)
		if edit != nil {
			edit(b)
		}
		raw, err := json.Marshal(b)
		must(t, err)
		return raw
	}
	finding := func(b map[string]any) map[string]any { return object(t, b["findings"].([]any)[0]) }
	for _, tc := range []struct {
		name string
		body []byte
		path string // "" when the body fits
	}{
		{"done", body(nil), ""},
		{"blocked with a question", body(func(b map[string]any) {
			b["status"] = "blocked"
			b["question"] = map[string]any{"text": "Continue?\nOr stop.", "options": []any{
				map[string]any{"id": "go", "label": "Go"}, map[string]any{"id": "stop", "label": "Stop here"},
			}, "default_option": "go"}
		}), ""},
		{"a document with tabs, CRLF and Unicode", body(func(b map[string]any) {
			b["document_md"] = "# Заголовок\r\n\n\tcode ✓\n"
			b["open_questions"] = []any{"Why?\nBecause."}
		}), ""},
		{"newline in the title", body(func(b map[string]any) { b["title"] = "a\nb" }), "/title"},
		{"C1 in a finding", body(func(b map[string]any) { finding(b)["evidence"] = "a\u0085b" }), "/findings/0/evidence"},
		{"NUL in an open question", body(func(b map[string]any) { b["open_questions"] = []any{"a\x00"} }), "/open_questions/0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broken := s.Validate(tc.body, false)
			if tc.path == "" {
				if len(broken) > 0 {
					t.Fatalf("a fitting research result was refused: %v", broken)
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
