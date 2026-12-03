package graph

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// testResult is a result schema an execute stage names: its routing keys and whether it carries the envelope
// question are all the graph reads of it.
func testResult(question bool) Result {
	return Result{
		ID: "faro/result.test.v1", SHA256: contract.SHA256("eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"),
		Schema: `{}`, Wire: `{}`, RoutingKeys: []contract.StageOutcome{contract.StageOutcomeDone, contract.StageOutcomeBlocked},
		Question: question,
	}
}

func TestGateEdgeRequiresMatchingOutcomeContext(t *testing.T) {
	role := contract.Key("dev")
	deliverTarget, deliverRepo := contract.Key("vault"), contract.Key("second-brain")
	dir := contract.WorkspaceKindDir
	execStage := contract.Key("execute")
	delStage := contract.Key("deliver")
	decGate := contract.GateKindDecision
	failGate := contract.GateKindFailure
	delivered := contract.OutcomeCodeDelivered

	baseDecl := func() contract.WorkType {
		return contract.WorkType{
			Schema:           "faro.work-type.v2",
			Name:             "research",
			Version:          1,
			Summary:          "test",
			Intake:           contract.WorkTypeIntake{Repos: []contract.RepoCount{contract.RepoCountZero}, Aliases: []contract.WorkTypeIntakeAliasesElem{}},
			GateKinds:        []contract.GateKind{decGate, failGate},
			Entry:            execStage,
			TerminalOutcomes: []contract.OutcomeCode{delivered},
			Stages: []contract.WorkTypeStage{
				{
					ID: execStage, Kind: contract.StageKindExecute, Capacity: "agent", InputFrom: []contract.Key{},
					Agent: &contract.StageAgent{
						Role: role, Permissions: []contract.Permission{contract.PermissionRo},
						Workspace: contract.StageAgentWorkspace{Zero: &dir}, Image: "agent",
						ResultSchema: "faro/result.test.v1", Guidance: "Test the stage.", Params: contract.StageAgentParams{},
					},
				},
				{
					ID: delStage, Kind: contract.StageKindDeliver, Capacity: "light",
					RepoLease: &contract.StageRepoLease{From: contract.StageRepoLeaseFromConfig, RepoID: &deliverRepo},
					InputFrom: []contract.Key{execStage},
					Deliver:   &contract.StageDeliver{Target: deliverTarget, Params: contract.StageDeliverParams{}},
				},
			},
			Edges: []contract.Edge{
				{From: execStage, On: contract.StageOutcomeDone, To: contract.EdgeTo{Stage: &delStage}},
				{From: execStage, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &decGate}},
				{From: delStage, On: contract.StageOutcomeDelivered, To: contract.EdgeTo{End: &delivered}},
				{From: delStage, On: contract.StageOutcomeRejected, To: contract.EdgeTo{Gate: &failGate}},
			},
		}
	}

	results := []Result{testResult(true)}
	if _, err := New(baseDecl(), results); err != nil {
		t.Fatalf("valid graph rejected: %v", err)
	}
	if _, err := New(baseDecl(), []Result{testResult(false)}); err == nil {
		t.Error("accepted a decision gate edge from a result schema without the envelope question")
	}
	if _, err := New(baseDecl(), nil); err == nil {
		t.Error("accepted an execute stage whose result schema is not loaded")
	}

	d1 := baseDecl()
	d1.Edges[1].To.Gate = &failGate
	if _, err := New(d1, results); err == nil {
		t.Error("accepted execute/blocked -> failure gate edge")
	}

	d2 := baseDecl()
	d2.Edges[3].To.Gate = &decGate
	if _, err := New(d2, results); err == nil {
		t.Error("accepted deliver/rejected -> decision gate edge")
	}

	// Invalid common.v1 keys must fail even when every reference is consistent.
	for _, bad := range []contract.Key{"ex ec", " exec", "exec\t", "exec\n", "ex\x00ec", "ex\x7fec"} {
		d := baseDecl()
		d.Entry = bad
		d.Stages[0].ID = bad
		d.Edges[0].From = bad
		d.Edges[1].From = bad
		if _, err := New(d, results); err == nil {
			t.Errorf("New accepted invalid stage key %q", bad)
		}
	}
}
