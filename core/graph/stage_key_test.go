package graph

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// declWithStage is a two-stage declaration whose first stage is named id, wherever a stage key appears: the entry,
// the second stage's input_from and both ends of the edges.
func declWithStage(id contract.Key) contract.WorkType {
	dir, delivered := contract.WorkspaceKindDir, contract.OutcomeCodeDelivered
	decision, failure := contract.GateKindDecision, contract.GateKindFailure
	deliver, repo := contract.Key("deliver"), contract.Key("second-brain")
	return contract.WorkType{
		Schema: "faro.work-type.v2", Name: "research", Version: 1, Summary: "test",
		Intake:    contract.WorkTypeIntake{Repos: []contract.RepoCount{contract.RepoCountZero}, Aliases: []contract.WorkTypeIntakeAliasesElem{}},
		GateKinds: []contract.GateKind{decision, failure}, Entry: id, TerminalOutcomes: []contract.OutcomeCode{delivered},
		Stages: []contract.WorkTypeStage{
			{ID: id, Kind: contract.StageKindExecute, Capacity: "agent", InputFrom: []contract.Key{},
				Agent: &contract.StageAgent{Role: "dev", Permissions: []contract.Permission{contract.PermissionRo},
					Workspace: contract.StageAgentWorkspace{Zero: &dir}, Image: "agent", ResultSchema: "faro/result.test.v1",
					Guidance: "Test the stage.", Params: contract.StageAgentParams{}}},
			{ID: deliver, Kind: contract.StageKindDeliver, Capacity: "light", InputFrom: []contract.Key{id},
				RepoLease: &contract.StageRepoLease{From: contract.StageRepoLeaseFromConfig, RepoID: &repo},
				Deliver:   &contract.StageDeliver{Target: "vault", Params: contract.StageDeliverParams{}}},
		},
		Edges: []contract.Edge{
			{From: id, On: contract.StageOutcomeDone, To: contract.EdgeTo{Stage: &deliver}},
			{From: id, On: contract.StageOutcomeBlocked, To: contract.EdgeTo{Gate: &decision}},
			{From: deliver, On: contract.StageOutcomeDelivered, To: contract.EdgeTo{End: &delivered}},
			{From: deliver, On: contract.StageOutcomeRejected, To: contract.EdgeTo{Gate: &failure}},
		},
	}
}

// A stage id follows common.v1's key rule: 1..64 characters, counted as runes, with no ASCII whitespace or control
// byte; a fully connected graph naming any other id is refused.
func TestStageIDsFollowTheCommonKeyRule(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		valid    bool
	}{
		{"punctuation", "stage.v1_x-y", true},
		{"one character", "д", true},
		{"64 characters", strings.Repeat("д", 64), true},
		{"empty", "", false},
		{"65 characters", strings.Repeat("д", 65), false},
		{"inner space", "ex ec", false},
		{"leading space", " exec", false},
		{"tab", "ex\tec", false},
		{"newline", "ex\nec", false},
		{"NUL", "ex\x00ec", false},
		{"DEL", "ex\x7fec", false},
	} {
		g, err := New(declWithStage(contract.Key(tc.id)), []Result{testResult(true)})
		switch {
		case tc.valid && err != nil:
			t.Errorf("%s: a valid stage id refused: %v", tc.name, err)
		case tc.valid:
			if stage, ok := g.Stage(contract.Key(tc.id)); !ok || stage.ID != contract.Key(tc.id) {
				t.Errorf("%s: the graph lost stage %q", tc.name, tc.id)
			}
		case err == nil:
			t.Errorf("%s: stage id %q accepted", tc.name, tc.id)
		}
	}
}
