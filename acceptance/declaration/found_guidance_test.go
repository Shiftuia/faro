package declaration_test

import (
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/Shiftuia/faro/contract"
)

// wordsOf splits lowercase text into alphanumeric word tokens without regular expressions (INV-2).
func wordsOf(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// hasAnyWord reports whether lowercase text s contains at least one of want as a whole word.
func hasAnyWord(s string, want ...string) bool {
	for _, w := range wordsOf(s) {
		if slices.Contains(want, w) {
			return true
		}
	}
	return false
}

// checkFoundGuidance pins AC-1 for one stage whose result schema carries found: only findings with a consequence
// belong in found, each item states its consequence first and is still true on the checked commit, shared causes
// collapse to one item naming every place, and nits without consequence go to the summary instead of found.
func checkFoundGuidance(t *testing.T, stageID contract.Key, guidance string) {
	t.Helper()
	normalized := strings.ReplaceAll(strings.ToLower(guidance), "e.g. ", "e.g., ")
	sents := guidanceSentences(normalized)
	var clauses []string
	for _, sent := range sents {
		for clause := range strings.SplitSeq(sent, "; ") {
			if c := strings.TrimSpace(clause); c != "" {
				clauses = append(clauses, c)
			}
		}
	}

	rules := []struct {
		want  string
		in    []string
		match func(string) bool
	}{
		{"restrict found to items with a consequence", sents, func(s string) bool {
			return hasAnyWord(s, "found") && hasAnyWord(s, "consequence", "consequences")
		}},
		{"state each found item's consequence first", sents, func(s string) bool {
			return hasAnyWord(s, "consequence", "consequences") && hasAnyWord(s, "first")
		}},
		{"require each found item to still be true on the checked commit", clauses, func(s string) bool {
			return hasAnyWord(s, "still") &&
				hasAnyWord(s, "true", "hold", "holds", "valid", "applies", "present", "exists") &&
				hasAnyWord(s, "commit", "checked", "tree")
		}},
		{"collapse shared causes to one item per cause", sents, func(s string) bool {
			return hasAnyWord(s, "cause", "causes") && hasAnyWord(s, "one") && hasAnyWord(s, "item", "items")
		}},
		{"name every place for a shared-cause item", sents, func(s string) bool {
			return hasAnyWord(s, "every", "all") &&
				hasAnyWord(s, "place", "places", "location", "locations", "site", "sites", "occurrence", "occurrences") &&
				hasAnyWord(s, "cause", "causes", "item", "items", "found", "finding", "findings")
		}},
		{"send nits without consequence to the summary", sents, func(s string) bool {
			return hasAnyWord(s, "nit", "nits") && hasAnyWord(s, "summary")
		}},
		{"exclude nits from found", sents, func(s string) bool {
			return hasAnyWord(s, "nit", "nits") && hasAnyWord(s, "found") && hasExclusion(s)
		}},
	}

	var missing []string
	for _, r := range rules {
		if !slices.ContainsFunc(r.in, r.match) {
			missing = append(missing, r.want)
		}
	}
	if len(missing) > 0 {
		t.Errorf("stage %s guidance lacks found rules (%s): %q", stageID, strings.Join(missing, "; "), guidance)
	}
}

// AC-1, AC-2: every dev.repo stage that asks for found pins the consequence-first, one-item-per-cause naming every
// place, and nits-to-summary rules, and bumps dev.repo past v17 (which stays frozen in testdata/released.json).
func TestShippedDevRepoFoundGuidancePinsConsequenceCauseAndNits(t *testing.T) {
	dev := shippedDevRepo(t)
	if dev.Ref.Version < 18 {
		t.Errorf("dev.repo version = %d, want at least 18 (v17 stays frozen)", dev.Ref.Version)
	}
	var foundStages []contract.Key
	for _, s := range dev.Decl.Stages {
		if s.Agent == nil {
			continue
		}
		res, ok := dev.Graph.Result(s.ID)
		if !ok || !slices.Contains(res.Members, "found") {
			continue
		}
		foundStages = append(foundStages, s.ID)
		checkFoundGuidance(t, s.ID, s.Agent.Guidance)
	}
	for _, id := range []contract.Key{"design", "write_tests", "implement", "review"} {
		if !slices.Contains(foundStages, id) {
			t.Fatalf("shipped dev.repo lacks expected found-bearing stage %s (saw %v)", id, foundStages)
		}
	}
}
