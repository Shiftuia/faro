package agycli

import (
	"bytes"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/transcripts"
)

// normalizerVersion names the rules of Normalize; a change to what it returns bumps it, and
// normalize_transcripts then normalizes the runs of this CLI again.
const normalizerVersion = "agy-stream/1"

// Normalizer is the transcripts.Normalizer of the CLI's streamed stdout. Like the reading it reads
// only typed members of lines the module's strict decoder accepted.
type Normalizer struct{}

var _ transcripts.Normalizer = Normalizer{}

// Version names the rules of Normalize.
func (Normalizer) Version() string { return normalizerVersion }

// Normalize maps the stream into turns, one per result event, which states the turn's usage and
// its response. The model is the one the init event named. Text the agent streamed before a stream
// that ended without a result is a last turn with no usage. A line that is no event is counted in
// skipped_lines.
func (Normalizer) Normalize(stdout []byte) contract.TranscriptStream {
	out := contract.TranscriptStream{Turns: []contract.TranscriptTurn{}}
	var model *string
	var streamed strings.Builder
	turn := func(body string, usage *contract.TranscriptTokens) {
		t := contract.TranscriptTurn{Model: model, Usage: usage, Messages: []contract.TranscriptMessage{}}
		if body != "" {
			t.Messages = append(t.Messages, contract.TranscriptMessage{
				Role: contract.TranscriptRoleAssistant, Parts: []contract.TranscriptPart{{Text: &body}},
			})
		}
		out.Turns = append(out.Turns, t)
	}
	for line := range bytes.SplitSeq(stdout, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if _, err := decode.Object(line); err != nil {
			out.SkippedLines++
			continue
		}
		event := object(line)
		switch text(event["event"]) {
		case "":
			out.SkippedLines++
		case "init":
			if m := transcripts.Bound(text(object(event["init"])["model"]), 128); m != "" {
				model = &m
			}
		case "step_update":
			if step := object(event["step_update"]); text(step["step_type"]) == "agent_response" {
				streamed.WriteString(text(step["text_delta"]))
			}
		case "result":
			body := object(event["result"])
			response := text(body["response"])
			if response == "" {
				response = streamed.String()
			}
			streamed.Reset()
			var usage *contract.TranscriptTokens
			if used, ok := readUsage(body["usage"]); ok {
				usage = &contract.TranscriptTokens{
					InputTokens: used.InputTokens, OutputTokens: used.OutputTokens, CacheReadTokens: used.CacheReadTokens,
					CacheWriteTokens: used.CacheWriteTokens, ReasoningTokens: used.ReasoningTokens,
				}
			}
			turn(response, usage)
		}
	}
	if streamed.Len() > 0 {
		turn(streamed.String(), nil)
	}
	return out
}
