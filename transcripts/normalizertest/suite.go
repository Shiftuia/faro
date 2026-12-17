package normalizertest

import (
	"bytes"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/transcripts"
)

// Capture is one real stream a normalizer is held to, recorded from a host run by
// `faro transcript show <stage-run> --native --inv N` and trimmed by hand.
type Capture struct {
	Name   string
	Stdout []byte
	// SkippedLines is how many lines of the capture the normalizer cannot read.
	SkippedLines int
	// Usage is what the CLI's runner records for the capture, its own reading of the same stream:
	// the usage of the normalized turns must add up to it. Nil leaves the sum unchecked.
	Usage *contract.Usage
	// Paired states that the capture pairs its tool results with calls, so every result must name
	// an earlier call.
	Paired bool
}

const (
	suiteRun = contract.UUID("0193a1b2-0000-7000-8000-0000000000aa")
	garbage  = "\x00\xff not json {\n{\"unterminated\":\n"
)

// Suite holds n to the Normalizer port: its output is a strict faro.transcript.v1 document, the
// same bytes give the same canonical bytes, a line it cannot read is counted and never a panic, and
// each capture gives what it states.
func Suite(t *testing.T, n transcripts.Normalizer, cli contract.CLI, captures []Capture) {
	t.Helper()
	if v := n.Version(); v == "" || len(v) > 64 {
		t.Errorf("Version() = %q, want 1 to 64 bytes", v)
	}
	if len(captures) == 0 {
		t.Fatal("no capture")
	}
	for _, c := range captures {
		t.Run(c.Name, func(t *testing.T) {
			stream := n.Normalize(c.Stdout)
			doc := check(t, n, cli, stream)
			if again := check(t, n, cli, n.Normalize(c.Stdout)); !bytes.Equal(doc, again) {
				t.Error("the same bytes gave different canonical bytes")
			}
			if stream.SkippedLines != c.SkippedLines {
				t.Errorf("skipped_lines = %d, want %d", stream.SkippedLines, c.SkippedLines)
			}
			if c.Paired {
				checkPairs(t, stream)
			}
			if c.Usage != nil {
				checkUsage(t, stream, *c.Usage)
			}
		})
	}
	t.Run("unreadable lines are counted", func(t *testing.T) {
		for _, c := range captures {
			base := n.Normalize(c.Stdout)
			stream := n.Normalize(append([]byte(garbage), c.Stdout...))
			check(t, n, cli, stream)
			if stream.SkippedLines <= base.SkippedLines {
				t.Errorf("%s: garbage lines left skipped_lines at %d (was %d)", c.Name, stream.SkippedLines, base.SkippedLines)
			}
		}
		check(t, n, cli, n.Normalize(nil))
	})
}

// check wraps stream in a document and decodes it against the contract, strictly.
func check(t *testing.T, n transcripts.Normalizer, cli contract.CLI, stream contract.TranscriptStream) []byte {
	t.Helper()
	sha := contract.SHA256("0000000000000000000000000000000000000000000000000000000000000000")
	doc, err := transcripts.Document(suiteRun, cli, n.Version(), []contract.TranscriptInvocation{{
		N: 1, Kind: contract.InvocationKindInitial, Stdout: contract.TranscriptStdout{SHA256: sha}, Stream: stream,
	}})
	if err != nil {
		t.Fatalf("document: %v", err)
	}
	if _, err := decode.Decode("faro/transcript.v1", doc); err != nil {
		t.Fatalf("output fails faro/transcript.v1: %v\n%s", err, doc)
	}
	return doc
}

func checkPairs(t *testing.T, stream contract.TranscriptStream) {
	t.Helper()
	calls := map[string]bool{}
	for _, turn := range stream.Turns {
		for _, msg := range turn.Messages {
			for _, part := range msg.Parts {
				if part.ToolCall != nil {
					calls[part.ToolCall.ID] = true
				}
				if part.ToolResult != nil && !calls[part.ToolResult.CallID] {
					t.Errorf("tool result %q names no earlier call", part.ToolResult.CallID)
				}
			}
		}
	}
}

// checkUsage compares the sum of the turns' usage with want, the runner's own reading.
func checkUsage(t *testing.T, stream contract.TranscriptStream, want contract.Usage) {
	t.Helper()
	var sum contract.Usage
	var reasoning *int
	for _, turn := range stream.Turns {
		if turn.Usage == nil {
			continue
		}
		sum.InputTokens += turn.Usage.InputTokens
		sum.OutputTokens += turn.Usage.OutputTokens
		sum.CacheReadTokens += turn.Usage.CacheReadTokens
		sum.CacheWriteTokens += turn.Usage.CacheWriteTokens
		if turn.Usage.ReasoningTokens != nil {
			r := *turn.Usage.ReasoningTokens
			if reasoning != nil {
				r += *reasoning
			}
			reasoning = &r
		}
	}
	got := [5]int{sum.InputTokens, sum.OutputTokens, sum.CacheReadTokens, sum.CacheWriteTokens, intOr(reasoning)}
	wantN := [5]int{want.InputTokens, want.OutputTokens, want.CacheReadTokens, want.CacheWriteTokens, intOr(want.ReasoningTokens)}
	if got != wantN {
		t.Errorf("turn usage sums to (in, out, cache read, cache write, reasoning) %v, the runner's reading records %v", got, wantN)
	}
}

func intOr(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}
