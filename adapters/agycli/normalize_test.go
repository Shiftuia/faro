package agycli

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
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "agy", name+".stdout.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// readingUsage is the usage the runner records for a stream: its own reading of the same lines.
func readingUsage(raw []byte) contract.Usage {
	r := &reading{}
	for line := range bytes.SplitSeq(raw, []byte("\n")) {
		r.line(line)
	}
	return r.accounting()
}

func TestNormalizerConforms(t *testing.T) {
	var captures []normalizertest.Capture
	for _, c := range []struct {
		name    string
		skipped int
	}{
		{"structured-ok", 0}, {"plain-ok", 0}, {"print-stream-ok", 0}, {"malformed-midstream", 1}, {"truncated", 0},
	} {
		raw := capture(t, c.name)
		usage := readingUsage(raw)
		captures = append(captures, normalizertest.Capture{Name: c.name, Stdout: raw, SkippedLines: c.skipped, Usage: &usage})
	}
	normalizertest.Suite(t, Normalizer{}, contract.CLIAgy, captures)
}

// TestStreamedTextFillsATurnWithoutResponse: a stream cut before its result keeps the text it
// streamed as a last turn that states no usage.
func TestStreamedTextFillsATurnWithoutResponse(t *testing.T) {
	stream := Normalizer{}.Normalize(capture(t, "truncated"))
	if len(stream.Turns) != 1 || stream.Turns[0].Usage != nil || len(stream.Turns[0].Messages) != 1 {
		t.Fatalf("turns %+v, want one turn with the streamed text and no usage", stream.Turns)
	}
	if text := stream.Turns[0].Messages[0].Parts[0].Text; text == nil || *text != "Working on it.\n" {
		t.Errorf("text %v, want the streamed one", text)
	}
}
