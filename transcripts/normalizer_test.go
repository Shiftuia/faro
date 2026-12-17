package transcripts

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// TestDocumentOrdersInvocationsByNAndIsCanonical: the same invocations in any order give the same
// bytes, ordered by n, so an object's digest names the content.
func TestDocumentOrdersInvocationsByNAndIsCanonical(t *testing.T) {
	inv := func(n int) contract.TranscriptInvocation {
		return contract.TranscriptInvocation{N: n, Kind: contract.InvocationKindInitial, Stream: contract.TranscriptStream{Turns: []contract.TranscriptTurn{}}}
	}
	const run = contract.UUID("0193a1b2-0000-7000-8000-0000000000aa")
	a, err := Document(run, contract.CLICodex, "x/1", []contract.TranscriptInvocation{inv(2), inv(1)})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Document(run, contract.CLICodex, "x/1", []contract.TranscriptInvocation{inv(1), inv(2)})
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) || strings.Index(string(a), `"n":1`) > strings.Index(string(a), `"n":2`) {
		t.Errorf("documents differ or are unordered:\n%s\n%s", a, b)
	}
}

// TestInputJSONKeepsWhatHasNoCanonicalForm: a tool input past what RFC 8785 holds is kept as the
// canonical JSON string of its text, never lost and never a number.
func TestInputJSONKeepsWhatHasNoCanonicalForm(t *testing.T) {
	if got := InputJSON([]byte(`{"b":1,"a":2}`)); got != `{"a":2,"b":1}` {
		t.Errorf("canonical input = %s", got)
	}
	if got := InputJSON([]byte(`{"n":123456789012345678901234567890}`)); got != `"{\"n\":123456789012345678901234567890}"` {
		t.Errorf("unsafe input = %s", got)
	}
	if got := InputJSON(nil); got != "null" {
		t.Errorf("absent input = %s", got)
	}
}
