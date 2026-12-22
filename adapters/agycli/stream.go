package agycli

import (
	"encoding/json"
	"log/slog"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// agyStreamLineSkipped is the WARN message for a stream line this reading skipped. It carries
// only a reason, never the line's own bytes, which may hold anything.
const agyStreamLineSkipped = "agy_stream_line_skipped"

// statusSuccess is the result event's status of a turn that ended well; any other is no success.
const statusSuccess = "SUCCESS"

// reading is what the events of one process said. Only typed members count: the result's error
// text is read by classify alone.
type reading struct {
	// want is the conversation a resume must run, empty for a fresh turn.
	want string
	// conversation is the one the first event naming one gave; confirmed marks that one did, so
	// the CLI shows that it runs it. foreign marks a second conversation or one other than want,
	// malformed a result event the strict decoder refused: neither is ever read as a success.
	conversation       string
	confirmed, foreign bool
	malformed          bool
	results            []resultEvent
	// explained is agy's AGY_ERROR line from stderr, which states a failure the result event does
	// not; nil when there is none.
	explained *agyError
}

// resultEvent is the stream's terminal event.
type resultEvent struct {
	status, err string
	usage       json.RawMessage
	structured  json.RawMessage
}

// line reads one line. typed reports an event of the protocol, which shows the process is alive,
// and terminal that it ends the turn. A line is an event only once the module's strict decoder
// has accepted it whole; a refused line that reads, the lenient way, as a result event still
// forbids success, since a refused result must never be mistaken for none at all.
func (r *reading) line(raw []byte) (typed, terminal bool) {
	if _, err := decode.Object(raw); err != nil {
		if text(object(raw)["event"]) == "result" {
			r.malformed = true
		} else {
			slog.Warn(agyStreamLineSkipped, "reason", "refused")
		}
		return false, false
	}
	event := object(raw)
	switch kind := text(event["event"]); kind {
	case "":
		slog.Warn(agyStreamLineSkipped, "reason", "no_event")
		return false, false
	case "init":
		r.name(text(event["conversation_id"]))
	case "step_update":
		r.name(text(object(event["step_update"])["conversation_id"]))
	case "result":
		body := object(event["result"])
		r.name(text(body["conversation_id"]))
		r.results = append(r.results, resultEvent{
			status: text(body["status"]), err: text(body["error"]), usage: body["usage"], structured: body["structured_output"],
		})
		return true, true
	}
	return true, false
}

// name takes the conversation an event names. None is named by a run that failed before it began
// one, which confirms nothing.
func (r *reading) name(conversation string) {
	switch {
	case conversation == "":
	case !validConversation(conversation) || (r.want != "" && conversation != r.want) || (r.confirmed && conversation != r.conversation):
		r.foreign = true
	case !r.confirmed:
		r.conversation, r.confirmed = conversation, true
	}
}

// terminalEvent is the event that decides how the turn ended: the one of a stream that ended
// once and whose events named one conversation at most.
func (r *reading) terminalEvent() (resultEvent, bool) {
	if len(r.results) != 1 || r.foreign || r.malformed {
		return resultEvent{}, false
	}
	return r.results[0], true
}

// check says which way a stream that came to no success failed, for a failure the CLI gave no
// words for.
func (r *reading) check() string {
	switch {
	case r.foreign:
		return "result of another conversation"
	case r.malformed:
		return "malformed result line"
	case len(r.results) == 0:
		return "no result event"
	case len(r.results) > 1:
		return "more than one result event"
	case r.results[0].status != statusSuccess:
		return "result names no error"
	}
	return "success of no confirmed conversation"
}

// accounting is the usage of the process: the result event states it, and without one nothing is
// known of the turn, so the zero sum is marked partial.
func (r *reading) accounting() contract.Usage {
	if len(r.results) == 1 {
		if used, ok := readUsage(r.results[0].usage); ok {
			return used
		}
	}
	return contract.Usage{Partial: true}
}

// readUsage reads a result event's usage. The CLI counts cache reads apart from input_tokens and
// thinking tokens inside output_tokens; faro records both as stated, with thinking as reasoning.
// The cost is unknown, never 0: a subscription turn bills none.
func readUsage(raw json.RawMessage) (contract.Usage, bool) {
	fields := object(raw)
	ok := true
	count := func(name string, required bool) int {
		value, present := fields[name]
		if !present || string(value) == "null" {
			ok = ok && !required
			return 0
		}
		n, err := strconv.Atoi(string(value))
		ok = ok && err == nil && n >= 0
		return n
	}
	out := contract.Usage{
		InputTokens: count("input_tokens", true), CacheReadTokens: count("cache_read_tokens", false), OutputTokens: count("output_tokens", true),
	}
	if _, present := fields["thinking_tokens"]; present {
		n := count("thinking_tokens", false)
		out.ReasoningTokens = contract.UsageReasoningTokens(&n)
	}
	return out, ok
}

// object reads a JSON object by its members' exact names, nil for anything else.
func object(raw []byte) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// text reads a JSON string, empty for anything else.
func text(raw json.RawMessage) string {
	var out string
	if json.Unmarshal(raw, &out) != nil {
		return ""
	}
	return out
}
