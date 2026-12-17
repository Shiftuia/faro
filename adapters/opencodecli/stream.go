package opencodecli

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math/big"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// streamLineSkipped is the WARN message for a stream line this reading skipped. It carries only a reason,
// never the line's own bytes, which may hold anything.
const streamLineSkipped = "opencode_stream_line_skipped"

// reasonToolCalls is the step_finish reason of a step that goes on to another: only a step that ends for any
// other reason ends the turn.
const reasonToolCalls = "tool-calls"

// The bounds of a cost literal: the record's length, and exponents and decimal places far beyond any price.
const (
	maxCostBytes    = 32
	maxCostExponent = 20
	maxCostPlaces   = 40
)

// reading is what the events of one process said. Only typed members count: an error's message is read by
// classify alone, and only the terminal failure's.
type reading struct {
	// want is the session a resume must run, empty for a fresh turn.
	want string
	// session is the one the first event naming one gave; confirmed marks that one did, so the CLI shows that
	// it runs it. foreign marks a second session or one other than want, malformed a terminal event the strict
	// decoder refused: neither is ever read as a success.
	session            string
	confirmed, foreign bool
	malformed          bool
	terminals          []terminalEvent
	lastText           string
	hasText            bool
	steps              []stepUsage
}

// terminalEvent is a step_finish that ends the turn, or an error event.
type terminalEvent struct {
	failed  bool
	message string
}

// stepUsage is one step_finish's tokens and cost. cost is nil when the step stated none the reading can use.
type stepUsage struct {
	input, output, cacheRead, cacheWrite int
	reasoning                            *int
	cost                                 *big.Rat
	ok                                   bool
}

// line reads one line. typed reports an event of the protocol, which shows the process is alive, and terminal
// that it ends the turn. A line is an event only once the module's strict decoder has accepted it whole; a
// refused line that reads, the lenient way, as a terminal event still forbids success, since a refused
// terminal event must never be mistaken for none at all.
func (r *reading) line(raw []byte) (typed, terminal bool) {
	if _, err := decode.Object(raw); err != nil {
		switch kind := text(object(raw)["type"]); kind {
		case "step_finish", "error":
			r.malformed = true
		default:
			slog.Warn(streamLineSkipped, "reason", "refused")
		}
		return false, false
	}
	event := object(raw)
	kind := text(event["type"])
	if kind == "" {
		slog.Warn(streamLineSkipped, "reason", "no_type")
		return false, false
	}
	r.name(text(event["sessionID"]))
	switch kind {
	case "text":
		r.lastText, r.hasText = text(object(event["part"])["text"]), true
	case "step_finish":
		part := object(event["part"])
		r.steps = append(r.steps, readStep(part))
		if text(part["reason"]) != reasonToolCalls {
			r.terminals = append(r.terminals, terminalEvent{})
			return true, true
		}
	case "error":
		data := object(object(event["error"])["data"])
		r.terminals = append(r.terminals, terminalEvent{failed: true, message: text(data["message"])})
		return true, true
	}
	return true, false
}

// name takes the session an event names. None is named by an event of a run that failed before it began one,
// which confirms nothing.
func (r *reading) name(session string) {
	switch {
	case session == "":
	case !validSession(session) || (r.want != "" && session != r.want) || (r.confirmed && session != r.session):
		r.foreign = true
	case !r.confirmed:
		r.session, r.confirmed = session, true
	}
}

// terminalEvent is the event that decides how the turn ended: the one of a stream that ended once and whose
// events named one session at most.
func (r *reading) terminalEvent() (terminalEvent, bool) {
	if len(r.terminals) != 1 || r.foreign || r.malformed {
		return terminalEvent{}, false
	}
	return r.terminals[0], true
}

// accounting is the usage of the process, summed over its steps: tokens as the CLI counts them, and the cost
// it reports, which is 0 for a free model and unknown, never 0, when a step stated none. Without a terminal
// event the sum is what was seen and is marked partial.
func (r *reading) accounting() contract.Usage {
	out := contract.Usage{Partial: len(r.terminals) == 0}
	cost, known := new(big.Rat), len(r.steps) > 0
	var reasoning *int
	for _, s := range r.steps {
		out.InputTokens += s.input
		out.OutputTokens += s.output
		out.CacheReadTokens += s.cacheRead
		out.CacheWriteTokens += s.cacheWrite
		if s.reasoning != nil {
			sum := *s.reasoning
			if reasoning != nil {
				sum += *reasoning
			}
			reasoning = &sum
		}
		if s.cost == nil {
			known = false
		} else {
			cost.Add(cost, s.cost)
		}
		if !s.ok {
			out.Partial = true
		}
	}
	out.ReasoningTokens = contract.UsageReasoningTokens(reasoning)
	if known {
		out.CostUSD = decimal(cost)
	}
	return out
}

// readStep reads a step_finish part's tokens and cost; ok is false when a count was no non-negative integer.
func readStep(part map[string]json.RawMessage) stepUsage {
	s := stepUsage{ok: true}
	tokens := object(part["tokens"])
	count := func(fields map[string]json.RawMessage, key string) (int, bool) {
		value, present := fields[key]
		if !present || string(value) == "null" {
			return 0, false
		}
		n, err := strconv.Atoi(string(value))
		if err != nil || n < 0 {
			s.ok = false
			return 0, false
		}
		return n, true
	}
	s.input, _ = count(tokens, "input")
	s.output, _ = count(tokens, "output")
	if n, present := count(tokens, "reasoning"); present {
		s.reasoning = &n
	}
	cache := object(tokens["cache"])
	s.cacheRead, _ = count(cache, "read")
	s.cacheWrite, _ = count(cache, "write")
	s.cost = amount(string(part["cost"]))
	return s
}

// amount reads a non-negative JSON number literal exactly, nil for anything else.
func amount(literal string) *big.Rat {
	if literal == "" || len(literal) > maxCostBytes || literal[0] < '0' || literal[0] > '9' ||
		strings.Trim(literal, "0123456789.eE+-") != "" {
		return nil
	}
	// An unbounded exponent would be expanded digit by digit.
	if i := strings.IndexAny(literal, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(literal[i+1:])
		if err != nil || exponent > maxCostExponent || exponent < -maxCostExponent {
			return nil
		}
	}
	value, ok := new(big.Rat).SetString(literal)
	if !ok {
		return nil
	}
	return value
}

// decimal writes an amount with a finite decimal expansion in full, nil when it does not fit a record.
func decimal(value *big.Rat) *contract.Decimal {
	scale, ten := big.NewInt(1), big.NewInt(10)
	for places := range maxCostPlaces + 1 {
		if new(big.Int).Rem(scale, value.Denom()).Sign() == 0 {
			out := contract.Decimal(value.FloatString(places))
			if len(out) > maxCostBytes {
				return nil
			}
			return &out
		}
		scale.Mul(scale, ten)
	}
	return nil
}

// object reads a JSON object by its members' exact names, nil for anything else.
func object(raw []byte) map[string]json.RawMessage {
	var out map[string]json.RawMessage
	if json.Unmarshal(bytes.TrimSpace(raw), &out) != nil {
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
