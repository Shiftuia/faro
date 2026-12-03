package resultschema

import (
	"errors"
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

// walkTextRule applies the agent text rule to every string the schema node describes, recursing
// through properties, items and anyOf branches (a nullable field's own shape, outside the
// envelope's "question" carve-out); a property named "question" routes to walkQuestionText, the
// envelope's own fixed shape.
func walkTextRule(schema map[string]any, body any, path string, out *[]contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) {
	if schema == nil {
		return
	}
	if branches, ok := schema["anyOf"].([]any); ok {
		for _, b := range branches {
			if branch, ok := b.(map[string]any); ok {
				walkTextRule(branch, body, path, out)
			}
		}
		return
	}
	if t, _ := schema["type"].(string); t == "string" {
		if str, ok := body.(string); ok && !validAgentText(str, textRuleOf(schema)) {
			*out = append(*out, violation(path, "x-faro-text"))
		}
		return
	}
	if items, ok := schema["items"].(map[string]any); ok {
		arr, _ := body.([]any)
		for i, elem := range arr {
			walkTextRule(items, elem, path+"/"+strconv.Itoa(i), out)
		}
		return
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		obj, _ := body.(map[string]any)
		for name, rawChild := range props {
			child, ok := rawChild.(map[string]any)
			if !ok {
				continue
			}
			val, present := obj[name]
			if !present {
				continue
			}
			childPath := path + "/" + name
			if name == "question" {
				if val != nil {
					walkQuestionText(val, childPath, out)
				}
				continue
			}
			walkTextRule(child, val, childPath, out)
		}
	}
}

// walkQuestionText applies the envelope question's own fixed text rules: text is block, option id
// is key, option label is line, default_option is line.
func walkQuestionText(val any, path string, out *[]contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) {
	q, ok := val.(map[string]any)
	if !ok {
		return
	}
	if text, ok := q["text"].(string); ok && !validAgentText(text, "block") {
		*out = append(*out, violation(path+"/text", "x-faro-text"))
	}
	if opts, ok := q["options"].([]any); ok {
		for i, o := range opts {
			om, ok := o.(map[string]any)
			if !ok {
				continue
			}
			optPath := path + "/options/" + strconv.Itoa(i)
			if id, ok := om["id"].(string); ok && !validAgentText(id, "key") {
				*out = append(*out, violation(optPath+"/id", "x-faro-text"))
			}
			if label, ok := om["label"].(string); ok && !validAgentText(label, "line") {
				*out = append(*out, violation(optPath+"/label", "x-faro-text"))
			}
		}
	}
	if def, ok := q["default_option"].(string); ok && !validAgentText(def, "line") {
		*out = append(*out, violation(path+"/default_option", "x-faro-text"))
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
		seg = strings.ReplaceAll(seg, "~", "~0")
		seg = strings.ReplaceAll(seg, "/", "~1")
		b.WriteString(seg)
	}
	return b.String()
}

func validationErrorKeyword(ve *jsonschema.ValidationError) string {
	if ve != nil && ve.ErrorKind != nil {
		if kp := ve.ErrorKind.KeywordPath(); len(kp) > 0 {
			return strings.Join(kp, "/")
		}
	}
	return "schema"
}
