package agycli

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

// limitMarkers and authMarkers are the fixed phrases of the CLI's own error text that classify a
// failed turn. shortcut: the stream's result event carries a failure as an error string alone,
// with no code, status or reset member, so that text is matched against a fixed, lowercase list
// (ADR 0034); upgrade to a typed field when the CLI emits one. This list is the only place a
// message is read, and nothing else in a stream is.
var (
	limitMarkers = []string{"quota", "rate limit", "rate-limited", "too many requests", "resource_exhausted"}
	limitCodes   = []string{"429"}
	authMarkers  = []string{
		"authentication required", "not signed in", "sign in", "signed out", "unauthenticated", "unauthorized",
		"failed to retrieve token", "keyring",
	}
	authCodes = []string{"401"}
)

// Limit pools of an account: the Gemini models, and the Claude and GPT models, each metered on
// its own. A limit on one leaves the other usable.
const (
	poolGemini    = "gemini"
	poolClaudeGPT = "3p"
)

// poolOf is the limit pool of a route's model, by the family its name starts with; "" for a model
// of neither family, since a guessed pool would mislead the quota reader.
func poolOf(model string) string {
	lower := strings.ToLower(model)
	switch {
	case strings.HasPrefix(lower, "gemini"):
		return poolGemini
	case strings.HasPrefix(lower, "claude"), strings.HasPrefix(lower, "gpt"):
		return poolClaudeGPT
	}
	return ""
}

// outcome is what the process came to: the structured candidate of a successful turn, a typed
// failure, or neither for a successful turn that carries no structured result. A failure the
// result event states, and a success it states, stand whatever ended the process. Without either
// a watchdog that fired names the failure; a process cut short by the payload's own end has none,
// as whatever stopped the payload decides; anything else is a protocol error. Exit status decides
// nothing.
func (r *reading) outcome(
	output contract.OutputContract,
	run contract.UUID,
	pool string,
	fired worker.Watchdog,
	exit int,
	interrupted bool,
	at time.Time,
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	event, ok := r.terminalEvent()
	if ok && event.status == statusSuccess && r.confirmed {
		return r.candidate(output, event), nil
	}
	// A failed result states its error as text, or states none and agy's stderr line does.
	var code *string
	var agyStatus []string
	if ok && event.status != statusSuccess {
		message := event.err
		code = reason(message)
		if message == "" && r.explained != nil {
			message, code, agyStatus = r.explained.ShortError, reason(r.explained.Status), []string{r.explained.Status}
		}
		if failed := classify(message, at); failed != nil {
			failed.ErrorCode = code
			return nil, sign(failed, exit, string(failed.Class), status(failed), pool)
		}
	}
	switch fired {
	case worker.WatchdogStall:
		// Each stall is its own incident, so that it follows the retry ladder.
		return nil, sign(&contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassStalled},
			exit, string(contract.FailureClassStalled), string(run))
	case worker.WatchdogWall:
		return nil, sign(&contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassBudgetExhausted},
			exit, string(contract.FailureClassBudgetExhausted), string(fired))
	case worker.WatchdogExitGrace, "":
		// The grace only follows a terminal event, so there is one nobody knows.
		if interrupted {
			return nil, nil
		}
	}
	failed := &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassProtocolError, ErrorCode: code}
	// agy's status names the failure in the signature, so that a repeat of it is the same incident.
	return nil, sign(failed, exit, append([]string{string(failed.Class)}, agyStatus...)...)
}

// reason is a failed result's error text as the failure's error_code, whole where it fits the
// contract's bound; a longer or unprintable text stays in the run's stdout capture.
func reason(message string) *string {
	if !worker.Printable(message, 64) {
		return nil
	}
	return &message
}

// candidate is the result event's structured output read as the stage's result, nil when the
// turn ended without one that is a JSON object: the worker's own check and repair decide then.
func (r *reading) candidate(output contract.OutputContract, event resultEvent) *contract.EventPayloadStageRunEndedResult {
	if len(event.structured) == 0 {
		return nil
	}
	body, err := decode.Object(event.structured)
	if err != nil {
		return nil
	}
	// The route is the status the body states; the contract check refuses one that states none.
	route, _ := body["status"].(string)
	return &contract.EventPayloadStageRunEndedResult{Schema: output, Body: body, RoutingKey: contract.StageOutcome(route)}
}

// classify types a failed turn's error text: a quota or rate limit is the limit failure routing
// moves on from (HTTP 429), a missing or locked sign-in the auth failure (HTTP 401). Nil for any
// other text. A limit's reset is read from the prose where the text states how long until it, counted from at, the
// turn's end; the protocol carries it nowhere else.
func classify(message string, at time.Time) *contract.EventPayloadStageRunEndedFailure {
	lower := strings.ToLower(message)
	var got int
	var class contract.FailureClass
	switch {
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

// resetPhrases precede the span until the quota resets: the model service's exhaustion text ("Your quota will
// reset after 3h12m5s.") and agy's own ("Individual quota reached. ... Resets in 4m44s."). They are matched in the
// lowercased text, whose span Go's own duration units already spell in lowercase. shortcut: both are prose, as the stream carries no typed reset; upgrade when the CLI emits one.
var resetPhrases = []string{"reset after ", "resets in "}

// statedReset is the instant the text's span ends when counted from at, nil when it states none.
func statedReset(message string, at time.Time) *contract.Timestamp {
	lower := strings.ToLower(message)
	for _, phrase := range resetPhrases {
		i := strings.Index(lower, phrase)
		if i < 0 {
			continue
		}
		fields := strings.Fields(lower[i+len(phrase):])
		if len(fields) == 0 {
			continue
		}
		span, err := time.ParseDuration(strings.TrimRight(fields[0], "."))
		if err != nil || span <= 0 {
			continue
		}
		stamp := contract.Timestamp(at.Add(span).UTC().Format(time.RFC3339))
		return &stamp
	}
	return nil
}

func containsAny(s string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// containsCode finds an HTTP status as a whole number, so that a 429 inside an id or a byte count
// is no limit.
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
