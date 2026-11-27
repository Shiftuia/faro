package graph

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestGateEdgeRequiresMatchingOutcomeContext(t *testing.T) {
	role := contract.Key("dev")
	deliverTarget := contract.DeliverTargetVault
	dir := contract.WorkspaceKindDir
	execStage := contract.Key("execute")
	delStage := contract.Key("deliver")
	decGate := contract.GateKindDecision
	failGate := contract.GateKindFailure
	delivered := contract.OutcomeCodeDelivered

	baseDecl := func() contract.WorkType {
		return contract.WorkType{
			Schema:           "faro.work-type.v1",
			Name:             "research",
			Version:          1,
			Summary:          "test",
			GateKinds:        []contract.GateKind{decGate, failGate},
			Workspace:        contract.WorkTypeWorkspace{Zero: &dir},
			Entry:            execStage,
			TerminalOutcomes: []contract.OutcomeCode{delivered},
			Stages: []contract.WorkTypeStage{
				{
					ID:              execStage,
					Kind:            contract.StageKindExecute,
					Permissions:     []contract.Permission{contract.PermissionRo},
					Role:            &role,
					ResourceProfile: contract.ResourceClassAgent,
					OutputContract:  contract.OutputContractFaroResultResearchV1,
				},
				{
					ID:              delStage,
					Kind:            contract.StageKindDeliver,
					ResourceProfile: contract.ResourceClassLight,
					OutputContract:  contract.OutputContractFaroDeliveryV1,
					Params:          contract.WorkTypeStageParams{DeliverTarget: &deliverTarget},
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

	if _, err := New(baseDecl()); err != nil {
		t.Fatalf("valid graph rejected: %v", err)
	}

	d1 := baseDecl()
	d1.Edges[1].To.Gate = &failGate
	if _, err := New(d1); err == nil {
		t.Error("accepted execute/blocked -> failure gate edge")
	}

	d2 := baseDecl()
	d2.Edges[3].To.Gate = &decGate
	if _, err := New(d2); err == nil {
		t.Error("accepted deliver/rejected -> decision gate edge")
	}
}
