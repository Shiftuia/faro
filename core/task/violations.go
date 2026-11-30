package task

import (
	"errors"
	"strconv"

	"github.com/Shiftuia/faro/contract"
)

// The rules of a result that no schema keyword names: the characters and length of
// an agent's string, and a question that is there exactly when the run is blocked.
const (
	ruleText     = "agentText"
	ruleQuestion = "questionIffBlocked"
)

// resultError is the rule a result body breaks, and where.
type resultError struct {
	at  contract.EventPayloadStageRunEndedFailureValidatorErrorsElem
	msg string
}

func (e *resultError) Error() string { return e.msg }

func brokenResult(path, keyword, msg string) error {
	return &resultError{
		at:  contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Path: path, Keyword: keyword},
		msg: msg,
	}
}

func itemPath(list string, i int) string { return list + "/" + strconv.Itoa(i) }

// ResultViolations says where a result body breaks the rules of its output
// contract, those its schema does not state included, and nothing for a body that
// follows them. A cancel default of a research question counts only with
// allowFixedAutoDefault, as the stage's declaration says. A refusal that names no
// place is the body's as a whole.
func ResultViolations(
	output contract.OutputContract,
	body map[string]any,
	allowFixedAutoDefault bool,
) []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem {
	err := validateResultBody(output, body, allowFixedAutoDefault)
	if err == nil {
		return nil
	}
	var broken *resultError
	if errors.As(err, &broken) {
		return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{broken.at}
	}
	return []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{{Keyword: "schema"}}
}
