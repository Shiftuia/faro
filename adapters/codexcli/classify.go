package codexcli

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// limitMarkers and authMarkers are the fixed phrases of the CLI's own error message that classify a
// failed turn. shortcut: the `codex exec --json` protocol carries a failure as a message string
// alone, with no code or status member, so the one typed terminal failure's message is matched
// against a fixed, lowercase list (ADR 0033); upgrade to a typed field when the CLI emits one. The
// list is the only place a message is read, and nothing else in a stream is.
var (
	limitMarkers = []string{"usage limit", "rate limit", "too many requests", "quota", "status 429", "(429)"}
	authMarkers  = []string{"401", "unauthorized", "sign in again", "signing in again", "log out and sign in", "refresh token"}
)

// inputTooLargeCode is the code the CLI names when a turn's input exceeds the length it accepts. The
// same input would be refused again, so it is a protocol error the ladder gates at once, never a
// transient one, and its code tells the owner why.
const inputTooLargeCode = "input_too_large"

// outcome is what the process came to: the structured candidate of a successful turn, a typed
// failure, or neither for a successful turn that carries no structured result. A failure the
// terminal event states, and a success it states, stand whatever ended the process. Without either
// a watchdog that fired names the failure; a process cut short by the payload's own end has none,
// as whatever stopped the payload decides; anything else is a protocol error. Exit status decides
// nothing.
func (r *reading) outcome(
	output contract.OutputContract,
	run contract.UUID,
	fired worker.Watchdog,
	exit int,
	interrupted bool,
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	event, ok := r.terminalEvent()
	if ok {
		if event.completed {
			return r.candidate(output), nil
		}
		if failed := classify(event.message); failed != nil {
			return nil, sign(failed, exit, withCode(failed, string(failed.Class), status(failed))...)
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
	// A turn/start the CLI refused ends the process with the message on stderr alone.
	if strings.Contains(strings.ToLower(r.stderr), inputTooLargeCode) {
		failed.ErrorCode = refused()
	}
	return nil, sign(failed, exit, withCode(failed, string(failed.Class))...)
}

func refused() *string {
	code := inputTooLargeCode
	return &code
}

// withCode is a signature's typed details with the failure's error code after them, when it has one.
func withCode(f *contract.EventPayloadStageRunEndedFailure, details ...string) []string {
	if f.ErrorCode != nil {
		details = append(details, *f.ErrorCode)
	}
	return details
}

// candidate is the final agent message read as the stage's result, nil when the turn ended without
// one that is a JSON object: the worker's own check and repair decide then.
func (r *reading) candidate(output contract.OutputContract) *contract.EventPayloadStageRunEndedResult {
	if !r.hasMessage {
		return nil
	}
	body, err := decode.Object([]byte(r.lastMessage))
	if err != nil {
		return nil
	}
	// The route is the status the body states; the contract check refuses one that states none.
	route, _ := body["status"].(string)
	return &contract.EventPayloadStageRunEndedResult{Schema: output, Body: body, RoutingKey: contract.StageOutcome(route)}
}

// classify types a failed turn's message: a usage or rate limit is the limit failure routing moves
// on from (HTTP 429), an expired or refused login the auth failure (HTTP 401 where it says so).
// An input over the CLI's length is a protocol error naming its code. Nil for any other message. No reset time is read from the prose: the protocol states none.
func classify(message string) *contract.EventPayloadStageRunEndedFailure {
	lower := strings.ToLower(message)
	switch {
	case strings.Contains(lower, inputTooLargeCode):
		return &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassProtocolError, ErrorCode: refused()}
	case containsAny(lower, limitMarkers):
		got := 429
		return &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLimit, HTTPStatus: &got}
	case containsAny(lower, authMarkers):
		failed := &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassAuth}
		if strings.Contains(lower, "401") {
			got := 401
			failed.HTTPStatus = &got
		}
		return failed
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
