package task

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// A decision gate offers the agent's options as asked, each with the table's agent effect, then the decision row's
// fixed options with the table's labels and effects but the owner's resume option, which only a protected_edit gate offers, and
// the agent's default; values at their bounds pass unchanged.
func TestADecisionGateOffersTheAgentsOptionsThenTheTablesFixedOnes(t *testing.T) {
	spec, ok := contract.GateKindTable(contract.GateKindDecision)
	if !ok || !spec.AgentDefault {
		t.Fatalf("the shipped decision row %+v takes no agent options; adapt the test", spec)
	}
	text, id, label := strings.Repeat("q", 4000), strings.Repeat("i", 64), strings.Repeat("l", 200)
	body := blockedQuestion(id, [2]string{id, label}, [2]string{"b", "B"})
	body["question"].(map[string]any)["text"] = text
	want := []contract.Option{
		{ID: contract.Key(id), Label: contract.Label(label), Effect: spec.AgentOptionEffect},
		{ID: "b", Label: "B", Effect: spec.AgentOptionEffect},
	}
	for _, fo := range spec.FixedOptions {
		if fo.Effect == contract.GateEffectCancel {
			want = append(want, contract.Option{ID: fo.ID, Label: fo.Label, Effect: fo.Effect})
		}
	}
	got, opts, def, ok := parseEnvelopeQuestion(body, false)
	if !ok || got != text || def != contract.Key(id) || !slices.Equal(opts, want) {
		t.Fatalf("question accepted %v, text kept %v, default %q, options %+v; want %+v", ok, got == text, def, opts, want)
	}
}

// Every option id of a decision question is a key unique within it: a repeated id, or whitespace or a control
// character in any option's id, makes the question unfit.
func TestDecisionQuestionOptionIDsAreUniqueKeys(t *testing.T) {
	for name, body := range map[string]map[string]any{
		"repeated id":            blockedQuestion("a", [2]string{"a", "A"}, [2]string{"a", "B"}),
		"bad id after a good id": blockedQuestion("ok", [2]string{"ok", "OK"}, [2]string{"not ok", "No"}),
		"leading space":          blockedQuestion(" a", [2]string{" a", "A"}),
		"trailing space":         blockedQuestion("a ", [2]string{"a ", "A"}),
		"vertical tab":           blockedQuestion("a\vb", [2]string{"a\vb", "A"}),
		"form feed":              blockedQuestion("a\fb", [2]string{"a\fb", "A"}),
	} {
		if _, _, _, ok := parseEnvelopeQuestion(body, false); ok {
			t.Errorf("%s: the question was accepted", name)
		}
	}
}
