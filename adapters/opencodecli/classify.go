package opencodecli

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// limitMarkers and authMarkers are the fixed phrases of the CLI's own error message that classify a failed
// turn. shortcut: the `opencode run --format json` error event carries a failure as a name and a message
// alone, and the free tier's own answers ("Free usage limit reached", "You've used today's free messages",
// "Free usage exceeded") are prose, so the one typed terminal failure's message is matched against a fixed,
// lowercase list (ADR 0036); upgrade to a typed field when the CLI emits one. The list is the only place a
// message is read, and nothing else in a stream is. A code is a whole number in the text, so a 429 inside
// an id is no limit.
var (
	limitMarkers = []string{"free usage", "free messages", "usage limit", "rate limit", "too many requests"}
	limitCodes   = []string{"429"}
	authMarkers  = []string{"unauthorized", "invalid api key"}
	authCodes    = []string{"401"}
	routeMarkers = []string{"model not found"}
)

// outcome is what the process came to: the structured candidate of a successful turn, a typed failure, or
// neither for a successful turn that carries no structured result. A failure the terminal event states, and a
// success it states, stand whatever ended the process. Without either a watchdog that fired names the
// failure; a process cut short by the payload's own end has none, as whatever stopped the payload decides;
// anything else is a protocol error. Exit status decides nothing.
func (r *reading) outcome(
	output contract.OutputContract,
	run contract.UUID,
	fired worker.Watchdog,
	exit int,
	interrupted bool,
	at time.Time,
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	event, ok := r.terminalEvent()
	if ok {
		switch {
		case !event.failed && r.confirmed:
			return r.candidate(output), nil
		case event.failed:
			if failed := classify(event.message, at); failed != nil {
				failed.Detail = &event.message
				return nil, sign(failed, exit, string(failed.Class), status(failed))
			}
		}
	}
	switch fired {
	case worker.WatchdogStall:
		// Each stall is its own incident, so that it follows the retry ladder.
		return nil, sign(&contract.EventPayloadStageRunEndedFailure{
			Class: contract.FailureClassStalled, Detail: worker.ExitDetail("stall watchdog fired", exit),
		}, exit, string(contract.FailureClassStalled), string(run))
	case worker.WatchdogWall:
		return nil, sign(&contract.EventPayloadStageRunEndedFailure{
			Class: contract.FailureClassBudgetExhausted, Detail: worker.ExitDetail("wall watchdog fired", exit),
		}, exit, string(contract.FailureClassBudgetExhausted), string(fired))
	case worker.WatchdogExitGrace, "":
		// The grace only follows a terminal event, so there is one nobody knows.
		if interrupted {
			return nil, nil
		}
	}
	failed := &contract.EventPayloadStageRunEndedFailure{
		Class: contract.FailureClassProtocolError, Detail: worker.ExitDetail("no usable terminal event", exit),
	}
	if ok && event.message != "" {
		failed.Detail = &event.message
	}
	return nil, sign(failed, exit, string(failed.Class))
}

// candidate is the final text message read as the stage's result, nil when the turn ended without one that is
// a JSON object: the worker's own check and repair decide then.
func (r *reading) candidate(output contract.OutputContract) *contract.EventPayloadStageRunEndedResult {
	if !r.hasText {
		return nil
	}
	body, err := decode.Object([]byte(r.lastText))
	if err != nil {
		return nil
	}
	// The route is the status the body states; the contract check refuses one that states none.
	route, _ := body["status"].(string)
	return &contract.EventPayloadStageRunEndedResult{Schema: output, Body: body, RoutingKey: contract.StageOutcome(route)}
}

