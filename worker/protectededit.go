package worker

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// protectedEditOf is faro's faro/result.protected-edit.v1 for the protected edits the harvest left out of res's tree
// (task 20166): res the agent's own result, kept verbatim as the result member, the edits' paths and their diff the
// evidence, cut to the schema's bound. Its routing key is the outcome the rule of res's outcome returns. It reports
// false when the result does not decode as the schema (a path or a count outside its bounds), so the harvest refuses
// the edits instead.
func protectedEditOf(job contract.Job, res *contract.EventPayloadStageRunEndedResult, out *harvest.Output) (*contract.EventPayloadStageRunEndedResult, bool) {
	to := job.Spec.Agent.Outcomes[string(res.RoutingKey)].ProtectedEdit
	if to == nil {
		return nil, false
	}
	diff := plain(out.Dropped.Diff)
	truncated := utf8.RuneCountInString(diff) > maxProtectedDiffRunes
	if truncated {
		diff = string([]rune(diff)[:maxProtectedDiffRunes])
	}
	paths := make([]any, len(out.Dropped.Paths))
	for i, p := range out.Dropped.Paths {
		paths[i] = p
	}
	converted := *res
	converted.Schema, converted.RoutingKey = contract.OutputContractFaroResultProtectedEditV1, *to
	converted.Body = contract.EventPayloadStageRunEndedResultBody{
		"status": string(*to), "outcome": string(res.RoutingKey), "result": map[string]any(res.Body),
		"paths": paths, "diff": diff, "truncated": truncated,
	}
	return &converted, len(schemaViolations(job, converted)) == 0
}

// maxProtectedDiffRunes is faro/result.protected-edit.v1's bound on its diff.
const maxProtectedDiffRunes = 16384

// plain is s as agent text (X-7): each invalid UTF-8 sequence and each control rune but tab and newline replaced by
// U+FFFD, since a diff may hold any bytes.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r < 0x20 && !slices.Contains([]rune{'\t', '\n'}, r)) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(s, "�"))
}
