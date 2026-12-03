package resultschema

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/Shiftuia/faro/contract"
)

// allowedKeywords is the agent keyword profile: every keyword a result schema node (root, a
// property, an items schema, a $defs entry, an anyOf branch) may use. Anything else, including
// pattern, format, oneOf, not, patternProperties and a bare $ref, refuses the load (INV-2: no
// pattern or format, which would need a regex to check at runtime).
var allowedKeywords = map[string]bool{
	"$schema": true, "$id": true, "title": true, "description": true,
	"type": true, "additionalProperties": true, "required": true,
	"properties": true, "$defs": true, "enum": true, "items": true,
	"minItems": true, "maxItems": true, "minLength": true, "maxLength": true,
	"x-faro-text": true, "anyOf": true,
}

var validTextRuleNames = map[string]bool{"line": true, "block": true, "key": true}

// checkKeywordProfile recursively verifies every schema node in doc uses only allowedKeywords,
// that an object-shaped node closes with additionalProperties: false, and that x-faro-text, where
// present, names a known rule and sits on a node whose type is exactly "string" (X-7: on any other
// node it would describe no string, so the rule it names would silently not apply). path is node's
// own JSON pointer from the document root, named in a misplaced x-faro-text's error. A property
// literally named "question" is excluded from the generic walk: checkQuestionShape alone decides
// whether it may carry the envelope's.
func checkKeywordProfile(node map[string]any, path string) error {
	for _, k := range slices.Sorted(maps.Keys(node)) {
		if !allowedKeywords[k] {
			return fmt.Errorf("unknown keyword %q", k)
		}
	}
	if err := checkAnyOfNode(node, path); err != nil {
		return err
	}
	if _, hasAnyOf := node["anyOf"]; !hasAnyOf {
		// The text rule reads a node's one type; a list of types or none at all
		// would leave a string unchecked.
		if t, ok := node["type"].(string); !ok || t == "" {
			return errors.New(`"type" must be exactly one string`)
		}
	}
	if err := checkAdditionalProperties(node); err != nil {
		return err
	}
	if err := checkTextRuleKeyword(node, path); err != nil {
		return err
	}
	if err := checkPropertiesKeyword(node, path); err != nil {
		return err
	}
	if err := checkDefsKeyword(node, path); err != nil {
		return err
	}
	if err := checkItemsKeyword(node, path); err != nil {
		return err
	}
	return checkAnyOfBranches(node, path)
}

// checkAnyOfNode refuses any keyword beside anyOf but description and title: resolveNode picks the
// one branch whose own type matches a value's JSON type, so anything else on the anyOf node
// itself, a type or x-faro-text of its own, a bound or an items/properties meant for its branches,
// would apply to no branch the text rule reads.
func checkAnyOfNode(node map[string]any, path string) error {
	if _, hasAnyOf := node["anyOf"]; !hasAnyOf {
		return nil
	}
	for _, k := range slices.Sorted(maps.Keys(node)) {
		switch k {
		case "anyOf", "description", "title":
		default:
			return fmt.Errorf("anyOf: has its own %s (%s)", k, path)
		}
	}
	return nil
}

func checkAdditionalProperties(node map[string]any) error {
	if !isObjectNode(node) {
		return nil
	}
	b, isBool := node["additionalProperties"].(bool)
	if !isBool || b {
		return errors.New(`unknown keyword "additionalProperties"`)
	}
	return nil
}

func checkTextRuleKeyword(node map[string]any, path string) error {
	v, ok := node["x-faro-text"]
	if !ok {
		return nil
	}
	s, isStr := v.(string)
	if !isStr || !validTextRuleNames[s] {
		return errors.New(`unknown keyword "x-faro-text"`)
	}
	if t, _ := node["type"].(string); t != "string" {
		return fmt.Errorf("x-faro-text: not on a string node (%s)", path)
	}
	return nil
}

func checkPropertiesKeyword(node map[string]any, path string) error {
	raw, ok := node["properties"]
	if !ok {
		return nil
	}
	props, isMap := raw.(map[string]any)
	if !isMap {
		return errors.New(`unknown keyword "properties"`)
	}
	for _, name := range slices.Sorted(maps.Keys(props)) {
		child, isMapChild := props[name].(map[string]any)
		if !isMapChild {
			return fmt.Errorf("unknown keyword %q", name)
		}
		if name == "question" {
			if err := checkQuestionShape(child); err != nil {
				return err
			}
			continue
		}
		if err := checkKeywordProfile(child, path+"/properties/"+escapeJSONPointerSeg(name)); err != nil {
			return err
		}
	}
	return nil
}

