package claudecli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/worker"
)

// knownWindows are the usage windows whose rejection this protocol
// understands. A rejection of any other names no reset it can trust.
var knownWindows = []string{"five_hour", "seven_day"}

// Outcome is what the process came to: the structured candidate of a
// successful turn, a typed failure, or neither for a successful turn that
// carries no structured result. A failure the terminal event states, and a
// success it states, stand whatever ended the process. Without either a
// watchdog that fired names the failure; a process cut short by the
// payload's own end has none, as whatever stopped the payload decides;
// anything else is a protocol error. Exit status and subtype decide nothing.
func (r *Reading) Outcome(
	output contract.OutputContract,
	run contract.UUID,
	fired worker.Watchdog,
	exit int,
	interrupted bool,
) (*contract.EventPayloadStageRunEndedResult, *contract.EventPayloadStageRunEndedFailure) {
	event, ok := r.terminalEvent()
	if ok {
		if r.succeeded(event) {
			if exit != 0 {
				// The CLI's exit status follows its own bookkeeping, not the turn; keep it visible.
				slog.Warn("claude_exit_after_success", "exit_code", exit)
			}
			return candidate(output, event["structured_output"]), nil
		}
		if failed := apiFailure(event); failed != nil {
			failed.Detail = r.reason(event, ok, exit)
			if failed.Class != contract.FailureClassLimit {
				return nil, sign(failed, exit, string(failed.Class), status(failed), code(failed))
			}
			// The reset is the rejected window's, never what a message says.
			if reset, names := r.rejection(); reset != 0 {
				at := instant(reset)
				failed.ResetsAt = &at
				return nil, sign(failed, exit, string(failed.Class), status(failed), names)
			}
		}
	}
	switch fired {
	case worker.WatchdogStall:
		// Each stall is its own incident, so that it follows the retry ladder.
		return nil, sign(&contract.EventPayloadStageRunEndedFailure{
			Class: contract.FailureClassStalled, Detail: worker.ExitDetail("stall watchdog fired"+r.waits.summary(), exit),
		}, exit, string(contract.FailureClassStalled), string(run))
	case worker.WatchdogWall:
		return nil, sign(&contract.EventPayloadStageRunEndedFailure{
			Class: contract.FailureClassBudgetExhausted, Detail: worker.ExitDetail("wall watchdog fired"+r.waits.summary(), exit),
		}, exit, string(contract.FailureClassBudgetExhausted), string(fired))
	case worker.WatchdogExitGrace, "":
		// The grace only follows a terminal event, so there is one nobody knows.
		if interrupted {
			return nil, nil
		}
	}
	failed := &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassProtocolError}
	if ok {
		failed.ErrorCode, failed.HTTPStatus = errorCode(event), httpStatus(event)
	}
	// The reason is no part of the signature: it names the exit status, which the signature leaves out.
	failed.Detail = r.reason(event, ok, exit)
	return nil, sign(failed, exit, string(failed.Class), status(failed), code(failed))
}

// signedOut is the failure of a turn in which a server it reaches with the account's sign-in asked for a new one,
// nil when none did. signIns is the advice by server name.
func (r *Reading) signedOut(signIns map[string]string, exit int) *contract.EventPayloadStageRunEndedFailure {
	for _, server := range r.needsAuth {
		if advice, ok := signIns[server]; ok {
			return sign(&contract.EventPayloadStageRunEndedFailure{
				Class: contract.FailureClassMcpSignedOut, Detail: &advice,
			}, exit, string(contract.FailureClassMcpSignedOut), server)
		}
	}
	return nil
}

// reason says which check of the stream failed, with the exit status, for a reader of the stage run.
func (r *Reading) reason(event map[string]json.RawMessage, decided bool, exit int) *string {
	var check, detail string
	switch {
	case r.foreign:
		check, detail = "foreign_result", "result of another session"
	case r.malformed:
		check, detail = "malformed_result", "result line refused by the strict decoder"
	case !decided:
		check, detail = "no_result", "no result event"
	case string(event["is_error"]) != "false":
		check, detail = "result_error", "last result is an error"
		if got := httpStatus(event); got != nil {
			detail += fmt.Sprintf(" %d", *got)
		}
	default:
		check, detail = "result_not_success", "last result is no clean success"
	}
	return worker.ExitDetail(check+": "+detail, exit)
}

// succeeded reports the one shape of success: an explicit false is_error, no API
// error, the turn not cut short, and a stream that was sound throughout.
func (r *Reading) succeeded(event map[string]json.RawMessage) bool {
	reason := event["terminal_reason"]
	return !r.malformed && string(event["is_error"]) == "false" && absent(event["api_error_status"]) &&
		(absent(reason) || text(reason) == "completed")
}

// candidate is the structured result of a successful turn, nil when it carries
// none that can be read as one object.
func candidate(output contract.OutputContract, raw json.RawMessage) *contract.EventPayloadStageRunEndedResult {
	body, err := decode.Object(raw)
	if err != nil {
		return nil
	}
	// The route is the status the body states; the contract check refuses one that
	// states none.
	route, _ := body["status"].(string)
	return &contract.EventPayloadStageRunEndedResult{
		Schema: output, Body: body, RoutingKey: contract.StageOutcome(route),
	}
}

// apiFailure is the failure of a terminal event that states an API error of a
// status the runner knows, nil for any other shape. A limit still needs the
// reset of its window.
func apiFailure(event map[string]json.RawMessage) *contract.EventPayloadStageRunEndedFailure {
	got := httpStatus(event)
	if string(event["is_error"]) != "true" || text(event["terminal_reason"]) != "api_error" || got == nil {
		return nil
	}
	var class contract.FailureClass
	switch *got {
	case 401, 403:
		class = contract.FailureClassAuth
	case 429:
		class = contract.FailureClassLimit
	default:
		return nil
	}
	return &contract.EventPayloadStageRunEndedFailure{Class: class, HTTPStatus: got, ErrorCode: errorCode(event)}
}

// rejection is the reset to wait for, the latest among the windows that rejected
// the turn, and the names of those windows. It is zero without one, and when any
// of them is unknown or names no reset, which leaves nothing to trust.
func (r *Reading) rejection() (int64, string) {
	var reset int64
	var names []string
	for _, name := range slices.Sorted(maps.Keys(r.limits)) {
		state := r.limits[name]
		if state.status != "rejected" {
			continue
		}
		if state.reset == 0 || !slices.Contains(knownWindows, name) {
			return 0, ""
		}
		reset = max(reset, state.reset)
		names = append(names, name)
	}
	return reset, strings.Join(names, ",")
}

func httpStatus(event map[string]json.RawMessage) *int {
	n, err := strconv.Atoi(string(event["api_error_status"]))
	if err != nil || n < 100 || n > 599 {
		return nil
	}
	return &n
}

// errorCode is the most specific error type the terminal event names.
func errorCode(event map[string]json.RawMessage) *string {
	for _, member := range []string{"api_error_code", "api_error", "api_error_type"} {
		if value := text(event[member]); worker.Printable(value, 64) {
			return &value
		}
	}
	return nil
}

func status(f *contract.EventPayloadStageRunEndedFailure) string {
	if f.HTTPStatus == nil {
		return ""
	}
	return strconv.Itoa(*f.HTTPStatus)
}

func code(f *contract.EventPayloadStageRunEndedFailure) string {
	if f.ErrorCode == nil {
		return ""
	}
	return *f.ErrorCode
}

// sign completes a failure: the exit status, and a signature over typed details
// alone, which the same-failure breaker compares.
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
