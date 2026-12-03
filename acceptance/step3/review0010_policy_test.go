package step3_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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

const fixedDecisionProbe = "FARO_STEP3_FIXED_DECISION_PROBE"

// TestDecisionUsesRegeneratedFixedPolicy drives a blocked report against a freshly
// generated table in a temporary checkout. The probe still submits an agent default
// that satisfies the research result contract.
func TestDecisionUsesRegeneratedFixedPolicy(t *testing.T) {
	if os.Getenv(fixedDecisionProbe) == "1" {
		checkRegeneratedFixedDecision(t)
		return
	}
	if testing.Short() {
		t.Skip("regenerates and exercises a modified gate policy in a temporary tree")
	}
	gate := fixedDecisionPolicyFixture(t, "cancel", false)

	dir := copyTree(t)
	if err := os.WriteFile(filepath.Join(dir, "contracts", "gate.v1.json"), gate, 0o644); err != nil {
		t.Fatal(err)
	}
	// The probe must also work when this test file has not yet been staged.
	probe := "review0010_policy_test.go"
	if err := os.WriteFile(filepath.Join(dir, "acceptance", "step3", probe), readFile(t, probe), 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local", fixedDecisionProbe+"=1")
	for _, cmd := range []*exec.Cmd{
		exec.Command("make", "-s", "contracts"),
		exec.Command("go", "test", "./acceptance/step3", "-run", "TestDecisionUsesRegeneratedFixedPolicy", "-count=1"),
	} {
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v in the fixed-decision fixture: %v\n%s", cmd.Args, err, out)
		}
	}
}

func fixedDecisionPolicyFixture(t *testing.T, effect string, requiresValue bool) []byte {
	t.Helper()
	src := readFile(t, filepath.Join(contractsDir, "gate.v1.json"))
	spec := rawMembers(t, src, "gate.v1")
	kinds := rawMembers(t, spec["x-faro-gate-kinds"], "x-faro-gate-kinds")
	decision := rawMembers(t, kinds["decision"], "decision")
	decision["agent_default"] = []byte("false")
	decision["default"] = mustJSON(t, "cancel")
	delete(decision, "agent_options")
	opts := rawMembers(t, decision["options"], "decision options")
	cancel := rawMembers(t, opts["cancel"], "cancel")
	cancel["label"] = mustJSON(t, "Stop this task")
	cancel["effect"] = mustJSON(t, effect)
	if requiresValue {
		cancel["requires"] = mustJSON(t, []string{"extend_budget_s"})
	}
	opts["cancel"] = mustJSON(t, cancel)
	decision["options"] = mustJSON(t, opts)
	return replacePolicyObject(t, src, kinds["decision"], mustJSON(t, decision))
}

func checkRegeneratedFixedDecision(t *testing.T) {
	t.Helper()
	spec := gateKinds(t)["decision"]
	if spec.agentDefault || spec.deflt != "cancel" {
		t.Fatal("fixed-decision fixture did not reach the probe")
	}
	env := newEnv(t)
	graph, err := declarationWith(t, func(d map[string]any) { d["decision_auto_default"] = true })
	if err != nil {
		t.Fatal(err)
	}
	env.Graph = graph
	w := newWorldEnv(t, env)
	run := w.toRunning()
	w.accept(w.endedOK(run, contract.StageOutcomeBlocked))
	gate := w.openGate()
	var options []contract.Option
	for _, o := range spec.options {
		options = append(options, contract.Option{
			ID: contract.Key(o.id), Label: contract.Label(o.label), Effect: contract.GateEffect(o.effect),
		})
	}
	deadline := w.now.Add(time.Duration(env.Config.Gates.DeadlineS.Decision) * time.Second)
	if gate == nil || gate.Kind != contract.GateKindDecision || string(gate.DefaultOption) != spec.deflt ||
		!jsonEqual(t, gate.Options, options) || !sameTS(gate.Deadline, ptr(ts(deadline))) {
		t.Fatalf("want fixed options %v, default %q and deadline %s, got %+v", options, spec.deflt, ts(deadline), gate)
	}

	checkDecisionTimeout(t, w, *gate, deadline)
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

// INV-15
func TestGeneratorRejectsUnsafeTimedDefaults(t *testing.T) {
	if testing.Short() {
		t.Skip("runs make contracts against modified gate policies in temporary trees")
	}
	generatedCode(t, fixedDecisionPolicyFixture(t, "cancel", false), true)
	t.Run("resumes with the cancel ID", func(t *testing.T) {
		if generatedCode(t, fixedDecisionPolicyFixture(t, "resume", false), false) != nil {
			t.Error("generator accepted a timed default with a resume effect")
		}
	})
	t.Run("requires a human answer value", func(t *testing.T) {
		if generatedCode(t, fixedDecisionPolicyFixture(t, "cancel", true), false) != nil {
			t.Error("generator accepted a timed default that requires extend_budget_s")
		}
	})
}

func TestGeneratorRejectsDuplicateSchemaMembers(t *testing.T) {
	if testing.Short() {
		t.Skip("runs make contracts against raw schemas in temporary trees")
	}
	src := readFile(t, filepath.Join(contractsDir, "gate.v1.json"))
	spec := rawMembers(t, src, "gate.v1")
	kinds := rawMembers(t, spec["x-faro-gate-kinds"], "x-faro-gate-kinds")
	failure := rawMembers(t, kinds["failure"], "failure")
	retry := rawMembers(t, failure["options"], "failure options")["retry"]

	raw := bytes.TrimSpace(readFile(t, filepath.Join("testdata", "gate-duplicate-effect.json")))
	first := []byte(`"effect": 17, `)
	if bytes.Count(raw, first) != 1 {
		t.Fatal("duplicate fixture lost its first effect member")
	}
	twin := bytes.Replace(raw, first, nil, 1)
	generatedCode(t, replacePolicyObject(t, src, retry, twin), true)
	if generatedCode(t, replacePolicyObject(t, src, retry, raw), false) != nil {
		t.Error("schema ingestion accepted duplicate effect members in a fixed gate option")
	}
	// A duplicate structural member must fail even when its value is unchanged
	// and its second spelling uses a JSON escape.
	root := bytes.TrimSpace(src)
	duplicateID := append([]byte(`{"\u0024id":"faro/gate.v1",`), root[1:]...)
	if generatedCode(t, duplicateID, false) != nil {
		t.Fatal("schema ingestion accepted duplicate $id members")
	}
}

func replacePolicyObject(t *testing.T, src, old, replacement []byte) []byte {
	t.Helper()
	if len(old) == 0 || bytes.Count(src, old) != 1 {
		t.Fatal("policy fixture must replace exactly one object")
	}
	return bytes.Replace(src, old, replacement, 1)
}
