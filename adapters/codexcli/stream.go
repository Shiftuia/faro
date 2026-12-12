package codexcli

import (
	"encoding/json"
	"log/slog"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// codexStreamLineSkipped is the WARN message for a stream line this reading skipped. It carries
// only a reason, never the line's own bytes, which may hold anything.
const codexStreamLineSkipped = "codex_stream_line_skipped"

// reading is what the events of one process said. Only typed members count: a message is read by
// classify alone, and only the terminal failure's.
type reading struct {
	// want is the thread a resume must run, empty for a fresh turn.
	want string
	// thread is the thread the first thread.started named; confirmed marks that it did, so the CLI
	// shows that it runs it. foreign marks a second thread or one other than want, malformed a
	// terminal event the strict decoder refused: neither is ever read as a success.
	thread             string
	confirmed, foreign bool
	malformed          bool
	terminals          []terminalEvent
	lastMessage        string
	hasMessage         bool
	// stderr is the start of what the process wrote to its standard error.
	stderr string
}

// terminalEvent is a turn.completed or turn.failed event.
type terminalEvent struct {
	completed bool
	usage     json.RawMessage
	message   string
}

// line reads one line. typed reports an event of the protocol, which shows the process is alive,
// and terminal that it ends the turn. A line is an event only once the module's strict decoder has
// accepted it whole; a refused line that reads, the lenient way, as a terminal event still forbids
// success, since a refused terminal event must never be mistaken for none at all.
func (r *reading) line(raw []byte) (typed, terminal bool) {
	if _, err := decode.Object(raw); err != nil {
		switch lenientType(raw) {
		case "turn.completed", "turn.failed":
			r.malformed = true
		default:
			slog.Warn(codexStreamLineSkipped, "reason", "refused")
		}
		return false, false
	}
	event := object(raw)
	switch kind := text(event["type"]); kind {
	case "":
		slog.Warn(codexStreamLineSkipped, "reason", "no_type")
		return false, false
	case "thread.started":
		r.started(text(event["thread_id"]))
	case "item.completed":
		item := object(event["item"])
		if text(item["type"]) == "agent_message" {
			r.lastMessage, r.hasMessage = text(item["text"]), true
		}
	case "turn.completed":
		r.terminals = append(r.terminals, terminalEvent{completed: true, usage: event["usage"]})
		return true, true
	case "turn.failed":
		r.terminals = append(r.terminals, terminalEvent{message: text(object(event["error"])["message"])})
		return true, true
	}
	return true, false
}

func (r *reading) started(thread string) {
	switch {
	case !validThread(thread) || (r.want != "" && thread != r.want) || (r.confirmed && thread != r.thread):
		r.foreign = true
	case !r.confirmed:
		r.thread, r.confirmed = thread, true
	}
}

// terminalEvent is the event that decides how the turn ended: the one of a stream whose every
// thread was this turn's and that ended once.
func (r *reading) terminalEvent() (terminalEvent, bool) {
	if len(r.terminals) != 1 || r.foreign || r.malformed || !r.confirmed {
		return terminalEvent{}, false
	}
	return r.terminals[0], true
}

// accounting is the usage of the process: the terminal event states it, and without one nothing
// is known of the turn, so the zero sum is marked partial.
func (r *reading) accounting() contract.Usage {
	if len(r.terminals) == 1 && r.terminals[0].completed {
		if used, ok := readUsage(r.terminals[0].usage); ok {
			return used
		}
	}
	return contract.Usage{Partial: true}
}

// readUsage reads a turn.completed usage. The CLI counts cached input inside input_tokens; faro
// records it apart, as cache reads. The cost is unknown, never 0: a subscription turn bills none.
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
	input, cached, output := count("input_tokens", true), count("cached_input_tokens", false), count("output_tokens", true)
	out := contract.Usage{InputTokens: max(input-cached, 0), CacheReadTokens: cached, OutputTokens: output}
	if _, present := fields["reasoning_output_tokens"]; present {
		n := count("reasoning_output_tokens", false)
		out.ReasoningTokens = contract.UsageReasoningTokens(&n)
	}
	return out, ok
}

// lenientType reads a refused line's "type" member the lenient way, only to tell a refused
// terminal event from everything else.
func lenientType(raw []byte) string {
	var probe struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &probe) != nil {
		return ""
	}
	return probe.Type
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
