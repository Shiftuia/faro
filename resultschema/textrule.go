package resultschema

import "unicode/utf8"

// validAgentText is the agent-text rule (X-7) of one string: valid UTF-8 without NUL, C0, DEL or
// C1, checked rune by rune, never by regex (INV-2). rule is x-faro-text's value: "key" additionally
// forbids ASCII whitespace and intrinsically bounds length to 1..64 runes, matching common.v1's
// key rule; "line" forbids tab, newline and carriage return; "block" (the schema's default when it
// states no rule) allows them. Neither "line" nor "block" bounds length: a schema wanting one
// states minLength/maxLength itself.
func validAgentText(s, rule string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	switch rule {
	case "key":
		n := utf8.RuneCountInString(s)
		if n < 1 || n > 64 {
			return false
		}
		for _, r := range s {
			if r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				return false
			}
		}
		return true
	case "line":
		for _, r := range s {
			if r == 0x7f || (r >= 0x80 && r <= 0x9f) || r < 0x20 {
				return false
			}
		}
		return true
	default: // "block"
		for _, r := range s {
			if r == 0x7f || (r >= 0x80 && r <= 0x9f) {
				return false
			}
			if r < 0x20 && r != '\t' && r != '\n' && r != '\r' {
				return false
			}
		}
		return true
	}
}

// textRuleOf is the x-faro-text rule a schema node names, "block" (the default) when it names
// none.
func textRuleOf(node map[string]any) string {
	if v, ok := node["x-faro-text"].(string); ok {
		return v
	}
	return "block"
}
