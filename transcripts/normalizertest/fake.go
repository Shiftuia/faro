// Package normalizertest is the conformance suite of transcripts.Normalizer and the Fake that is
// its second adapter, for the tests of whatever consumes one.
package normalizertest

import (
	"bytes"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// Fake is a Normalizer that needs no CLI: each non-empty line of the stream is one assistant text
// message of the one turn, and a line that is not valid UTF-8 is skipped. A test sets Ver to make
// two versions of the same CLI.
type Fake struct{ Ver string }

// Version is Ver.
func (f Fake) Version() string { return f.Ver }

// Normalize reads one text message from each line.
func (Fake) Normalize(stdout []byte) contract.TranscriptStream {
	stream := contract.TranscriptStream{Turns: []contract.TranscriptTurn{}}
	messages := []contract.TranscriptMessage{}
	for line := range bytes.SplitSeq(stdout, []byte("\n")) {
		switch {
		case len(line) == 0:
		case !utf8.Valid(line):
			stream.SkippedLines++
		default:
			text := string(line)
			messages = append(messages, contract.TranscriptMessage{
				Role: contract.TranscriptRoleAssistant, Parts: []contract.TranscriptPart{{Text: &text}},
			})
		}
	}
	if len(messages) > 0 {
		stream.Turns = append(stream.Turns, contract.TranscriptTurn{Messages: messages})
	}
	return stream
}
