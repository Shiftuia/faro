package claudecli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/transcripts/normalizertest"
)

// capture reads a recorded stream, taken from a host run with
// `faro transcript show <stage-run> --native --inv N` and trimmed by hand.
func capture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "claude", name+".stdout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// messageUsage is what the Reading records for the messages of a stream: the sum a Reading falls
// back to when its result states none, and the one the turns' usage must add up to.
func messageUsage(raw []byte) contract.Usage {
	r := newReading("00000000-0000-4000-8000-0000000000a1")
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		r.line(line)
	}
	var sum tokens
	for _, used := range r.usage {
		sum = sum.plus(used)
	}
	return sum.usage(true)
}

func TestNormalizerConforms(t *testing.T) {
	var captures []normalizertest.Capture
	for _, c := range []struct {
		name    string
		skipped int
		paired  bool
	}{
		{"tool-use-ok", 0, true}, {"malformed-midstream", 1, true}, {"structured-ok", 0, false}, {"resume-ok", 0, false},
	} {
		raw := capture(t, c.name)
		usage := messageUsage(raw)
		captures = append(captures, normalizertest.Capture{Name: c.name, Stdout: raw, SkippedLines: c.skipped, Paired: c.paired, Usage: &usage})
	}
	normalizertest.Suite(t, Normalizer{}, contract.CLISubscription, captures)
}

// TestRepeatedMessageIDMergesIntoOneTurn: the events of one assistant message id are one turn,
// and the tool result that follows joins it.
func TestRepeatedMessageIDMergesIntoOneTurn(t *testing.T) {
	stream := Normalizer{}.Normalize(capture(t, "malformed-midstream"))
	if len(stream.Turns) != 1 {
		t.Fatalf("%d turns, want the one message id's", len(stream.Turns))
	}
	messages := stream.Turns[0].Messages
	if len(messages) != 2 || messages[0].Role != contract.TranscriptRoleAssistant || messages[1].Role != contract.TranscriptRoleTool {
		t.Fatalf("messages %+v, want the assistant's then the tool result", messages)
	}
	if call := messages[0].Parts[0].ToolCall; call == nil || len(messages[0].Parts) != 1 || call.InputJSON != `{"answer":"ok","n":2}` {
		t.Errorf("assistant parts %+v, want one StructuredOutput call with canonical input", messages[0].Parts)
	}
}
