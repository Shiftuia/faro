package codexcli

import (
	"bytes"
	"encoding/json"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/transcripts"
)

// normalizerVersion names the rules of Normalize; a change to what it returns bumps it, and
// normalize_transcripts then normalizes the runs of this CLI again.
const normalizerVersion = "codex-exec/1"

// Normalizer is the transcripts.Normalizer of the CLI's exec --json stdout. Like the reading it
// reads only typed members of lines the module's strict decoder accepted.
type Normalizer struct{}

var _ transcripts.Normalizer = Normalizer{}

// Version names the rules of Normalize.
func (Normalizer) Version() string { return normalizerVersion }

// Normalize maps the stream into turns, each from turn.started to the event that ends it. The
// CLI's items become messages: an agent message is assistant text, a command or an MCP tool call
// is a call with its result, and reasoning and the rest are left to the native file. A line that
// is no event is counted in skipped_lines.
func (Normalizer) Normalize(stdout []byte) contract.TranscriptStream {
	out := contract.TranscriptStream{Turns: []contract.TranscriptTurn{}}
	open := false
	for line := range bytes.SplitSeq(stdout, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if _, err := decode.Object(line); err != nil {
			out.SkippedLines++
			continue
		}
		event := object(line)
		kind := text(event["type"])
		if kind == "" {
			out.SkippedLines++
			continue
		}
		switch kind {
		case "turn.started":
			out.Turns, open = append(out.Turns, contract.TranscriptTurn{Messages: []contract.TranscriptMessage{}}), true
		case "item.completed":
			messages := itemMessages(object(event["item"]))
			if len(messages) > 0 {
				if !open {
					out.Turns, open = append(out.Turns, contract.TranscriptTurn{Messages: []contract.TranscriptMessage{}}), true
				}
				turn := &out.Turns[len(out.Turns)-1]
				turn.Messages = append(turn.Messages, messages...)
			}
		case "turn.completed", "turn.failed":
			if open && kind == "turn.completed" {
				if used, ok := readUsage(event["usage"]); ok {
					out.Turns[len(out.Turns)-1].Usage = &contract.TranscriptTokens{
						InputTokens: used.InputTokens, OutputTokens: used.OutputTokens, CacheReadTokens: used.CacheReadTokens,
						CacheWriteTokens: used.CacheWriteTokens, ReasoningTokens: used.ReasoningTokens,
					}
				}
			}
			open = false
		}
	}
	return out
}

// itemMessages is what one completed item says, nothing for a kind that is not a conversation.
func itemMessages(item map[string]json.RawMessage) []contract.TranscriptMessage {
	id := transcripts.Bound(text(item["id"]), 256)
	switch text(item["type"]) {
	case "agent_message":
		if body := text(item["text"]); body != "" {
			return []contract.TranscriptMessage{{
				Role: contract.TranscriptRoleAssistant, Parts: []contract.TranscriptPart{{Text: &body}},
			}}
		}
	case "command_execution":
		if id == "" {
			return nil
		}
		input, _ := json.Marshal(map[string]string{"command": text(item["command"])})
		failed := text(item["status"]) == "failed" || (!absent(item["exit_code"]) && string(item["exit_code"]) != "0")
		return callAndResult(id, "command_execution", input, text(item["aggregated_output"]), failed)
	case "mcp_tool_call":
		name := text(item["tool"])
		if id == "" || name == "" {
			return nil
		}
		result := item["result"]
		if absent(result) {
			result = item["error"]
		}
		output := ""
		if !absent(result) {
			output = string(result)
		}
		failed := text(item["status"]) == "failed"
		return callAndResult(id, transcripts.Bound(text(item["server"])+"."+name, 256), item["arguments"], output, failed)
	}
	return nil
}

func callAndResult(id, name string, input json.RawMessage, output string, failed bool) []contract.TranscriptMessage {
	return []contract.TranscriptMessage{
		{Role: contract.TranscriptRoleAssistant, Parts: []contract.TranscriptPart{{ToolCall: &contract.TranscriptToolCall{
			ID: id, Name: name, InputJSON: transcripts.InputJSON(input),
		}}}},
		{Role: contract.TranscriptRoleTool, Parts: []contract.TranscriptPart{{ToolResult: &contract.TranscriptToolResult{
			CallID: id, Output: output, IsError: failed,
		}}}},
	}
}

func absent(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }
