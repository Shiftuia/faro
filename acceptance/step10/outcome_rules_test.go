package step10_test

// declared-stage-outcomes through the writer, the dispatcher, the container worker and its harvest on local Git: the
// worker judges a result by the rules its job carries and nothing else, so outcome names no shipped declaration has
// get their declared tree policy, and a member a rule requires is refused naming it. One flow per rule family: the
// variants are unit tests of the deciding package (core/outcomerule, acceptance/harvest, worker's testreturn_test.go).
//
// The worker judges a result by `job.Spec.Agent.Outcomes` alone (validator errors `{/<member>, required}`) and applies a
// probe outcome's tree policy; `returnFlow.declaration` and `.schemas` swap in a probe declaration.

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// runFailure is the failure run's exit.json reports.
func runFailure(t *testing.T, out returnOutcome, run contract.StageRunRecord) *contract.EventPayloadStageRunEndedFailure {
	t.Helper()
	var exit struct {
		Failure *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	}
	must(t, json.Unmarshal(read(t, filepath.Join(string(out.jobs[run.ID].Paths.RunDir), "exit.json")), &exit))
	if exit.Failure == nil {
		t.Fatalf("%s's exit.json reports no failure", run.Stage)
	}
	return exit.Failure
}

// implementSchemaWith is dev.repo v8's implement schema under id after edit changes its JSON, as schemas/<file>.
func implementSchemaWith(t *testing.T, id string, edit func(schema map[string]any)) map[string][]byte {
	t.Helper()
	all := shipped.AllSchemas(t)
	var schema map[string]any
	must(t, json.Unmarshal(shipped.ResultSchemaFile(t, implSchemaFile), &schema))
	schema["$id"] = id
	edit(schema)
	raw, err := json.Marshal(schema)
	must(t, err)
	return map[string][]byte{testsSchemaFile: all[testsSchemaFile],
		"schemas/" + strings.TrimPrefix(id, "faro/") + ".json": raw}
}

// probeDeclaration is returnDeclaration whose implement names the result schema id, after edit changes the document.
func probeDeclaration(t *testing.T, id string, edit func(d map[string]any)) []byte {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(returnDeclaration(t), &d))
	d["stages"].([]any)[1].(map[string]any)["agent"].(map[string]any)["result_schema"] = id
	if edit != nil {
		edit(d)
	}
	raw, err := json.Marshal(d)
	must(t, err)
	return raw
}

// A member a rule requires is refused null: the test author's no_tests without its reasons ends failed(invalid_output)
// before any harvest write, the run's validator errors naming the member's pointer with keyword required, which the
// ladder's one retry (task 8796) reads in its job. core/outcomerule pins the forbidden and not-allowed cases.
func TestARequiredMemberIsCheckedByItsOutcome(t *testing.T) {
	t.Parallel()
	const pointer, keyword = "/no_tests", "required"
	step := agentStep{"write_tests", unchanged, map[string]any{"status": "no_tests", "no_tests": nil}}
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, steps: []agentStep{step, step}})
		runs := wantStages(t, out.detail, "write_tests", "write_tests")
		if r := runs[0]; r.State != contract.StageRunStateFailed ||
			optional(r.FailureClass) != string(contract.FailureClassInvalidOutput) || r.Output != nil {
			t.Fatalf("write_tests %s(%s) with output %v, want failed(invalid_output) with none", r.State,
				optional(r.FailureClass), r.Output)
		}
		equal(t, "the refused run's out ref", refIn(t, repo.Path, outRefOf(runs[0].ID)), "")
		// The retry's own end is not pinned: its repair resumes a session this fake keeps no transcript of.
		wantRetryNamed(t, out.jobs, runs[0], runs[1], contract.FailureClassInvalidOutput, pointer, keyword)
		failure := runFailure(t, out, runs[0])
		if !slices.ContainsFunc(failure.ValidatorErrors, func(e contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) bool {
			return e.Path == pointer && e.Keyword == keyword
		}) {
			t.Errorf("validator errors %+v, want %s with keyword %s", failure.ValidatorErrors, pointer, keyword)
		}
	})
}

// The worker applies the rules its job carries, whatever the outcomes are called: in a declaration whose implement
// may end adopt (an empty commit when unchanged), an outcome no shipped declaration has, an unchanged adopt records an
// empty commit on the tests that the check passes on (acceptance/harvest pins every tree policy over a changed and an
// unchanged tree).
func TestTheWorkerAppliesTheJobsRulesWithoutTheDeclaration(t *testing.T) {
	t.Parallel()
	const id = "faro/result.implement-probe.v1"
	schemas := implementSchemaWith(t, id, func(schema map[string]any) {
		status := schema["properties"].(map[string]any)["status"].(map[string]any)
		status["enum"] = append(status["enum"].([]any), "adopt")
	})
	raw := probeDeclaration(t, id, func(d map[string]any) {
		a := d["stages"].([]any)[1].(map[string]any)["agent"].(map[string]any)
		rules, _ := a["outcomes"].(map[string]any)
		if rules == nil {
			rules = map[string]any{}
			a["outcomes"] = rules
		}
		rules["adopt"] = map[string]any{"tree_policy": "empty_commit"}
		toCheck := map[string]any{"stage": "check", "gate": nil, "end": nil}
		d["edges"] = append(d["edges"].([]any), map[string]any{"from": "implement", "on": "adopt", "to": toCheck})
	})
	tests := agentStep{"write_tests", editFiles(map[string]string{fixtureTest: "want 1\n"}), nil}
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runReturnFlow(t, f, returnFlow{repo: repo, declaration: raw, schemas: schemas, steps: []agentStep{tests,
			{"implement", unchanged, map[string]any{"status": "adopt"}}}})
		runs := wantStages(t, out.detail, "write_tests", "implement", "check")
		if k := runs[1].RoutingKey; k == nil || *k != "adopt" {
			t.Fatalf("implement ended on %v, want adopt", k)
		}
		commit := wantEmptyCommit(t, repo, runs[1], runs[0].Output.Commit)
		wantChecked(t, out, runs[2], runs[1].ID, commit)
	})
}
