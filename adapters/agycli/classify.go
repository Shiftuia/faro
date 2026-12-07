package agycli

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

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
	poolClaudeGPT = "claude_gpt"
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
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	event, ok := r.terminalEvent()
	if ok && event.status == statusSuccess && r.confirmed {
		return r.candidate(output, event), nil
	}
	if ok && event.status != statusSuccess {
		if failed := classify(event.err); failed != nil {
			failed.ErrorCode = reason(event.err)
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
	failed := &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassProtocolError}
	if ok && event.status != statusSuccess {
		failed.ErrorCode = reason(event.err)
	}
	return nil, sign(failed, exit, string(failed.Class))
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
// other text. No reset time is read from the prose: the protocol states none as data.
func classify(message string) *contract.EventPayloadStageRunEndedFailure {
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
	return &contract.EventPayloadStageRunEndedFailure{Class: class, HTTPStatus: &got}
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
