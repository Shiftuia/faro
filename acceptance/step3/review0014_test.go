package step3_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestAgentFacingResearchSchemaMatchesCore(t *testing.T) {
	_, wire := researchWireSchema(t)
	env := newEnv(t)
	g, err := declarationWith(t, func(d map[string]any) { d["decision_auto_default"] = true })
	if err != nil {
		t.Fatal(err)
	}
	env.Graph = g

	check := func(name string, key contract.StageOutcome, body map[string]any, mustAccept bool) {
		t.Run(name, func(t *testing.T) {
			if err := wire.Validate(body); err != nil {
				if mustAccept {
					t.Fatalf("agent-facing schema rejected a valid control: %v", err)
				}
				return
			}

			w := newWorldEnv(t, env)
			run := w.toRunning()
			in := w.endedWith(run, contract.OutputContractFaroResultResearchV1, key, body)
			expectValidEnvelope(t, in)
			res := w.accept(in)
			rec := w.run(run)
			if rec.State != contract.StageRunStateSucceeded || !jsonEqual(t, rec.Result, body) {
				if rec.FailureClass != nil {
					t.Fatalf("agent-facing schema accepted the result but core recorded %s: %s",
						*rec.FailureClass, describe(in, res.out))
				}
				t.Fatalf("agent-facing schema accepted the result but core did not store it successfully: %s",
					describe(in, res.out))
			}
			if key == contract.StageOutcomeBlocked {
				question := body["question"].(map[string]any)
				option := question["options"].([]any)[0].(map[string]any)
				gate := w.openGate()
				if gate == nil || gate.Kind != contract.GateKindDecision ||
					string(gate.DefaultOption) != question["default_option"] || gate.Question != question["text"] ||
					optionMap(gate.Options)[option["id"].(string)] != "resume" {
					t.Fatalf("schema-accepted blocked result did not open the requested decision gate: %s",
						describe(in, res.out))
				}
			}
		})
	}

	body := researchBody(false)
	body["document_md"] = "# Восстановление\n\n- Lease recovery\n"
	check("done/Unicode Markdown", contract.StageOutcomeDone, body, true)

	for _, field := range []struct{ name, member string }{
		{"title", ""},
		{"summary", ""},
		{"document_md", ""},
		{"sources", "ref"},
		{"sources", "note"},
		{"findings", "finding"},
		{"findings", "evidence"},
		{"open_questions", "0"},
	} {
		body := researchBody(false)
		const control = "Before\x00after"
		name := field.name
		switch {
		case field.name == "open_questions":
			body[field.name] = []any{control}
		case field.member == "":
			body[field.name] = control
		default:
			body[field.name].([]any)[0].(map[string]any)[field.member] = control
		}
		if field.member != "" {
			name += "/" + field.member
		}
		check("done/"+name+"/NUL", contract.StageOutcomeDone, body, false)
	}

	const question = "Continue the research?"
	decision := func(text, id, label string) map[string]any {
		return blockedBody(text, "cancel", [2]string{id, label})
	}
	for _, tc := range []struct {
		name, text, id, label string
		mustAccept            bool
	}{
		{"shipped timeout fixture", question, "go", "Go", true},
		{"continue research", question, "continue research", "Go", false},
		{"Unicode gate limits", strings.Repeat("д", 4000), strings.Repeat("д", 64), strings.Repeat("д", 200), true},
		{"empty question", "", "go", "Go", false},
		{"oversized question", strings.Repeat("д", 4001), "go", "Go", false},
		{"question control", "Which\x07?", "go", "Go", false},
		{"empty option label", question, "go", "", false},
		{"oversized option label", question, "go", strings.Repeat("д", 201), false},
		{"option label control", question, "go", "Go\x7f", false},
		{"empty option id", question, "", "Go", false},
		{"oversized option id", question, strings.Repeat("д", 65), "Go", false},
		{"option id control", question, "go\tback", "Go", false},
		{"reserved option id", question, "cancel", "Go", false},
	} {
		check("blocked/"+tc.name, contract.StageOutcomeBlocked, decision(tc.text, tc.id, tc.label), tc.mustAccept)
	}
}
