package worker

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// protectedReturnOf is res turned into the return its outcome's rule names for the protected edits the harvest left
// out of its tree (task 6162): the edits' diff is the evidence, the run's summary the reason for each test, and a
// result that already ended on the return keeps its own tests and evidence with the diff added. A run that ended on
// another outcome keeps its code as its output and says so in the evidence, since nothing reviews it before the next
// run starts from it. It reports false when the rule returns nothing or when the shape of the return's member does
// not fit the job's schema (one test, reason and evidence only, say), so the harvest refuses the edits instead. The
// member is the one the return's own rule requires, its bounds the schema's.
func protectedReturnOf(job contract.Job, res *contract.EventPayloadStageRunEndedResult, out *harvest.Output) (*contract.EventPayloadStageRunEndedResult, bool) {
	rules := job.Spec.Agent.Outcomes
	to := rules[string(res.RoutingKey)].ProtectedEdit
	if to == nil || len(rules[string(*to)].RequiredMembers) != 1 {
		return nil, false
	}
	member := rules[string(*to)].RequiredMembers[0]
	sch, err := agentSchema(job.Spec.Agent)
	if err != nil {
		return nil, false
	}
	bound := func(path, keyword string) int {
		if n, ok := sch.Bound("/"+member+path, keyword); ok {
			return n
		}
		return math.MaxInt
	}
	own, _ := res.Body[member].(map[string]any)
	summary, _ := res.Body["summary"].(string)
	reason := plain(clip("The implementer edited this protected test rather than ending "+string(*to)+": "+summary,
		bound("/tests/0/reason", "maxLength")), false)
	var tests []any
	var head string
	if res.RoutingKey != *to {
		head = fmt.Sprintf("The run ended %s, not %s.", res.RoutingKey, *to)
		if len(out.Changed) > 0 {
			head += " Its code stays in the run's output, unreviewed: " + strings.Join(out.Changed, ", ") + "."
		}
		head += "\n"
	}
	evidence := head + "Protected diff the implementer made, left out of its commit:\n" + out.Dropped.Diff
	if own != nil {
		ownTests, _ := own["tests"].([]any)
		tests = slices.Clone(ownTests)
		if old, _ := own["evidence"].(string); old != "" {
			evidence = old + "\n\n" + evidence
		}
	}
	room := max(bound("/tests", "maxItems")-len(tests), 0)
	for _, p := range out.Dropped.Paths[:min(len(out.Dropped.Paths), room)] {
		tests = append(tests, map[string]any{"test": plain(clip(p, bound("/tests/0/test", "maxLength")), true), "reason": reason})
	}
	converted := *res
	converted.RoutingKey = *to
	converted.Body = maps.Clone(res.Body)
	converted.Body["status"] = string(*to)
	converted.Body[member] = map[string]any{"tests": tests, "evidence": plain(clip(evidence, bound("/evidence", "maxLength")), false)}
	return &converted, len(schemaViolations(job, converted)) == 0
}

// clip is s cut to n runes.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// plain is s as agent text (X-7), each rune the rule refuses replaced by U+FFFD: a diff may hold any bytes.
// line also refuses tab, newline and carriage return.
func plain(s string, line bool) string {
	return strings.Map(func(r rune) rune {
		bad := r == 0x7f || (r >= 0x80 && r <= 0x9f) || (r < 0x20 && (line || !slices.Contains([]rune{'\t', '\n', '\r'}, r)))
		if bad {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(s, "�"))
}
