package transcripts_test

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/transcripts"
)

type stubNormalizer struct {
	version string
	stream  contract.TranscriptStream
}

func (s stubNormalizer) Version() string { return s.version }

func (s stubNormalizer) Normalize([]byte) contract.TranscriptStream { return s.stream }

// TestNormalizerPortShape (AC-2): transcripts.Normalizer exposes Version() and
// Normalize([]byte) contract.TranscriptStream as the single port behind every
// CLI normalizer adapter.
func TestNormalizerPortShape(t *testing.T) {
	msg := "hello"
	var n transcripts.Normalizer = stubNormalizer{
		version: "stub/1",
		stream: contract.TranscriptStream{
			SkippedLines: 0,
			Turns: []contract.TranscriptTurn{{
				Messages: []contract.TranscriptMessage{{
					Role:  contract.TranscriptRoleAssistant,
					Parts: []contract.TranscriptPart{{Text: &msg}},
				}},
			}},
		},
	}
	if got := n.Version(); got != "stub/1" {
		t.Fatalf("Version() = %q, want stub/1", got)
	}
	stream := n.Normalize([]byte("ignored"))
	if stream.SkippedLines != 0 || len(stream.Turns) != 1 || len(stream.Turns[0].Messages) != 1 {
		t.Fatalf("unexpected stream %+v", stream)
	}
}
