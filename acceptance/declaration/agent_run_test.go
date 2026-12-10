package declaration_test

// agent-run-work-type: the shipped agent.run v2 (v1 with its outcome rules) is one read-only execute stage whose
// envelope carries the client's output, ends on its result alone and ends the task on a client failure (ends_on_failure). The loader keeps an
// ends_on_failure end reachable (failed among terminal_outcomes) and never ends a task on a limit, which is a wait.

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// agentRunDeclaration is the shipped agent.run as a generic JSON document, a fresh copy on every call.
func agentRunDeclaration(t testing.TB) map[string]any {
	t.Helper()
	var d map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, "agent.run"), &d))
	return d
}

// loadAgentRun loads d as agent.run beside the shipped result schemas it names: the loader refuses a schema no
// declaration names.
func loadAgentRun(t testing.TB, d map[string]any) ([]worktype.Declaration, error) {
	t.Helper()
	files := shipped.SchemasOf(t, "agent.run")
	files["agent.run.json"] = encode(t, d)
	return worktype.Load(files)
}

func TestAgentRunDeclaresOneExecuteStageWithoutDelivery(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	var d *worktype.Declaration
	for i := range decls {
		if decls[i].Ref.Name == "agent.run" {
			d = &decls[i]
		}
	}
	if d == nil {
		t.Fatal("agent.run is not shipped")
	}
	w := d.Decl
	equal(t, "version", w.Version, 2)
	equal(t, "notify_on_end", w.NotifyOnEnd, false)
	equal(t, "decision_auto_default", w.DecisionAutoDefault, false)
	equal(t, "intake.client_result", w.Intake.ClientResult, true)
	equal(t, "intake.repos", encodedText(t, w.Intake.Repos), `["zero"]`)
	equal(t, "intake.aliases", len(w.Intake.Aliases), 0)
	equal(t, "ends_on_failure", encodedText(t, w.EndsOnFailure), `["invalid_output"]`)
	equal(t, "gate_kinds", encodedText(t, w.GateKinds), `["failure"]`)
	equal(t, "terminal_outcomes", encodedText(t, w.TerminalOutcomes), `["succeeded","declined","failed"]`)
	equal(t, "stages", len(w.Stages), 1)
	equal(t, "entry", w.Entry, contract.Key("execute"))

	s := w.Stages[0]
	equal(t, "stage id", s.ID, contract.Key("execute"))
	equal(t, "stage kind", s.Kind, contract.StageKind("execute"))
	equal(t, "capacity", s.Capacity, contract.Key("agent"))
	if s.RepoLease != nil || len(s.InputFrom) != 0 || s.Deliver != nil || s.Agent == nil {
		t.Fatalf("execute stage %+v: want an agent stage with no lease, input or delivery", s)
	}
	a := s.Agent
	equal(t, "role", a.Role, contract.Key("agent-run"))
	equal(t, "role_override", a.RoleOverride, true)
	equal(t, "permissions", encodedText(t, a.Permissions), `["ro"]`)
	if slices.Contains(a.Permissions, contract.PermissionWeb) {
		t.Error("agent.run declares web")
	}
	equal(t, "workspace", encodedText(t, a.Workspace), `{"many":null,"one":null,"zero":"dir"}`)
	equal(t, "image", a.Image, contract.Key("agent"))
	equal(t, "result_schema", a.ResultSchema, contract.OutputContract("faro/result.agent-run.v1"))

	edges := map[string]string{}
	for _, e := range w.Edges {
		if e.To.Stage != nil || e.To.Gate != nil || e.To.End == nil || e.MaxTraversals != nil {
			t.Errorf("edge %s.%s does not end the task", e.From, e.On)
			continue
		}
		edges[string(e.From)+"."+string(e.On)] = string(*e.To.End)
	}
	equal(t, "edges", encodedText(t, edges), `{"execute.declined":"declined","execute.done":"succeeded"}`)

	if len(d.Schemas) != 1 || d.Schemas[0].ID() != "faro/result.agent-run.v1" {
		t.Fatalf("agent.run names schemas %v, want faro/result.agent-run.v1 alone", d.Schemas)
	}
	envelope := d.Schemas[0]
	equal(t, "routing keys", encodedText(t, envelope.RoutingKeys()), `["done","declined"]`)
	equal(t, "envelope question", envelope.HasQuestion(), false)
	// output and declined are both required and nullable: a declined result names no output, and the
	// declaration's own output object is empty until a job sets the task's schema.
	for _, body := range []string{
		`{"status":"declined","summary":"Cannot.","output":null,"declined":{"reason":"The brief names no file."}}`,
		`{"status":"done","summary":"Done.","output":{},"declined":null}`,
	} {
		if broken := envelope.Validate([]byte(body), false); len(broken) != 0 {
			t.Errorf("%s breaks the envelope: %v", body, broken)
		}
	}
	for _, body := range []string{
		`{"status":"done","summary":"Done.","declined":null}`,
		`{"status":"declined","summary":"Cannot.","output":null}`,
		`{"status":"done","summary":"Done.","output":"text","declined":null}`,
	} {
		if broken := envelope.Validate([]byte(body), false); len(broken) == 0 {
			t.Errorf("%s fits the envelope", body)
		}
	}
}

func TestEndsOnFailureNeedsAFailedEndAndNoWait(t *testing.T) {
	_, err := loadAgentRun(t, agentRunDeclaration(t))
	must(t, err)

	cases := map[string]func(d map[string]any){
		"without the failed end": func(d map[string]any) {
			d["terminal_outcomes"] = []any{"succeeded", "declined"}
		},
		"listing limit": func(d map[string]any) {
			d["ends_on_failure"] = []any{"invalid_output", "limit"}
		},
		"a failed end without ends_on_failure": func(d map[string]any) {
			delete(d, "ends_on_failure")
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			d := agentRunDeclaration(t)
			edit(d)
			_, err := loadAgentRun(t, d)
			if err == nil {
				t.Fatal("the declaration loaded")
			}
			if name != "a failed end without ends_on_failure" && !strings.Contains(err.Error(), "ends_on_failure") {
				t.Errorf("refusal %q does not name ends_on_failure", err)
			}
		})
	}
}

// encodedText is v as compact JSON.
func encodedText(t testing.TB, v any) string {
	t.Helper()
	return string(encode(t, v))
}
