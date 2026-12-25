package declaration_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

func humanDecl() map[string]any {
	return map[string]any{
		"schema":                "faro.work-type.v2",
		"name":                  "owner.action",
		"version":               1,
		"status":                "active",
		"summary":               "An action or decision only the owner can take.",
		"notify_on_end":         false,
		"intake":                map[string]any{"acceptance_min": 0, "repos": []any{"zero"}, "aliases": []any{}},
		"gate_kinds":            []any{"action"},
		"decision_auto_default": false,
		"stages": []any{
			map[string]any{
				"id":         "act",
				"kind":       "human",
				"repo_lease": nil,
				"input_from": []any{},
				"agent":      nil,
				"deliver":    nil,
				"human":      map[string]any{"gate": "action"},
			},
		},
		"entry": "act",
		"edges": []any{
			map[string]any{"from": "act", "on": "done", "to": map[string]any{"stage": nil, "gate": nil, "end": "done"}},
		},
		"terminal_outcomes": []any{"done"},
	}
}

// AC-1: the shipped owner.action declaration is one active human stage opening an action gate with no agent,
// capacity, lease or end notification.
func TestOwnerActionDeclaresOneHumanStage(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	var d *worktype.Declaration
	for i := range decls {
		if decls[i].Ref.Name == "owner.action" {
			d = &decls[i]
		}
	}
	if d == nil {
		t.Fatal("owner.action is not shipped")
	}
	w := d.Decl
	equal(t, "version", d.Ref.Version, 1)
	equal(t, "status", w.Status, contract.WorkTypeStatusActive)
	equal(t, "notify_on_end", w.NotifyOnEnd, false)
	equal(t, "decision_auto_default", w.DecisionAutoDefault, false)
	equal(t, "acceptance_min", w.Intake.AcceptanceMin, 0)
	equal(t, "repos", encodedText(t, w.Intake.Repos), `["zero"]`)
	equal(t, "aliases", len(w.Intake.Aliases), 0)
	equal(t, "gate_kinds", encodedText(t, w.GateKinds), `["action"]`)
	equal(t, "terminal_outcomes", encodedText(t, w.TerminalOutcomes), `["done"]`)
	equal(t, "entry", w.Entry, contract.Key("act"))
	equal(t, "stages", len(w.Stages), 1)
	equal(t, "schemas", len(d.Schemas), 0)

	s := w.Stages[0]
	equal(t, "stage id", s.ID, contract.Key("act"))
	equal(t, "stage kind", s.Kind, contract.StageKindHuman)
	equal(t, "capacity", s.Capacity, contract.Key(""))
	if s.RepoLease != nil || len(s.InputFrom) != 0 || len(s.ContextFrom) != 0 ||
		s.Agent != nil || s.Deliver != nil || s.Check != nil || s.Integrate != nil {
		t.Fatalf("human stage %+v must carry human sub-object alone with no capacity, lease or inputs", s)
	}
	if s.Human == nil || s.Human.Gate != contract.GateKindAction {
		t.Fatalf("human sub-object %+v, want gate action", s.Human)
	}
	equal(t, "edges", len(w.Edges), 1)
	e := w.Edges[0]
	if e.From != "act" || e.On != "done" || e.To.End == nil || *e.To.End != "done" {
		t.Fatalf("edge %+v, want act.done -> end done", e)
	}
}

// AC-1: the declaration loader accepts a valid human stage and refuses every rule violation on human stages,
// capacity presence, entry-only placement, end-only edges and plain edges to gate action.
func TestHumanStageLoaderRules(t *testing.T) {
	type doc = map[string]any
	loadHuman := func(t *testing.T, d doc) error {
		t.Helper()
		_, err := worktype.Load(map[string][]byte{"owner.action.json": encode(t, d)})
		return err
	}
	must(t, loadHuman(t, humanDecl()))

	for _, tc := range []struct {
		name, mention string
		edit          func(d doc)
	}{
		{"human without human sub-object", "act", func(d doc) { stage(t, d, "act")["human"] = nil }},
		{"human with capacity", "act", func(d doc) { stage(t, d, "act")["capacity"] = "light" }},
		{"human with repo_lease", "act", func(d doc) {
			stage(t, d, "act")["repo_lease"] = doc{"from": "config", "repo_id": "second-brain"}
		}},
		{"human with input_from", "act", func(d doc) { stage(t, d, "act")["input_from"] = []any{"act"} }},
		{"human with context_from", "act", func(d doc) { stage(t, d, "act")["context_from"] = []any{"act"} }},
		{"human gate not listed in gate_kinds", "act", func(d doc) { d["gate_kinds"] = []any{} }},
		{"human gate without advance option", "act", func(d doc) {
			d["gate_kinds"] = []any{"failure"}
			stage(t, d, "act")["human"] = doc{"gate": "failure"}
		}},
		{"human edge targeting a stage", "act", func(d doc) {
			d["stages"] = append(d["stages"].([]any), copyJSON(t, stage(t, d, "act")))
			d["stages"].([]any)[1].(doc)["id"] = "act2"
			d["edges"] = []any{
				doc{"from": "act", "on": "done", "to": doc{"stage": "act2", "gate": nil, "end": nil}},
				doc{"from": "act2", "on": "done", "to": doc{"stage": nil, "gate": nil, "end": "done"}},
			}
		}},
		{"human edge targeting a gate", "act", func(d doc) {
			d["gate_kinds"] = []any{"action", "failure"}
			d["edges"] = []any{doc{"from": "act", "on": "done", "to": doc{"stage": nil, "gate": "failure", "end": nil}}}
		}},
		{"human routing non-advance option", "act", func(d doc) {
			d["edges"] = append(d["edges"].([]any),
				doc{"from": "act", "on": "discuss", "to": doc{"stage": nil, "gate": nil, "end": "done"}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := humanDecl()
			tc.edit(d)
			err := loadHuman(t, d)
			if err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want refusal naming %s", err, tc.mention)
			}
		})
	}

	// Non-human stage omitting capacity, execute targeting a human stage, and plain edge targeting gate action.
	for _, tc := range []struct {
		name, mention string
		edit          func(d doc)
	}{
		{"execute omitting capacity", "execute", func(d doc) { delete(stage(t, d, "execute"), "capacity") }},
		{"execute also setting human", "execute", func(d doc) { stage(t, d, "execute")["human"] = doc{"gate": "action"} }},
		{"edge from execute to human stage", "act", func(d doc) {
			d["gate_kinds"] = []any{"decision", "failure", "action"}
			d["stages"] = append(d["stages"].([]any), doc{
				"id": "act", "kind": "human", "repo_lease": nil, "input_from": []any{},
				"agent": nil, "deliver": nil, "human": doc{"gate": "action"},
			})
			d["edges"] = []any{
				doc{"from": "execute", "on": "done", "to": doc{"stage": "act", "gate": nil, "end": nil}},
				doc{"from": "execute", "on": "blocked", "to": doc{"stage": nil, "gate": "decision", "end": nil}},
				doc{"from": "act", "on": "done", "to": doc{"stage": nil, "gate": nil, "end": "delivered"}},
			}
		}},
		{"plain edge targeting gate action", "action", func(d doc) {
			d["gate_kinds"] = []any{"decision", "failure", "action"}
			d["edges"].([]any)[1].(doc)["to"].(doc)["gate"] = "action"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := research(t)
			tc.edit(d)
			_, err := load(t, d)
			if err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want refusal naming %s", err, tc.mention)
			}
		})
	}
}
