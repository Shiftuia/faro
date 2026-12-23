package declaration_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// guidanceSentences splits stage guidance into lowercase sentences without breaking dotted identifiers such as
// dev.repo or result.implement.v6.
func guidanceSentences(text string) []string {
	var out []string
	for line := range strings.SplitSeq(strings.ToLower(text), "\n") {
		for part := range strings.SplitSeq(line, ". ") {
			if s := strings.TrimSpace(strings.TrimSuffix(part, ".")); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// hasExclusion reports whether a lowercase sentence negates or excludes something.
func hasExclusion(s string) bool {
	for _, word := range []string{"never", "not ", "exclud", "except", "don't", "do not", "no size", "no doc-size", "no budget"} {
		if strings.Contains(s, word) {
			return true
		}
	}
	return false
}

// AC-1: doc-size budget warnings are soft signals back to the same task, never debt items in found and never review
// blockers. dev.repo v17+ directs implement to compact the touched section once and report before/after bytes, excludes
// size/budget warnings from found in every agent stage, and tells review never to block on size; v16 stays frozen.
func TestShippedDevRepoGuidanceSendsDocSizeToCompactionNeverFound(t *testing.T) {
	dev := shippedDevRepo(t)
	if dev.Ref.Version < 17 {
		t.Errorf("dev.repo version = %d, want at least 17 (v16 stays frozen)", dev.Ref.Version)
	}
	seen := map[contract.Key]string{}
	for _, s := range dev.Decl.Stages {
		if s.Agent == nil {
			continue
		}
		seen[s.ID] = s.Agent.Guidance
		sents := guidanceSentences(s.Agent.Guidance)
		excludesSizeFromFound := slices.ContainsFunc(sents, func(sent string) bool {
			return strings.Contains(sent, "found") && strings.Contains(sent, "size") && hasExclusion(sent)
		})
		if !excludesSizeFromFound {
			t.Errorf("stage %s guidance does not exclude doc-size/budget warnings from found: %q", s.ID, s.Agent.Guidance)
		}
	}
	for _, id := range []contract.Key{"design", "write_tests", "implement", "review"} {
		if _, ok := seen[id]; !ok {
			t.Fatalf("shipped dev.repo lacks expected agent stage %s", id)
		}
	}
	implLow := strings.ToLower(seen["implement"])
	for _, want := range []string{"size", "budget", "compact", "bytes"} {
		if !strings.Contains(implLow, want) {
			t.Errorf("implement guidance lacks %q (must direct doc-size budget warnings to in-task compaction with before/after bytes): %q",
				want, seen["implement"])
		}
	}
	reviewNoBlockOnSize := slices.ContainsFunc(guidanceSentences(seen["review"]), func(sent string) bool {
		return strings.Contains(sent, "block") && strings.Contains(sent, "size") && hasExclusion(sent)
	})
	if !reviewNoBlockOnSize {
		t.Errorf("review guidance does not state never to block on size: %q", seen["review"])
	}
}
