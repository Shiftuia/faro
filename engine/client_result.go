package engine

import (
	"encoding/json"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/resultschema"
)

// Bounds of a task's input files (task-spec.v1 inputs): the per-file and per-entry-count bounds are the schema's,
// the total and the names are semantic rules.
const (
	maxInputBytes = 25 << 20
	maxNameBytes  = 128
)

// InputsRefusal checks a spec's input manifest against the semantic rules of task-spec.v1: names of ASCII
// letters, digits, '.', '-' and '_' not starting with '.', each once, 25 MiB together. It reads the spec alone, so
// the API runs it before it streams one byte of a file to disk.
func InputsRefusal(spec contract.TaskSpec) *Refusal {
	var details []contract.ErrorDetailsElem
	seen := make(map[contract.InputName]bool, len(spec.Inputs))
	total := 0
	for i, in := range spec.Inputs {
		at := "/inputs/" + strconv.Itoa(i)
		switch {
		case !validInputName(string(in.Name)):
			details = append(details, contract.ErrorDetailsElem{Path: at + "/name", Keyword: "format",
				Message: "an input name holds ASCII letters, digits, '.', '-' and '_' and does not start with '.'"})
		case seen[in.Name]:
			details = append(details, contract.ErrorDetailsElem{Path: at + "/name", Keyword: "uniqueItems",
				Message: "an input name is listed twice"})
		}
		seen[in.Name] = true
		total += in.SizeBytes
	}
	if total > maxInputBytes {
		details = append(details, contract.ErrorDetailsElem{Path: "/inputs", Keyword: "maxTotalBytes",
			Message: "input files hold at most 25 MiB together"})
	}
	if len(details) == 0 {
		return nil
	}
	r := refuse(contract.ErrorCodeSchemaInvalid, details[0].Message)
	r.Details = details
	return r
}

func validInputName(name string) bool {
	if name == "" || len(name) > maxNameBytes || name[0] == '.' {
		return false
	}
	for i := range len(name) {
		switch c := name[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// refuseClientResult applies the declaration's client_result intake rule to a spec: inputs, mcp_servers and a
// result_schema only where the work type takes a client result, and there the schema is required and must fit the agent keyword
// profile and its size bound.
func refuseClientResult(spec contract.TaskSpec, decl contract.WorkType) *Refusal {
	if !decl.Intake.ClientResult {
		if spec.ResultSchema != nil || len(spec.Inputs) > 0 || len(spec.McpServers) > 0 {
			return refuse(contract.ErrorCodeOptionNotAllowed, "this work type takes no inputs, result_schema or mcp_servers")
		}
		return nil
	}
	if refusal := InputsRefusal(spec); refusal != nil {
		return refusal
	}
	if refusal := mcpServersRefusal(spec); refusal != nil {
		return refusal
	}
	unfit := func(keyword, detail string) *Refusal {
		r := refuse(contract.ErrorCodeResultSchemaInvalid, detail)
		r.Details = []contract.ErrorDetailsElem{{Path: "/result_schema", Keyword: keyword, Message: detail}}
		return r
	}
	if spec.ResultSchema == nil {
		return unfit("required", "a result_schema is required")
	}
	canonical, err := resultschema.CanonicalClientSchema(spec.ResultSchema)
	switch {
	case err != nil:
		return unfit("format", "the result_schema is not canonicalisable JSON")
	case len(canonical) > resultschema.MaxClientSchemaBytes:
		return unfit("maxLength", "the result_schema holds at most 64 KiB in RFC 8785 form")
	}
	raw, err := json.Marshal(spec.ResultSchema)
	if err != nil {
		return unfit("format", "the result_schema is not JSON")
	}
	if _, err := resultschema.CheckClientSchema(raw); err != nil {
		return unfit("profile", err.Error())
	}
	return nil
}
