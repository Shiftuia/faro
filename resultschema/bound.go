package resultschema

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Bound is the integer the schema sets for keyword (maxLength, minLength, maxItems, minItems) at the
// instance path, a JSON Pointer with "/" or "" for the whole result. It walks the document the validator
// walks, so a client's output schema and the envelope question are covered. ok is false when no node at
// the path sets the keyword (a rule the schema does not enforce).
func (s *Schema) Bound(path, keyword string) (int, bool) {
	var segments []string
	if path != "" && path != "/" {
		segments = strings.Split(path[1:], "/")
		for i, p := range segments {
			segments[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
		}
	}
	return boundAt(s.doc, segments, keyword)
}

// boundAt follows segments down node, through anyOf, oneOf and allOf branches, and reads keyword at the
// node it ends on.
func boundAt(node any, segments []string, keyword string) (int, bool) {
	m, ok := node.(map[string]any)
	if !ok {
		return 0, false
	}
	if len(segments) == 0 {
		if n, ok := m[keyword].(json.Number); ok {
			if v, err := n.Int64(); err == nil {
				return int(v), true
			}
		}
	}
	for _, combiner := range []string{"anyOf", "oneOf", "allOf"} {
		branches, _ := m[combiner].([]any)
		for _, b := range branches {
			if v, ok := boundAt(b, segments, keyword); ok {
				return v, true
			}
		}
	}
	if len(segments) == 0 {
		return 0, false
	}
	if props, ok := m["properties"].(map[string]any); ok {
		if child, ok := props[segments[0]]; ok {
			if v, ok := boundAt(child, segments[1:], keyword); ok {
				return v, true
			}
		}
	}
	if _, err := strconv.Atoi(segments[0]); err == nil {
		return boundAt(m["items"], segments[1:], keyword)
	}
	return 0, false
}
