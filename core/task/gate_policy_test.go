package task

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// withDecisionPolicy stands a regenerated decision row of gate.v1 x-faro-gate-kinds in for the shipped one: the
// table core reads through gateKindTable and the envelope validator's reserved and auto-default ids, which
// contractgen derives from the same row (TestReservedIDsFollowTheDecisionPolicy there).
func withDecisionPolicy(t *testing.T, decision contract.GateKindSpec, reserved, autoDefault []string) {
	t.Helper()
	table, oldReserved, oldAuto := gateKindTable, envelopeReservedDecisionOptionIDs, envelopeDecisionAutoDefaultIDs
	t.Cleanup(func() {
		gateKindTable, envelopeReservedDecisionOptionIDs, envelopeDecisionAutoDefaultIDs = table, oldReserved, oldAuto
	})
	gateKindTable = func(kind contract.GateKind) (contract.GateKindSpec, bool) {
		if kind == contract.GateKindDecision {
			return decision, true
		}
		return table(kind)
	}
	envelopeReservedDecisionOptionIDs, envelopeDecisionAutoDefaultIDs = reserved, autoDefault
}

func blockedQuestion(def string, options ...[2]string) contract.EventPayloadStageRunEndedResultBody {
	opts := make([]any, 0, len(options))
	for _, o := range options {
		opts = append(opts, map[string]any{"id": o[0], "label": o[1]})
	}
	return contract.EventPayloadStageRunEndedResultBody{
		"status":   "blocked",
		"question": map[string]any{"text": "Continue the research?", "options": opts, "default_option": def},
	}
}

func optionEffects(opts []contract.Option) map[contract.Key]contract.GateEffect {
	out := map[contract.Key]contract.GateEffect{}
	for _, o := range opts {
		out[o.ID] = o.Effect
	}
	return out
}

// A decision row with agent_default false makes core offer the table's fixed options and default in place of the
// agent's, and that stopping default may apply by itself at the gate's deadline (INV-15).
func TestDecisionUsesRegeneratedFixedPolicy(t *testing.T) {
	stop := contract.GateKindOptionSpec{ID: "cancel", Label: "Stop this task", Effect: contract.GateEffectCancel}
	withDecisionPolicy(t, contract.GateKindSpec{
		Kind: contract.GateKindDecision, DefaultOption: "cancel", FixedOptions: []contract.GateKindOptionSpec{stop},
	}, []string{"cancel"}, []string{"cancel"})

	text, opts, def, ok := parseEnvelopeQuestion(blockedQuestion("cancel", [2]string{"go", "Go"}), true)
	want := []contract.Option{{ID: stop.ID, Label: stop.Label, Effect: stop.Effect}}
	if !ok || text != "Continue the research?" || def != "cancel" || !slices.Equal(opts, want) {
		t.Fatalf("fixed decision policy: ok %v, options %+v, default %q; want the table's %+v and default cancel",
			ok, opts, def, want)
	}
	if !isAutoApplicableDefault(contract.GateKindDecision, opts, def) {
		t.Error("the fixed stopping default of a regenerated decision policy cannot apply by itself at its deadline")
	}
}

// Renaming the decision's one fixed option in gate.v1 moves core's reserved id with it: the new id is refused as
// an agent option, and the old one becomes an ordinary agent option that resumes.
func TestResearchReservedIDsFollowRegeneratedPolicy(t *testing.T) {
	const reserved = "stop-research"
	withDecisionPolicy(t, contract.GateKindSpec{
		Kind: contract.GateKindDecision, AgentDefault: true, AgentOptionEffect: contract.GateEffectResume,
		FixedOptions: []contract.GateKindOptionSpec{{ID: reserved, Label: "Cancel", Effect: contract.GateEffectCancel}},
	}, []string{reserved}, []string{})

	_, opts, def, ok := parseEnvelopeQuestion(blockedQuestion("go", [2]string{"go", "Go"}, [2]string{"cancel", "Alternative"}), true)
	effects := optionEffects(opts)
	if !ok || def != "go" || effects["cancel"] != contract.GateEffectResume || effects[reserved] != contract.GateEffectCancel {
		t.Fatalf("the old fixed id must be an agent option beside the renamed fixed one: ok %v, options %+v", ok, opts)
	}
	if _, _, _, ok := parseEnvelopeQuestion(blockedQuestion("go", [2]string{"go", "Go"}, [2]string{reserved, "Alternative"}), true); ok {
		t.Errorf("an agent option named the renamed reserved id %q and core accepted it", reserved)
	}
}
