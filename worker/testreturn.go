package worker

import (
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// The bounds of the implement result's test_wrong member (result.implement.v4), which a converted return must fit.
const (
	returnMaxTests    = 50
	returnTestRunes   = 500
	returnReasonRunes = 4000
	returnEvidence    = 32000
	// legacyEvidence is the evidence bound of result.implement.v1 to v3, whose test_wrong holds one test.
	legacyEvidence = 16000
)

// testWrongOf is res turned into the implementer's test_wrong return for the protected edits the harvest left out
// of its tree (task 6162): the edits' diff is the evidence, the implementer's summary the reason for each test, and a
// test_wrong the implementer already ended keeps its own tests and evidence with the diff added. It reports false
// when the result is no done or test_wrong, or when no shape of the member fits the job's schema (v6 and earlier
// hold one test, reason and evidence), so the harvest refuses the edits as before.
func testWrongOf(job contract.Job, res *contract.EventPayloadStageRunEndedResult, dropped *harvest.Dropped) (*contract.EventPayloadStageRunEndedResult, bool) {
	if res.RoutingKey != contract.StageOutcomeDone && res.RoutingKey != testWrong {
		return nil, false
	}
	own, _ := res.Body["test_wrong"].(map[string]any)
	summary, _ := res.Body["summary"].(string)
	reason := plain(clip("The implementer edited this protected test rather than ending test_wrong: "+summary, returnReasonRunes), false)
	var tests []any
	evidence := "Protected diff the implementer made, left out of its commit:\n" + dropped.Diff
	if own != nil {
		ownTests, _ := own["tests"].([]any)
		tests = slices.Clone(ownTests)
		if old, _ := own["evidence"].(string); old != "" {
			evidence = old + "\n\n" + evidence
		}
	}
	for _, p := range dropped.Paths[:min(len(dropped.Paths), max(returnMaxTests-len(tests), 0))] {
		tests = append(tests, map[string]any{"test": plain(clip(p, returnTestRunes), true), "reason": reason})
	}
	full := plain(clip(evidence, returnEvidence), false)
	shapes := []map[string]any{{"tests": tests, "evidence": full}}
	if len(tests) > 0 {
		first, _ := tests[0].(map[string]any)
		legacy := map[string]any{"test": first["test"], "reason": first["reason"], "evidence": plain(clip(evidence, legacyEvidence), false)}
		if own != nil && own["tests"] == nil {
			// An implementer on v1 to v3 ended test_wrong itself: its own test and reason stay.
			for _, k := range []string{"test", "reason"} {
				if v, _ := own[k].(string); v != "" {
					legacy[k] = v
				}
			}
		}
		shapes = append(shapes, legacy)
	}
	for _, shape := range shapes {
		out := *res
		out.RoutingKey = testWrong
		out.Body = maps.Clone(res.Body)
		out.Body["status"], out.Body["test_wrong"] = string(testWrong), shape
		if len(schemaViolations(job, out)) == 0 {
			return &out, true
		}
	}
	return nil, false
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
