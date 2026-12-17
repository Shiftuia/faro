package codexcli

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
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "codex", name+".stdout.jsonl"))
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
		paired  bool
	}{
		{"structured-ok", 0, true}, {"plain-message-ok", 0, true}, {"malformed-midstream", 1, true}, {"truncated", 0, true},
	} {
		raw := capture(t, c.name)
		usage := readingUsage(raw)
		captures = append(captures, normalizertest.Capture{Name: c.name, Stdout: raw, SkippedLines: c.skipped, Paired: c.paired, Usage: &usage})
	}
	normalizertest.Suite(t, Normalizer{}, contract.CLICodex, captures)
}

// TestCommandIsACallWithItsResult: a completed command is one call and the result that names it.
func TestCommandIsACallWithItsResult(t *testing.T) {
	stream := Normalizer{}.Normalize(capture(t, "structured-ok"))
	if len(stream.Turns) != 1 || len(stream.Turns[0].Messages) != 3 {
		t.Fatalf("turns %+v, want one turn of a call, its result and the agent message", stream.Turns)
	}
	call, result := stream.Turns[0].Messages[0].Parts[0].ToolCall, stream.Turns[0].Messages[1].Parts[0].ToolResult
	if call == nil || call.InputJSON != `{"command":"bash -lc ls"}` || result == nil || result.CallID != call.ID || result.Output != "README.md\n" || result.IsError {
		t.Errorf("call %+v result %+v, want the command and its output", call, result)
	}
}
