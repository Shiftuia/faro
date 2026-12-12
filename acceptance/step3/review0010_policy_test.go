package step3_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestAgentDefaultMustNameAnAgentOption(t *testing.T) {
	for _, tc := range []struct {
		name string
		def  string
		auto bool
	}{
		{"unoffered fixed option with auto-default disabled", "cancel", false},
		{"unknown option", "future", true},
		{"agent option", "continue", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newEnv(t)
			g, err := declarationWith(t, func(d map[string]any) { d["decision_auto_default"] = tc.auto })
			if err != nil {
				t.Fatal(err)
			}
			env.Graph = g
			w := newWorldEnv(t, env)
			run := w.toRunning()
			body := blockedBody("Which?", tc.def, [2]string{"continue", "Continue"})
			res := w.accept(w.endedWith(run, shipped.ResearchSchema, contract.StageOutcomeBlocked, body))
			if tc.def != "continue" {
				mustInvalidOutputPath(t, w, res, run)
				return
			}
			gate := w.openGate()
			if gate == nil || gate.Kind != contract.GateKindDecision || gate.DefaultOption != "continue" || gate.Deadline != nil {
				t.Fatalf("expected an untimed decision with agent default continue, got %+v", gate)
			}
		})
	}
}

func checkDecisionTimeout(t *testing.T, w *world, gate contract.GateRecord, deadline time.Time) {
	t.Helper()
	timeout := func() task.Input {
		in := w.answered(gate.ID, gate.DefaultOption, system)
		p := in.Payload.(contract.EventPayloadGateAnswered)
		p.Reason = nil
		in.Payload = p
		expectValidEnvelope(t, in)
		return in
	}
	w.now = deadline.Add(-time.Nanosecond)
	w.reject(timeout(), contract.RejectReasonNotAllowedActor)
	w.now = deadline
	res := w.accept(timeout())
	closed := derivedOf[contract.EventPayloadGateClosed](res.out)
	if len(closed) != 1 || !closed[0].ByTimeout {
		t.Fatalf("expected one gate.closed by timeout, got %v", closed)
	}
	w.mustTask(contract.TaskStateCancelled)
	noSuccessor(t, res.out)
}

func TestShippedDecisionPolicyCanTimeOut(t *testing.T) {
	env := newEnv(t)
	g, err := declarationWith(t, func(d map[string]any) { d["decision_auto_default"] = true })
	if err != nil {
		t.Fatal(err)
	}
	env.Graph = g
	w := newWorldEnv(t, env)
	run := w.toRunning()
	const question = "Continue the research?"
	body := blockedBody(question, "cancel", [2]string{"go", "Go"})
	wire, wireSchema := researchWireSchema(t)
	if err := wireSchema.Validate(body); err != nil {
		t.Fatalf("blocked result fixture does not fit the derived wire schema: %v", err)
	}
	in := w.endedWith(run, shipped.ResearchSchema, contract.StageOutcomeBlocked, body)
	expectValidEnvelope(t, in)
	if broken := researchResultSchema(t).Validate(mustJSON(t, body), true); len(broken) > 0 {
		t.Fatalf("blocked result fixture does not fit the full research schema: %v", broken)
	}
	res := w.accept(in)
	w.mustTask(contract.TaskStateBlocked)
	gate := w.openGate()
	deadline := parseTS(t, in.Event.Ts).Add(time.Duration(env.Config.Gates.DeadlineS.Decision) * time.Second)
	if w.run(run).State != contract.StageRunStateSucceeded || gate == nil ||
		gate.Kind != contract.GateKindDecision || gate.DefaultOption != "cancel" || gate.Question != question ||
		!sameTS(gate.Deadline, ptr(ts(deadline))) ||
		!jsonEqual(t, optionMap(gate.Options), map[string]string{"go": "resume", "cancel": "cancel"}) {
		t.Fatalf("shipped policy must open a decision gate with a stopping default at %s, got %+v after %s",
			ts(deadline), gate, describe(in, res.out))
	}
	checkDecisionTimeout(t, w, *gate, deadline)

	// The wire profile carries cross-field and work-type rules in descriptions.
	defaultRule, _ := dig(wire, "$defs", "question", "properties", "default_option", "description").(string)
	idRule, _ := dig(wire, "$defs", "question", "properties", "options", "items", "properties", "id", "description").(string)
	rule := strings.ToLower(defaultRule)
	optionRule := rule + " " + strings.ToLower(idRule)
	conditional := slices.ContainsFunc([]string{"if ", "when ", "enabled", "true"}, func(s string) bool {
		return strings.Contains(rule, s)
	})
	outsideOptions := slices.ContainsFunc([]string{"outside", "without", "omit", "unoffered", "not include", "not in", "not be listed", "reserved"}, func(s string) bool {
		return strings.Contains(optionRule, s)
	})
	if !strings.Contains(rule, "decision_auto_default") || !strings.Contains(rule, "cancel") || !conditional || !outsideOptions {
		t.Errorf("derived wire contract must describe the conditional fixed cancel default outside the agent options; default_option: %q, options[].id: %q",
			defaultRule, idRule)
	}
}

// researchResultSchema is the shipped research result schema as the config load parses it.
func researchResultSchema(t *testing.T) *resultschema.Schema {
	t.Helper()
	const file = "result.research.v2.json"
	schema, err := resultschema.Parse(file, shipped.Schemas(t)["schemas/"+file])
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

// researchWireSchema is the wire copy the research schema derives at load, compiled.
func researchWireSchema(t *testing.T) (map[string]any, *jsonschema.Schema) {
	t.Helper()
	var wire map[string]any
	if err := json.Unmarshal(researchResultSchema(t).Wire(), &wire); err != nil {
		t.Fatal(err)
	}
	const wireID = "https://faro.invalid/wire/result.research.v2.json"
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	if err := compiler.AddResource(wireID, wire); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile(wireID)
	if err != nil {
		t.Fatal(err)
	}
	return wire, schema
}
