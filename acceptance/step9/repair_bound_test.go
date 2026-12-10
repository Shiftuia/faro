package step9_test

// The repair turn after an output that breaks a length or size bound of its schema names that bound, so the agent
// can fit it instead of repeating the same result (task 5844; live task 5623 repeated a 500-character overflow of
// test_wrong/test on every try). A violation's record in the repair prompt carries the bound's value next to its path
// and keyword: as a member of the JSON record, or on the record's line.

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/resultschema"
)

// implementV4Result points job at the shipped faro/result.implement.v4, as a start job of dev.repo's implement
// stage carries it.
func implementV4Result(t *testing.T, job *contract.Job) {
	t.Helper()
	const file = "result.implement.v4.json"
	raw, ok := shipped.AllSchemas(t)["schemas/"+file]
	if !ok {
		t.Fatalf("%s is not shipped", file)
	}
	s, err := resultschema.Parse(file, raw)
	must(t, err)
	job.Spec.Agent.Result = contract.AgentSpecResult{ID: s.ID(), SHA256: s.SHA256(), Schema: string(raw), Wire: string(s.Wire())}
}

// implementTestWrong is a faro/result.implement.v4 test_wrong body naming one test, test.
func implementTestWrong(t *testing.T, test string) string {
	t.Helper()
	return string(encode(t, map[string]any{"status": "test_wrong", "title": "Fixture change", "summary": "Tests contradict AC-1.",
		"changes_md": "None.", "checks": []any{}, "question": nil, "rerun": nil, "found": []any{},
		"test_wrong": map[string]any{"tests": []any{map[string]any{"test": test, "reason": "It contradicts AC-1."}},
			"evidence": "fixture_test.go:12: want an error"}}))
}

// namesBound reports whether prompt names the bound of the violation at path for keyword: a JSON object in it with
// that path and keyword and a member whose value is the number bound, or one line holding the path, the keyword and
// bound as a number of its own (no digit right before or after it).
func namesBound(prompt []byte, path, keyword string, bound int) bool {
	for i, ch := range prompt {
		if ch != '{' {
			continue
		}
		var record map[string]any
		if json.NewDecoder(bytes.NewReader(prompt[i:])).Decode(&record) != nil ||
			record["path"] != path || record["keyword"] != keyword {
			continue
		}
		for _, v := range record {
			if n, ok := v.(float64); ok && n == float64(bound) {
				return true
			}
		}
	}
	number := strconv.Itoa(bound)
	for _, line := range strings.Split(string(prompt), "\n") {
		if !strings.Contains(line, `"`+path+`"`) && !strings.Contains(line, " "+path) {
			continue
		}
		if !strings.Contains(line, keyword) {
			continue
		}
		for rest := line; ; {
			at := strings.Index(rest, number)
			if at < 0 {
				break
			}
			before, after := at == 0 || !isDigit(rest[at-1]), at+len(number) == len(rest) || !isDigit(rest[at+len(number)])
			if before && after {
				return true
			}
			rest = rest[at+len(number):]
		}
	}
	return false
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// An output over a schema's maxLength or maxItems gets one repair naming the bound it broke, by path, keyword and
// value; a repair that fits is the run's result.
func TestRepairPromptNamesTheViolatedBound(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		const fits = `{"status":"accepted","label":"ok","reason":"Fine.","tags":["a"],"question":null}`
		for _, tc := range []struct {
			name    string
			schema  func(*testing.T, *contract.Job)
			unfit   string
			repair  string
			path    string
			keyword string
			bound   int
			routing contract.StageOutcome
		}{
			{"a line over its maxLength", triageResult,
				`{"status":"accepted","label":"far too long a label","reason":"Fine.","tags":[],"question":null}`, fits,
				"/label", "maxLength", 8, "accepted"},
			{"a list over its maxItems", triageResult,
				`{"status":"accepted","label":"ok","reason":"Fine.","tags":["a","b","c","d"],"question":null}`, fits,
				"/tags", "maxItems", 3, "accepted"},
			{"task 5623's test name over 500 characters", implementV4Result,
				implementTestWrong(t, "acceptance/step3/fixture_test.go "+strings.Repeat("TestFixture", 50)),
				implementTestWrong(t, "acceptance/step3/fixture_test.go TestFixture"),
				"/test_wrong/tests/0/test", "maxLength", 500, "test_wrong"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				first := withOutput(t, forSession(fixture(t, "structured-ok"), "a1"), tc.unfit)
				second := withOutput(t, forSession(fixture(t, "resume-ok"), "a1"), tc.repair)
				f := fakeClaude(t, replay{stdout: first}, replay{stdout: second})
				cmd, job := jobFixture(t, f, 1)
				tc.schema(t, &job)
				_, state, _ := runWorker(t, f, cmd, job, &unitFake{})

				f.count(t, 2)
				eq(t, "repair invocation kind", exitRecord(t, job).Invocations[1].Kind, contract.InvocationKindRepair)
				prompt := f.call(t, 2, "stdin")
				if !namesBound(prompt, tc.path, tc.keyword, tc.bound) {
					t.Fatalf("the repair prompt does not name %s's %s bound %d:\n%s", tc.path, tc.keyword, tc.bound, prompt)
				}
				eq(t, "terminal state", state.end.State, contract.TerminalStageRunStateSucceeded)
				eq(t, "routing key", state.end.Result.RoutingKey, tc.routing)
			})
		}
	})
}
