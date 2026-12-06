package engine

import (
	"strings"
	"unicode"
)

// TextWords splits a text filter into its words: maximal runs of Unicode letters and digits, case-folded.
// It is the one definition of a word, for the filter's own check and for the match (no regex, no LIKE).
func TextWords(text string) []string {
	var words []string
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		words = append(words, strings.ToLower(w))
	}
	return words
}

// containsWords reports whether every wanted word is a word of the title or the brief.
func containsWords(wanted []string, title, brief string) bool {
	have := map[string]bool{}
	for _, w := range TextWords(title) {
		have[w] = true
	}
	for _, w := range TextWords(brief) {
		have[w] = true
	}
	for _, w := range wanted {
		if !have[w] {
			return false
		}
	}
	return true
}
