package task

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// devRepoGraph is the shipped dev.repo declaration's graph, its results' routing keys read from its own edges.
func devRepoGraph(t *testing.T) *graph.Graph {
	t.Helper()
	raw, err := os.ReadFile("../../config/work-types/dev.repo.json")
	if err != nil {
		t.Fatal(err)
	}
	var decl contract.WorkType
	if err := json.Unmarshal(raw, &decl); err != nil {
		t.Fatal(err)
	}
	var results []graph.Result
	for i, s := range decl.Stages {
		if s.Agent == nil {
			continue
		}
		r := graph.Result{
			ID: s.Agent.ResultSchema, SHA256: contract.SHA256(strings.Repeat("a", 63) + string(rune('a'+i))),
			Schema: `{}`, Wire: `{}`, Question: true,
		}
		for _, e := range decl.Edges {
			if e.From == s.ID {
				r.RoutingKeys = append(r.RoutingKeys, e.On)
			}
		}
		for _, rule := range s.Agent.Outcomes {
			for _, m := range rule.RequiredMembers {
				r.Members = append(r.Members, string(m))
			}
		}
		results = append(results, r)
	}
	g, err := graph.New(decl, results)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func returnRun(id string, stage contract.Key, key contract.StageOutcome, commit string) Run {
	rec := contract.StageRunRecord{
		ID: contract.UUID("0193a1b2-0001-7000-8000-" + strings.Repeat(id, 12)), Stage: stage,
		State: contract.StageRunStateSucceeded, RoutingKey: &key,
		ResultSchema: ptr(contract.OutputContract("faro/result.x.v1")),
		Result:       &contract.StageRunRecordResult{"status": string(key), "title": stage},
	}
	if commit != "" {
		rec.Output = &contract.StageOutput{Commit: contract.GitSHA(strings.Repeat(commit, 40))}
	}
	return Run{Record: rec}
}

func testsAnswer(key contract.StageOutcome) contract.EventPayloadStageRunEndedResult {
	body := map[string]any{"status": string(key), "test_right": map[string]any{"reason": "kept"}, "question": nil}
	return contract.EventPayloadStageRunEndedResult{Schema: "faro/result.tests.v1", RoutingKey: key, Body: body}
}

// answerFits is whether res, a result of stage, keeps the rules its outcome has after runs.
func answerFits(g *graph.Graph, runs []Run, stage contract.Key, res contract.EventPayloadStageRunEndedResult) bool {
	def, _ := g.Stage(stage)
	return outcomeFits(g, def, runs, res)
}

func TestTestRightAfterAnEditLeftBehindByAQuestionIsUnfit(t *testing.T) {
	g := devRepoGraph(t)
	opened := []Run{
		returnRun("1", "write_tests", contract.StageOutcomeDone, "a"),
		returnRun("2", "implement", "test_wrong", "b"),
	}
	for name, tc := range map[string]struct {
		edit string
		fits bool
	}{"question without an edit": {"", true}, "question after an edit": {"c", false}} {
		t.Run(name, func(t *testing.T) {
			runs := append(append([]Run{}, opened...), returnRun("3", "write_tests", contract.StageOutcomeBlocked, tc.edit))
			if got := answerFits(g, runs, "write_tests", testsAnswer("test_right")); got != tc.fits {
				t.Fatalf("test_right fits = %v, want %v", got, tc.fits)
			}
		})
	}
}

func TestAnAuthorAfterAQuestionSeesItsQuestionAndTheDispute(t *testing.T) {
	g := devRepoGraph(t)
	wrong := returnRun("2", "implement", "test_wrong", "b")
	(*wrong.Record.Result)["test_wrong"] = map[string]any{"test": "T", "reason": "R", "evidence": "E"}
	asked := returnRun("3", "write_tests", contract.StageOutcomeBlocked, "")
	(*asked.Record.Result)["question"] = map[string]any{"options": []any{map[string]any{"id": "b", "label": "keep the old name"}}}
	resumed := Run{Record: contract.StageRunRecord{ID: "0193a1b2-0001-7000-8000-444444444444", Stage: "write_tests"}}
	gate := contract.GateRecord{
		State: contract.GateStateResolved, StageRunID: ptr(asked.Record.ID), Answer: &contract.Answer{Option: "b"},
	}
	s := State{Runs: []Run{returnRun("1", "write_tests", contract.StageOutcomeDone, "a"), wrong, asked, resumed}, Gates: []contract.GateRecord{gate}}

	in := buildAgentInputs(s, 3, []contract.Key{"write_tests", "implement"}, nil, returnDispute(g, s.Gates, s.Runs, "write_tests"))
	if in.GateAnswer == nil || in.GateAnswer.Option != "b" || in.GateAnswer.Reason != nil {
		t.Fatalf("gate answer = %+v, want the opaque option b without a reason", in.GateAnswer)
	}
	if in.StageResult == nil || in.StageResult.Stage != "write_tests" || in.StageResult.Body["question"] == nil || in.StageResult.Body["test_wrong"] == nil {
		t.Fatalf("stage result = %+v, want the author's question with the dispute alongside", in.StageResult)
	}
	if _, ok := (*asked.Record.Result)["test_wrong"]; ok {
		t.Fatal("the stored question result was mutated")
	}
	if returnDispute(g, s.Gates, s.Runs, "implement") != nil {
		t.Fatal("the implementer's run is shown a dispute")
	}
}

func TestOneMoreTraversalOfAnExhaustedTestWrongEdgeOpensAReturn(t *testing.T) {
	g := devRepoGraph(t)
	first := returnRun("2", "implement", "test_wrong", "b")
	second := returnRun("4", "implement", "test_wrong", "d")
	runs := []Run{
		returnRun("1", "write_tests", contract.StageOutcomeDone, "a"), first,
		returnRun("3", "write_tests", contract.StageOutcomeDone, "c"), second,
	}
	gate := func(option contract.Key, effect contract.GateEffect) []contract.GateRecord {
		return []contract.GateRecord{{
			State: contract.GateStateResolved, StageRunID: ptr(second.Record.ID),
			Options: []contract.Option{{ID: option, Effect: effect}}, Answer: &contract.Answer{Option: option},
		}}
	}
	granted := gate("one_more_traversal", contract.GateEffectEdgeResume)
	declined := gate("retry", contract.GateEffectResume)

	if tr := testReturnOfJob(g, declined, runs, "write_tests"); tr != nil {
		t.Fatalf("a gate answered without one more traversal opened a return: %+v", tr)
	}
	tr := testReturnOfJob(g, granted, runs, "write_tests")
	if tr == nil || tr.Side != contract.TestReturnSideAnswer || tr.FromRun != second.Record.ID {
		t.Fatalf("author job's return = %+v, want the answer side on the second test_wrong", tr)
	}
	if !answerFits(g, runs, "write_tests", testsAnswer("test_right")) {
		t.Fatal("test_right does not answer the granted return")
	}
	if returnDispute(g, granted, runs, "write_tests") == nil {
		t.Fatal("the author's job lacks the dispute")
	}

	answered := append(append([]Run{}, runs...), returnRun("5", "write_tests", contract.StageOutcomeDone, "e"))
	tr = testReturnOfJob(g, granted, answered, "implement")
	if tr == nil || tr.Side != contract.TestReturnSideRerun || tr.FromRun != second.Record.ID {
		t.Fatalf("implementer job's return = %+v, want the rerun side", tr)
	}
}

func TestAnAnswerToAnEdgeGateIsNotTheNextRunsInput(t *testing.T) {
	asked := returnRun("1", "review", contract.StageOutcomeBlocked, "")
	gate := contract.GateRecord{
		State: contract.GateStateResolved, StageRunID: ptr(asked.Record.ID),
		Options: []contract.Option{{ID: "one_more_traversal", Effect: contract.GateEffectEdgeResume}},
		Answer:  &contract.Answer{Option: "one_more_traversal"},
	}
	s := State{Runs: []Run{asked}, Gates: []contract.GateRecord{gate}}
	if in := gateResumeInputs(s, "review"); in.GateAnswer != nil {
		t.Fatalf("created event inputs = %+v, want no gate answer", in)
	}
	s.Gates[0].Options[0].Effect = contract.GateEffectResume
	if in := gateResumeInputs(s, "review"); in.GateAnswer == nil {
		t.Fatal("a resume answer is not inherited by the same stage")
	}
	if in := gateResumeInputs(s, "implement"); in.GateAnswer != nil {
		t.Fatalf("another stage inherited %+v", in)
	}
}
