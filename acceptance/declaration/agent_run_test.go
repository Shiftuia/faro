package declaration_test

// agent-run-work-type: the shipped agent.run v5 (v4 taking MCP registry entries; v3, v2 with a client's working folder and web, whose task may request
// its model) is one execute stage, rw
// and web on a workdir workspace, whose envelope carries the client's output, ends on its result alone and ends the task on a client failure (ends_on_failure). The loader keeps an
// ends_on_failure end reachable (failed among terminal_outcomes) and never ends a task on a limit, which is a wait.

import (
	"encoding/json"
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
	equal(t, "notify_on_end", w.NotifyOnEnd, false)
	equal(t, "decision_auto_default", w.DecisionAutoDefault, false)
	equal(t, "intake.client_result", w.Intake.ClientResult, true)
	equal(t, "intake.mcp", w.Intake.Mcp, true)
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
	equal(t, "version", d.Ref.Version, 5)
	equal(t, "model_override", a.ModelOverride, true)
	equal(t, "permissions", encodedText(t, a.Permissions), `["rw","web"]`)
	equal(t, "workspace", encodedText(t, a.Workspace), `{"many":null,"one":null,"zero":"workdir"}`)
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

// AC-2: rw goes with a writable workspace: an agent stage declares rw exactly when its slot one is rw-main or its
// slot zero is workdir, and workdir sits in slot zero alone. agent.run with rw alone on workdir loads; the loader
// refuses workdir without rw, rw on a dir workspace, workdir in slot one or many, and workdir on the repo toolchain.
func TestRwPairsWithAWritableWorkspace(t *testing.T) {
	agent := func(d map[string]any) map[string]any {
		return d["stages"].([]any)[0].(map[string]any)["agent"].(map[string]any)
	}
	workspace := func(zero, one, many any) map[string]any {
		return map[string]any{"zero": zero, "one": one, "many": many}
	}
	rwAlone := agentRunDeclaration(t)
	agent(rwAlone)["permissions"] = []any{"rw"}
	_, err := loadAgentRun(t, rwAlone)
	must(t, err)

	for name, edit := range map[string]func(a map[string]any){
		"workdir without rw": func(a map[string]any) { a["permissions"] = []any{"ro", "web"} },
		"rw on a dir":        func(a map[string]any) { a["workspace"] = workspace("dir", nil, nil) },
		"workdir in slot one": func(a map[string]any) {
			a["workspace"] = workspace(nil, "workdir", nil)
		},
		"workdir in slot many": func(a map[string]any) {
			a["workspace"] = workspace("workdir", nil, "workdir")
		},
		"workdir on the repo toolchain": func(a map[string]any) { a["image"] = "repo-toolchain" },
	} {
		d := agentRunDeclaration(t)
		edit(agent(d))
		if _, err := loadAgentRun(t, d); err == nil {
			t.Errorf("%s: agent.run loaded, want the loader's refusal", name)
		}
	}
}

// Only agent.run lets a task request its model: no other shipped work type's agent stage sets model_override, so a
// request can never put dev.repo's tests, implementation and review on one model family.
func TestOnlyAgentRunLetsATaskRequestItsModel(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	for _, d := range decls {
		for _, s := range d.Decl.Stages {
			if s.Agent != nil && s.Agent.ModelOverride != (d.Ref.Name == "agent.run") {
				t.Errorf("%s stage %s: model_override %v", d.Ref.Name, s.ID, s.Agent.ModelOverride)
			}
		}
	}
}

// Which work types take MCP registry entries is their data: agent.run and research do; the dev types, which have not
// opted in, do not.
func TestAgentRunAndResearchTakeMCPEntries(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	for _, d := range decls {
		if want := d.Ref.Name == "agent.run" || d.Ref.Name == "research"; d.Decl.Intake.Mcp != want {
			t.Errorf("%s intake.mcp %t, want %t", d.Ref.Name, d.Decl.Intake.Mcp, want)
		}
	}
}
