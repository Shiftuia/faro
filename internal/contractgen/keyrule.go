package main

import "unicode/utf8"

// Everything from the validKey doc comment to the end of this file is emitted into core/task (keyRuleFunc),
// whose generated file imports only unicode/utf8 for it. Keep validKey the last declaration here.

// validKey enforces common.v1 $defs/key: 1..64 valid UTF-8 runes with no ASCII whitespace
// or control bytes (0x00..0x20, 0x7F). This file is the one shared source for the rule, so
// the generator and core/task validate keys the same way instead of drifting apart.
func validKey(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}
