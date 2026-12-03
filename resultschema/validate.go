package resultschema

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Validate checks body against the schema, the agent text rule and, where the schema carries the
// envelope's question, its own semantic rules (option ids unique, default_option one of them or
// the fixed stopping cancel default when decisionAutoDefault), returning nil when body fits and
// otherwise the violations, as JSON-pointer paths with the keyword each breaks.
func (s *Schema) Validate(body []byte, decisionAutoDefault bool) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	obj, errs := s.decodeBody(body)
	if errs != nil {
		return errs
	}

	var out []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem
	if err := s.compiled.sch.Validate(obj); err != nil {
		out = append(out, validationViolations(err)...)
	}
	walkTextRule(s.doc, obj, "", &out)
	if s.hasQuestion {
		if q, ok := obj["question"].(map[string]any); ok {
			out = append(out, questionSemanticViolations(q, decisionAutoDefault)...)
		}
	}
	return out
}

// decodeBody strictly decodes body, reporting a single violation when it cannot even be read as
// a JSON object.
func (s *Schema) decodeBody(body []byte) (map[string]any, []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) {
	if !utf8.Valid(body) {
		return nil, []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: "utf8"}}
	}
	v, err := parseStrictJSON(body)
	if err != nil {
		return nil, []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: "format"}}
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: "type"}}
	}
	return obj, nil
}

// questionSemanticViolations checks the envelope's own semantic rules a schema keyword cannot
// state: an agent option id is never a reserved fixed gate option id, option ids are unique, and
// default_option is one of options[].id or, when decisionAutoDefault, the fixed stopping cancel
// default.
func questionSemanticViolations(q map[string]any, decisionAutoDefault bool) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	var out []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem
	spec, _ := contract.GateKindTable(contract.GateKindDecision)
	reserved := make(map[string]bool, len(spec.FixedOptions))
	for _, fo := range spec.FixedOptions {
		reserved[string(fo.ID)] = true
	}
	optsRaw, _ := q["options"].([]any)
	seen := make(map[string]bool, len(optsRaw))
	for i, o := range optsRaw {
		om, ok := o.(map[string]any)
		if !ok {
			continue
		}
		id, _ := om["id"].(string)
		idPath := "/question/options/" + strconv.Itoa(i) + "/id"
		if reserved[id] {
			out = append(out, violation(idPath, "reserved"))
		}
		if seen[id] {
			out = append(out, violation(idPath, "uniqueItems"))
		}
		seen[id] = true
	}
	def, _ := q["default_option"].(string)
	if !seen[def] && (!decisionAutoDefault || !reserved[def]) {
		out = append(out, violation("/question/default_option", "enum"))
	}
	return out
}

// walkTextRule applies the agent text rule (X-7) to every string the decoded body holds, object
// member names included, with "block" as the baseline whatever the schema says: a string no
// schema node describes, such as an element of an array without items, still gets checked. A
// string node's x-faro-text only tightens it for the strings that node describes: schema is the
// result schema node body corresponds to (nil once the schema stops describing the shape), and
// resolveNode narrows it to the anyOf branch body's own JSON type matches before each recursion. A
// member named "question" is walked like any other member: Parse already resolved a declared
// question's $ref to the envelope's own object shape (resolveQuestionRefs), so its x-faro-text
// annotations apply through the same recursion; undeclared, it gets the open-string baseline like
// any value no schema node describes. Object members are visited in sorted order so one body
// yields its violations in one order on every run.
func walkTextRule(schema map[string]any, body any, path string, out *[]contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) {
	node := resolveNode(schema, body)
	switch v := body.(type) {
	case nil:
		return
	case string:
		rule := "block"
		if t, _ := node["type"].(string); t == "string" {
			rule = textRuleOf(node)
		}
		if !validAgentText(v, rule) {
			*out = append(*out, violation(path, "x-faro-text"))
		}
	case []any:
		items, _ := node["items"].(map[string]any)
		for i, elem := range v {
			walkTextRule(items, elem, path+"/"+strconv.Itoa(i), out)
		}
	case map[string]any:
		props, _ := node["properties"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(v)) {
			val := v[name]
			childPath := path + "/" + escapeJSONPointerSeg(name)
			if !validAgentText(name, "block") {
				*out = append(*out, violation(childPath, "x-faro-text"))
			}
			child, _ := props[name].(map[string]any)
			walkTextRule(child, val, childPath, out)
		}
	}
}

// resolveNode is the result schema node that describes body: schema itself when it does not name
// anyOf, the branch whose own "type" matches body's JSON type when it does (a nullable field's own
// shape), or nil once no branch matches or schema is nil (the body holds a string no schema node
// describes). checkKeywordProfile's load-time anyOf rule (profile.go) is why a type match finds
// this one node: an anyOf node carries no type or x-faro-text of its own, and its branches each
// name one JSON type no other branch names, so at most one branch's type can ever equal body's.
func resolveNode(schema map[string]any, body any) map[string]any {
	if schema == nil {
		return nil
	}
	branches, ok := schema["anyOf"].([]any)
	if !ok {
		return schema
	}
	kind := jsonKind(body)
	for _, b := range branches {
		if branch, ok := b.(map[string]any); ok {
			if t, _ := branch["type"].(string); t == kind {
				return branch
			}
		}
	}
	return nil
}

// jsonKind is the JSON Schema type name of a value decodeBody produced: "null", "string",
// "boolean", "number", "object" or "array".
func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return ""
	}
}

func violation(path, keyword string) contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	return contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Path: path, Keyword: keyword}
}

// validationViolations converts a jsonschema.Validate error into one violation per leaf cause.
func validationViolations(err error) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: "schema"}}
	}
	var out []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem
	var walk func(n *jsonschema.ValidationError)
	walk = func(n *jsonschema.ValidationError) {
		if n == nil {
			return
		}
		if len(n.Causes) == 0 {
			out = append(out, violation(formatInstanceLocation(n.InstanceLocation), validationErrorKeyword(n)))
			return
		}
		for _, c := range n.Causes {
			walk(c)
		}
	}
	walk(ve)
	if len(out) == 0 {
		out = append(out, violation(formatInstanceLocation(ve.InstanceLocation), validationErrorKeyword(ve)))
	}
	return out
}

func formatInstanceLocation(loc []string) string {
	if len(loc) == 0 {
		return "/"
	}
	var b strings.Builder
	for _, seg := range loc {
		b.WriteByte('/')
		b.WriteString(escapeJSONPointerSeg(seg))
	}
	return b.String()
}

// escapeJSONPointerSeg escapes one JSON Pointer (RFC 6901) reference token.
func escapeJSONPointerSeg(seg string) string {
	seg = strings.ReplaceAll(seg, "~", "~0")
	seg = strings.ReplaceAll(seg, "/", "~1")
	return seg
}

func validationErrorKeyword(ve *jsonschema.ValidationError) string {
	if ve != nil && ve.ErrorKind != nil {
		if kp := ve.ErrorKind.KeywordPath(); len(kp) > 0 {
			return strings.Join(kp, "/")
		}
	}
	return "schema"
}
