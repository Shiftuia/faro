package resultschema

import (
	"encoding/json"
	"errors"
)

// wireAllowedKeywords is what an agent-facing wire copy may carry: inside the agent-CLI-and-OpenAI
// structured-output subset (moved unchanged from internal/contractgen, which generated this for
// one work type's schema alone before C3).
var wireAllowedKeywords = map[string]bool{
	"type": true, "properties": true, "required": true, "additionalProperties": true,
	"items": true, "minItems": true, "enum": true, "anyOf": true, "$defs": true,
	"$ref": true, "format": true, "description": true,
}

// stripWireSchema keeps only wireAllowedKeywords, recursing into properties and $defs as maps of
// named children (mapLevel) and into items, additionalProperties and anyOf branches as schema
// nodes.
func stripWireSchema(node any, mapLevel bool) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		if mapLevel {
			for k, val := range v {
				out[k] = stripWireSchema(val, false)
			}
			return out
		}
		for k, val := range v {
			if !wireAllowedKeywords[k] {
				continue
			}
			switch k {
			case "properties", "$defs":
				out[k] = stripWireSchema(val, true)
			case "items", "additionalProperties":
				out[k] = stripWireSchema(val, false)
			case "anyOf":
				if list, ok := val.([]any); ok {
					cp := make([]any, len(list))
					for i, item := range list {
						cp[i] = stripWireSchema(item, false)
					}
					out[k] = cp
				}
			default:
				out[k] = val
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = stripWireSchema(item, false)
		}
		return out
	default:
		return node
	}
}

// deriveWire strips doc to the agent-facing subset and, when it embeds the envelope's question,
// inlines the question definition under local $defs and rewrites the $ref to point there, so the
// CLI gets one self-contained document.
func deriveWire(doc map[string]any) ([]byte, error) {
	stripped := stripWireSchema(doc, false).(map[string]any)
	if refersTo(stripped, envelopeQuestionRef) {
		envelope, err := envelopeDoc()
		if err != nil {
			return nil, err
		}
		envelopeDefs, _ := envelope["$defs"].(map[string]any)
		questionDef, ok := envelopeDefs["question"].(map[string]any)
		if !ok {
			return nil, errors.New(envelopeFile + ": missing $defs/question")
		}
		defs, _ := stripped["$defs"].(map[string]any)
		if defs == nil {
			defs = map[string]any{}
		}
		defs["question"] = stripWireSchema(questionDef, false)
		stripped["$defs"] = defs
		rewriteRef(stripped, envelopeQuestionRef, "#/$defs/question")
	}
	return json.Marshal(stripped)
}

func refersTo(node any, ref string) bool {
	switch v := node.(type) {
	case map[string]any:
		if r, ok := v["$ref"].(string); ok && r == ref {
			return true
		}
		for _, val := range v {
			if refersTo(val, ref) {
				return true
			}
		}
	case []any:
		for _, val := range v {
			if refersTo(val, ref) {
				return true
			}
		}
	}
	return false
}