// classify types a failed turn's message: a model the CLI does not have is route_incompatible, a usage or rate
// limit is the limit failure routing moves on from (HTTP 429), a refused key the auth failure (HTTP 401). Nil for
// any other message. A limit's reset is read
// from the prose where the message states one; the protocol carries it nowhere else.
func classify(message string, at time.Time) *contract.EventPayloadStageRunEndedFailure {
	lower := strings.ToLower(message)
	var got int
	var class contract.FailureClass
	switch {
	case containsAny(lower, routeMarkers):
		return &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassRouteIncompatible}
	case containsAny(lower, limitMarkers) || containsCode(lower, limitCodes):
		class, got = contract.FailureClassLimit, 429
	case containsAny(lower, authMarkers) || containsCode(lower, authCodes):
		class, got = contract.FailureClassAuth, 401
	default:
		return nil
	}
	failed := &contract.EventPayloadStageRunEndedFailure{Class: class, HTTPStatus: &got}
	if class == contract.FailureClassLimit {
		failed.ResetsAt = statedReset(message, at)
	}
	return failed
}

// resetAtPhrases and resetInPhrases precede the instant or the span until the free quota resets, matched in the
// lowercased text. shortcut: only an RFC 3339 instant and a Go-style span ("3h12m") are read, since no other
// form is published; any other states no reset and the account's limit_reset_after_min applies
// (task.LimitResetsAt). Upgrade when a real capture states another form.
var (
	resetAtPhrases = []string{"reset at ", "resets at "}
	resetInPhrases = []string{"reset in ", "resets in "}
)

// statedReset is the instant the message states, counted from at for a span, nil when it states none.
func statedReset(message string, at time.Time) *contract.Timestamp {
	if word, ok := wordAfter(message, resetAtPhrases); ok {
		if when, err := time.Parse(time.RFC3339, word); err == nil {
			return stamp(when)
		}
	}
	if word, ok := wordAfter(message, resetInPhrases); ok {
		if span, err := time.ParseDuration(strings.ToLower(word)); err == nil && span > 0 {
			return stamp(at.Add(span))
		}
	}
	return nil
}

// wordAfter is the first word after the first of phrases the message holds, less its closing punctuation. The
// message keeps its case, which an instant's T and Z need.
func wordAfter(message string, phrases []string) (string, bool) {
	lower := strings.ToLower(message)
	if len(lower) != len(message) {
		return "", false
	}
	for _, phrase := range phrases {
		if i := strings.Index(lower, phrase); i >= 0 {
			if fields := strings.Fields(message[i+len(phrase):]); len(fields) > 0 {
				return strings.TrimRight(fields[0], ".,"), true
			}
		}
	}
	return "", false
}

func stamp(t time.Time) *contract.Timestamp {
	out := contract.Timestamp(t.UTC().Format(time.RFC3339))
	return &out
}

func containsAny(s string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// containsCode finds an HTTP status as a whole number, so that a 429 inside an id or a byte count is no limit.
func containsCode(s string, codes []string) bool {
	for _, code := range codes {
		for from := 0; ; {
			at := strings.Index(s[from:], code)
			if at < 0 {
				break
			}
			start, end := from+at, from+at+len(code)
			if (start == 0 || !isDigit(s[start-1])) && (end == len(s) || !isDigit(s[end])) {
				return true
			}
			from = start + 1
		}
	}
	return false
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func status(f *contract.EventPayloadStageRunEndedFailure) string {
	if f.HTTPStatus == nil {
		return ""
	}
	return strconv.Itoa(*f.HTTPStatus)
}

// sign completes a failure: the exit status, and a signature over typed details alone, which the
// same-failure breaker compares.
func sign(
	failed *contract.EventPayloadStageRunEndedFailure,
	exit int,
	details ...string,
) *contract.EventPayloadStageRunEndedFailure {
	sum := sha256.Sum256([]byte(name + ":" + strings.Join(details, ":")))
	exited := contract.Int64(exit)
	failed.Signature, failed.ExitCode = contract.SHA256(hex.EncodeToString(sum[:])), &exited
	failed.ValidatorErrors = []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{}
	return failed
}