func checkDefsKeyword(node map[string]any, path string) error {
	raw, ok := node["$defs"]
	if !ok {
		return nil
	}
	defs, isMap := raw.(map[string]any)
	if !isMap {
		return errors.New(`unknown keyword "$defs"`)
	}
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		child, isMapChild := defs[name].(map[string]any)
		if !isMapChild {
			return fmt.Errorf("unknown keyword %q", name)
		}
		if err := checkKeywordProfile(child, path+"/$defs/"+escapeJSONPointerSeg(name)); err != nil {
			return err
		}
	}
	return nil
}

func checkItemsKeyword(node map[string]any, path string) error {
	raw, ok := node["items"]
	if !ok {
		return nil
	}
	items, isMap := raw.(map[string]any)
	if !isMap {
		return errors.New(`unknown keyword "items"`)
	}
	return checkKeywordProfile(items, path+"/items")
}

func checkAnyOfBranches(node map[string]any, path string) error {
	raw, ok := node["anyOf"]
	if !ok {
		return nil
	}
	list, isList := raw.([]any)
	if !isList {
		return errors.New(`unknown keyword "anyOf"`)
	}
	seen := make(map[string]bool, len(list))
	for i, b := range list {
		branch, isMap := b.(map[string]any)
		if !isMap {
			return errors.New(`unknown keyword "anyOf"`)
		}
		branchPath := path + "/anyOf/" + strconv.Itoa(i)
		if _, nested := branch["anyOf"]; nested {
			return fmt.Errorf("anyOf: a branch has its own anyOf (%s)", branchPath)
		}
		if err := checkKeywordProfile(branch, branchPath); err != nil {
			return err
		}
		branchType, _ := branch["type"].(string)
		norm := branchType
		if norm == "integer" {
			norm = "number"
		}
		if seen[norm] {
			return fmt.Errorf("anyOf: branch type %q repeated (%s)", branchType, path)
		}
		seen[norm] = true
	}
	return nil
}

// isObjectNode reports a schema node whose instance is a JSON object: either stated so, or
// implied by declaring properties.
func isObjectNode(node map[string]any) bool {
	if t, _ := node["type"].(string); t == "object" {
		return true
	}
	return node["properties"] != nil
}

// checkQuestionShape decides whether a property literally named "question" may embed the
// envelope's: exactly {"anyOf": [{"$ref": envelopeQuestionRef}, {"type": "null"}]}, nothing else.
// A keyword this profile never allows at all (oneOf, say) is named as itself; a bare $ref to the
// right target, syntactically sound but unable to be null, is a question-shape defect instead.
func checkQuestionShape(q map[string]any) error {
	for k := range q {
		switch k {
		case "anyOf", "description":
			continue
		case "$ref":
			return errors.New("question: must allow null (wrap $ref in anyOf with a null branch)")
		default:
			return fmt.Errorf("unknown keyword %q", k)
		}
	}
	v, ok := q["anyOf"]
	if !ok {
		return errors.New("question: must allow null (wrap $ref in anyOf with a null branch)")
	}
	return checkQuestionAnyOf(v)
}

func checkQuestionAnyOf(v any) error {
	branches, ok := v.([]any)
	if !ok || len(branches) != 2 {
		return errors.New("question: anyOf must have exactly 2 branches")
	}
	hasRef, hasNull := false, false
	for _, b := range branches {
		bm, ok := b.(map[string]any)
		if !ok || len(bm) != 1 {
			continue
		}
		if ref, ok := bm["$ref"].(string); ok && ref == envelopeQuestionRef {
			hasRef = true
		}
		if t, ok := bm["type"].(string); ok && t == "null" {
			hasNull = true
		}
	}
	if !hasRef || !hasNull {
		return fmt.Errorf("question: anyOf must reference %s and allow null", envelopeQuestionRef)
	}
	return nil
}

// statusRoutingKeys requires the root to name "status" in required, as a string enum of valid
// keys, and returns the enum's values in declared order: the stage's routing keys.
func statusRoutingKeys(doc map[string]any) ([]contract.StageOutcome, error) {
	req, _ := doc["required"].([]any)
	required := false
	for _, r := range req {
		if s, ok := r.(string); ok && s == "status" {
			required = true
		}
	}
	if !required {
		return nil, errors.New("status: must be required")
	}
	props, _ := doc["properties"].(map[string]any)
	statusNode, ok := props["status"].(map[string]any)
	if !ok {
		return nil, errors.New("status: missing properties.status")
	}
	if t, _ := statusNode["type"].(string); t != "string" {
		return nil, errors.New("status: must be type string")
	}
	rawEnum, ok := statusNode["enum"].([]any)
	if !ok || len(rawEnum) == 0 {
		return nil, errors.New("status: must declare a non-empty enum")
	}
	keys := make([]contract.StageOutcome, 0, len(rawEnum))
	for _, v := range rawEnum {
		s, ok := v.(string)
		if !ok || !validKey(s) {
			return nil, fmt.Errorf("status: enum value %v is not a valid key", v)
		}
		keys = append(keys, contract.StageOutcome(s))
	}
	return keys, nil
}
