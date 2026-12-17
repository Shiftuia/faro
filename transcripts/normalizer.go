package transcripts

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/jcs"
)

// Schema is the schema member of every normalized transcript document.
const Schema = "faro.transcript.v1"

// Normalizer is the port that maps one CLI's raw invocation stdout into the normalized stream
// (faro.transcript.v1). One adapter per CLI implements it, beside that CLI's runner, so a CLI that
// changes or is replaced changes only its own adapter and captures.
type Normalizer interface {
	// Version names the output rules, for example <cli>-stream/1. A run normalized under another
	// version is normalized again, so a change to what Normalize returns bumps it.
	Version() string
	// Normalize reads one invocation's stdout. It never fails: a line it cannot read is counted in
	// the stream's skipped_lines, so a bad stream still yields what it held.
	Normalize(stdout []byte) contract.TranscriptStream
}

// Document is the canonical RFC 8785 bytes of a run's normalized transcript made of its
// invocations, ordered by n. Equal inputs give equal bytes, so the object's digest names the
// content.
func Document(run contract.UUID, cli contract.CLI, version string, invocations []contract.TranscriptInvocation) ([]byte, error) {
	ordered := slices.SortedFunc(slices.Values(invocations), func(a, b contract.TranscriptInvocation) int { return cmp.Compare(a.N, b.N) })
	if ordered == nil {
		ordered = []contract.TranscriptInvocation{}
	}
	raw, err := json.Marshal(contract.TranscriptV1JSON{
		Schema: Schema, StageRun: run, CLI: cli, Normalizer: version, Invocations: ordered,
	})
	if err != nil {
		return nil, fmt.Errorf("transcripts: encode document: %w", err)
	}
	return jcs.CanonicalJSON(raw)
}

// InputJSON is a tool input as the canonical JSON the contract keeps in a string. An input that
// has no canonical form (a number past what RFC 8785 holds exactly, text that is not JSON) is
// kept as the canonical JSON string of its own text, so no call is lost and none enters a number.
func InputJSON(raw []byte) string {
	if len(raw) == 0 {
		raw = []byte("null")
	}
	if canon, err := jcs.CanonicalJSON(raw); err == nil {
		return string(canon)
	}
	quoted, err := json.Marshal(string(raw))
	if err == nil {
		quoted, err = jcs.CanonicalJSON(quoted)
	}
	if err != nil {
		return "null"
	}
	return string(quoted)
}

// Bound cuts s to at most n bytes at a rune boundary, for a member the contract bounds.
func Bound(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
