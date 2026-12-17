package claudecli

import (
	"bytes"
	"encoding/json"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/transcripts"
)

// normalizerVersion names the rules of Normalize; a change to what it returns bumps it, and
// normalize_transcripts then normalizes the runs of this CLI again.
const normalizerVersion = "claude-stream/1"

// Normalizer is the transcripts.Normalizer of the CLI's stream-json stdout. Like the Reading it
// reads only typed members of lines the module's strict decoder accepted.
type Normalizer struct{}

var _ transcripts.Normalizer = Normalizer{}

// Version names the rules of Normalize.
func (Normalizer) Version() string { return normalizerVersion }

// Normalize maps the stream into turns. A turn is one assistant message id: the events that
// repeat an id merge into it, as Reading.usage merges their usage, and the tool results that
// follow it belong to it. A line that is no event is counted in skipped_lines.
func (Normalizer) Normalize(stdout []byte) contract.TranscriptStream {
	b := &turnBuilder{byID: map[string]int{}, current: -1}
	for line := range bytes.SplitSeq(stdout, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		b.line(line)
	}
	return b.stream()
}

// turnBuilder is the turns a stream has shown so far.
type turnBuilder struct {
	turns   []*builtTurn
	byID    map[string]int
	current int
	skipped int
}

// builtTurn is one turn while its events arrive: the assistant's message is built from every event
// of its id, and what follows it is kept in order.
type builtTurn struct {
	model     string
	used      tokens
	hasUsage  bool
	assistant []contract.TranscriptPart
	seen      map[string]bool
	after     []contract.TranscriptMessage
}

func (b *turnBuilder) line(raw []byte) {
	if _, err := decode.Object(raw); err != nil {
		b.skipped++
		return
	}
	event := object(raw)
	switch text(event["type"]) {
	case "":
		b.skipped++
	case "assistant":
		b.assistant(object(event["message"]))
	case "user":
		b.user(object(event["message"]))
	}
}

func (b *turnBuilder) assistant(message map[string]json.RawMessage) {
	t := b.messageTurn(text(message["id"]))
	if model := text(message["model"]); model != "<synthetic>" && t.model == "" {
		t.model = model
	}
	if used, ok := readTokens(message["usage"]); ok {
		t.used, t.hasUsage = t.used.atLeast(used), true
	}
	var blocks []json.RawMessage
	_ = json.Unmarshal(message["content"], &blocks)
	for _, raw := range blocks {
		block := object(raw)
		switch text(block["type"]) {
		case "text":
			if body := text(block["text"]); body != "" && t.first("t:"+body) {
				t.assistant = append(t.assistant, contract.TranscriptPart{Text: &body})
			}
		case "tool_use":
			id, name := text(block["id"]), text(block["name"])
			if id == "" || name == "" {
				b.skipped++
			} else if t.first("u:" + id) {
				t.assistant = append(t.assistant, contract.TranscriptPart{ToolCall: &contract.TranscriptToolCall{
					ID: transcripts.Bound(id, 256), Name: transcripts.Bound(name, 256), InputJSON: transcripts.InputJSON(block["input"]),
				}})
			}
		}
	}
}

// user takes the tool results and any text a user event carries into the turn the stream is in.
func (b *turnBuilder) user(message map[string]json.RawMessage) {
	t := b.currentTurn()
	if body := text(message["content"]); body != "" {
		t.after = append(t.after, textMessage(contract.TranscriptRoleUser, body))
		return
	}
	var blocks []json.RawMessage
	_ = json.Unmarshal(message["content"], &blocks)
	var results, texts []contract.TranscriptPart
	for _, raw := range blocks {
		block := object(raw)
		switch text(block["type"]) {
		case "tool_result":
			if id := text(block["tool_use_id"]); id != "" {
				results = append(results, contract.TranscriptPart{ToolResult: &contract.TranscriptToolResult{
					CallID: transcripts.Bound(id, 256), Output: resultText(block["content"]), IsError: string(block["is_error"]) == "true",
				}})
			}
		case "text":
			if body := text(block["text"]); body != "" {
				texts = append(texts, contract.TranscriptPart{Text: &body})
			}
		}
	}
	if len(results) > 0 {
		t.after = append(t.after, contract.TranscriptMessage{Role: contract.TranscriptRoleTool, Parts: results})
	}
	if len(texts) > 0 {
		t.after = append(t.after, contract.TranscriptMessage{Role: contract.TranscriptRoleUser, Parts: texts})
	}
}

// messageTurn is the turn of the assistant message id, new when the stream has not shown it;
// a message with no id is a turn of its own.
func (b *turnBuilder) messageTurn(id string) *builtTurn {
	if i, ok := b.byID[id]; ok && id != "" {
		b.current = i
		return b.turns[i]
	}
	b.turns = append(b.turns, &builtTurn{seen: map[string]bool{}})
	b.current = len(b.turns) - 1
	if id != "" {
		b.byID[id] = b.current
	}
	return b.turns[b.current]
}

// currentTurn is the turn the stream is in, a first one with no model when it showed no message yet.
func (b *turnBuilder) currentTurn() *builtTurn {
	if b.current < 0 {
		return b.messageTurn("")
	}
	return b.turns[b.current]
}

// first reports whether the block named key is new to the turn, and remembers it.
func (t *builtTurn) first(key string) bool {
	if t.seen[key] {
		return false
	}
	t.seen[key] = true
	return true
}

func (b *turnBuilder) stream() contract.TranscriptStream {
	out := contract.TranscriptStream{SkippedLines: b.skipped, Turns: []contract.TranscriptTurn{}}
	for _, t := range b.turns {
		turn := contract.TranscriptTurn{Messages: []contract.TranscriptMessage{}}
		if t.model != "" {
			model := transcripts.Bound(t.model, 128)
			turn.Model = &model
		}
		if t.hasUsage {
			turn.Usage = &contract.TranscriptTokens{
				InputTokens: t.used.input, OutputTokens: t.used.output, CacheReadTokens: t.used.cacheRead,
				CacheWriteTokens: t.used.cacheWrite, ReasoningTokens: t.used.reasoning,
			}
		}
		if len(t.assistant) > 0 {
			turn.Messages = append(turn.Messages, contract.TranscriptMessage{Role: contract.TranscriptRoleAssistant, Parts: t.assistant})
		}
		turn.Messages = append(turn.Messages, t.after...)
		out.Turns = append(out.Turns, turn)
	}
	return out
}

func textMessage(role contract.TranscriptRole, body string) contract.TranscriptMessage {
	return contract.TranscriptMessage{Role: role, Parts: []contract.TranscriptPart{{Text: &body}}}
}

// resultText is a tool result's content: a string, or the text blocks of a list.
func resultText(raw json.RawMessage) string {
	if body := text(raw); body != "" {
		return body
	}
	var blocks []json.RawMessage
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var out []byte
	for _, block := range blocks {
		if body := text(object(block)["text"]); body != "" {
			if len(out) > 0 {
				out = append(out, '\n')
			}
			out = append(out, body...)
		}
	}
	return string(out)
}
