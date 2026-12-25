package graph

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func humanWorkType() contract.WorkType {
	act := contract.Key("act")
	done := contract.OutcomeCode("done")
	return contract.WorkType{
		Schema:           "faro.work-type.v2",
		Name:             "owner.action",
		Version:          1,
		Summary:          "human action",
		Intake:           contract.WorkTypeIntake{Repos: []contract.RepoCount{contract.RepoCountZero}, Aliases: []contract.WorkTypeIntakeAliasesElem{}},
		GateKinds:        []contract.GateKind{contract.GateKindAction},
		Entry:            act,
		TerminalOutcomes: []contract.OutcomeCode{done},
		Stages: []contract.WorkTypeStage{
			{
				ID: act, Kind: contract.StageKindHuman, InputFrom: []contract.Key{},
				Human: &contract.StageHuman{Gate: contract.GateKindAction},
			},
		},
		Edges: []contract.Edge{
			{From: act, On: contract.StageOutcomeDone, To: contract.EdgeTo{End: &done}},
		},
	}
}

func TestHumanStageGraphRules(t *testing.T) {
	act := contract.Key("act")
	act2 := contract.Key("act2")
	execStage := contract.Key("execute")
	done := contract.OutcomeCode("done")
	dir := contract.WorkspaceKindDir
	actionGate := contract.GateKindAction
	decGate := contract.GateKindDecision
	failGate := contract.GateKindFailure
	repoID := contract.Key("second-brain")

	execStageDef := func() contract.WorkTypeStage {
		return contract.WorkTypeStage{
			ID: execStage, Kind: contract.StageKindExecute, Capacity: "agent", InputFrom: []contract.Key{},
			Agent: &contract.StageAgent{
				Role: "dev", Permissions: []contract.Permission{contract.PermissionRo},
				Workspace: contract.StageAgentWorkspace{Zero: &dir}, Image: "agent",
				ResultSchema: "faro/result.test.v1", Guidance: "Run.", Params: contract.StageAgentParams{},
			},
		}
	}

	t.Run("valid single human stage", func(t *testing.T) {
		g, err := New(humanWorkType(), nil)
		if err != nil {
			t.Fatalf("valid human graph refused: %v", err)
		}
		if g.Entry() != act {
			t.Fatalf("entry = %q, want %q", g.Entry(), act)
		}
	})

	t.Run("valid human stage via entry_by_tier", func(t *testing.T) {
		d := humanWorkType()
		d.GateKinds = []contract.GateKind{actionGate, decGate}
		d.Stages = append(d.Stages, execStageDef())
		d.Entry = execStage
		d.EntryByTier = contract.WorkTypeEntryByTier{"S": act}
		d.Edges = append(d.Edges,
			contract.Edge{From: execStage, On: contract.StageOutcomeDone, To: contract.EdgeTo{End: &done}},
			contract.Edge{From: execStage, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &decGate}},
		)
		if _, err := New(d, []Result{testResult(true)}); err != nil {
			t.Fatalf("valid entry_by_tier human graph refused: %v", err)
		}
	})

	cases := []struct {
		name    string
		build   func() (contract.WorkType, []Result)
		wantErr bool
	}{
		{"missing human sub-object", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.Stages[0].Human = nil
			return d, nil
		}, true},
		{"human with capacity", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.Stages[0].Capacity = "light"
			return d, nil
		}, true},
		{"human with repo lease", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.Stages[0].RepoLease = &contract.StageRepoLease{From: contract.StageRepoLeaseFromConfig, RepoID: &repoID}
			return d, nil
		}, true},
		{"human with input_from", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.Stages[0].InputFrom = []contract.Key{act}
			return d, nil
		}, true},
		{"human with context_from", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.Stages[0].ContextFrom = []contract.Key{act}
			return d, nil
		}, true},
		{"human gate missing from gate_kinds", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.GateKinds = []contract.GateKind{}
			return d, nil
		}, true},
		{"human gate without advance option", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.GateKinds = []contract.GateKind{failGate}
			d.Stages[0].Human = &contract.StageHuman{Gate: failGate}
			return d, nil
		}, true},
		{"human edge to stage", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.Stages = append(d.Stages, contract.WorkTypeStage{
				ID: act2, Kind: contract.StageKindHuman, InputFrom: []contract.Key{},
				Human: &contract.StageHuman{Gate: actionGate},
			})
			d.Edges = []contract.Edge{
				{From: act, On: contract.StageOutcomeDone, To: contract.EdgeTo{Stage: &act2}},
				{From: act2, On: contract.StageOutcomeDone, To: contract.EdgeTo{End: &done}},
			}
			return d, nil
		}, true},
		{"human edge to gate", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.GateKinds = []contract.GateKind{actionGate, failGate}
			d.Edges = []contract.Edge{{From: act, On: contract.StageOutcomeDone, To: contract.EdgeTo{Gate: &failGate}}}
			return d, nil
		}, true},
		{"execute edge to human stage", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.GateKinds = []contract.GateKind{actionGate, decGate}
			d.Stages = append([]contract.WorkTypeStage{execStageDef()}, d.Stages...)
			d.Entry = execStage
			d.Edges = []contract.Edge{
				{From: execStage, On: contract.StageOutcomeDone, To: contract.EdgeTo{Stage: &act}},
				{From: execStage, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &decGate}},
				{From: act, On: contract.StageOutcomeDone, To: contract.EdgeTo{End: &done}},
			}
			return d, []Result{testResult(true)}
		}, true},
		{"plain edge to action gate", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			d.Stages = []contract.WorkTypeStage{execStageDef()}
			d.Entry = execStage
			d.Edges = []contract.Edge{
				{From: execStage, On: contract.StageOutcomeDone, To: contract.EdgeTo{End: &done}},
				{From: execStage, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &actionGate}},
			}
			return d, []Result{testResult(true)}
		}, true},
		{"execute stage without capacity", func() (contract.WorkType, []Result) {
			d := humanWorkType()
			st := execStageDef()
			st.Capacity = ""
			d.GateKinds = []contract.GateKind{decGate}
			d.Stages = []contract.WorkTypeStage{st}
			d.Entry = execStage
			d.Edges = []contract.Edge{
				{From: execStage, On: contract.StageOutcomeDone, To: contract.EdgeTo{End: &done}},
				{From: execStage, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &decGate}},
			}
			return d, []Result{testResult(true)}
		}, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, res := tc.build()
			_, err := New(d, res)
			if (err != nil) != tc.wantErr {
				t.Fatalf("New() err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
