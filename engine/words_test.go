package engine

import (
	"slices"
	"testing"
)

func TestTextWordsAreCaseFoldedRunsOfLettersAndDigits(t *testing.T) {
	got := TextWords("  Self-host NTFY.sh, b3 Ünï ")
	want := []string{"self", "host", "ntfy", "sh", "b3", "ünï"}
	if !slices.Equal(got, want) {
		t.Fatalf("TextWords = %q, want %q", got, want)
	}
	if words := TextWords(" ... "); len(words) != 0 {
		t.Fatalf("a text of punctuation has words %q", words)
	}
	if !containsWords([]string{"lease", "b3"}, "Lease reclaim", "design B3") || containsWords([]string{"recla"}, "reclaim", "") {
		t.Fatal("a word matches whole and in either member only")
	}
}
