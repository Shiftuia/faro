package step3_test

// core/graph and the work-type loader. The loader parses only from bytes (core does no IO): it decodes each file
// strictly, applies the x-faro-loader-rules of work-type.v1, and pins name, version and a content hash.
// These tests port step 1's TestWorkTypeGraphRulesBite breakers to the real loader and add one per rule.

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/worktype"
)

// TestGraph: the research declaration evaluates as its edges say.
func TestGraph(t *testing.T) {
	g := loadResearch(t).Graph
	if g.Entry() != "execute" || g.DecisionAutoDefault() {
		t.Fatalf("entry %s, decision_auto_default %v", g.Entry(), g.DecisionAutoDefault())
	}
	for id, kind := range map[contract.Key]contract.StageKind{"execute": contract.StageKindExecute, "deliver": contract.StageKindDeliver} {
		if s, ok := g.Stage(id); !ok || s.Kind != kind || s.ID != id {
			t.Errorf("Stage(%s) = %+v, %v", id, s, ok)
		}
	}
	if _, ok := g.Stage("review"); ok {
		t.Error("Stage(review) found a stage the declaration does not have")
	}
	stage := func(s contract.Key) contract.EdgeTo { return contract.EdgeTo{Stage: &s} }
	gate := func(k contract.GateKind) contract.EdgeTo { return contract.EdgeTo{Gate: &k} }
	end := func(o contract.OutcomeCode) contract.EdgeTo { return contract.EdgeTo{End: &o} }
	edges := []struct {
		from contract.Key
		on   contract.StageOutcome
		to   *contract.EdgeTo
	}{
		{"execute", contract.StageOutcomeDone, ptr(stage("deliver"))},
		{"execute", contract.StageOutcomeBlocked, ptr(gate(contract.GateKindDecision))},
		{"deliver", contract.StageOutcomeDelivered, ptr(end(contract.OutcomeCodeDelivered))},
		{"deliver", contract.StageOutcomeRejected, ptr(gate(contract.GateKindFailure))},
		{"execute", contract.StageOutcomeDelivered, nil},
		{"deliver", contract.StageOutcomeDone, nil},
		{"review", contract.StageOutcomeDone, nil},
	}
	for _, e := range edges {
		to, ok := g.Next(e.from, e.on)
		if (e.to != nil) != ok || ok && !jsonEqual(t, to, *e.to) {
			t.Errorf("Next(%s, %s) = %+v, %v; want %+v", e.from, e.on, to, ok, e.to)
		}
	}
}

// TestInterruptibleFollowsTheSchema: graph.Interruptible is work-type.v1 x-faro-interruptible for every stage kind of
// the contract.
func TestInterruptibleFollowsTheSchema(t *testing.T) {
	table, _ := schemaJSON(t, "work-type.v1.json")["x-faro-interruptible"].(map[string]any)
	for _, k := range schemaEnum(t, "common.v1.json", "$defs", "stage_kind") {
		want, ok := table[k].(bool)
		if !ok {
			t.Errorf("stage kind %s has no x-faro-interruptible entry", k)
			continue
		}
		if graph.Interruptible(contract.StageKind(k)) != want {
			t.Errorf("Interruptible(%s) = %v, want %v", k, !want, want)
		}
	}
}

// TestLoader: research.json loads with its name, version and a content hash; the result is sorted by name; New
// accepts what Load accepts.
func TestLoader(t *testing.T) {
	d := loadResearch(t)
	want := decodeAs[contract.WorkType](t, "faro/work-type.v1", researchBytes(t))
	if d.Ref.Name != "research" || d.Ref.Version != want.Version || d.Decl.Name != "research" || d.Decl.Entry != "execute" {
		t.Fatalf("ref %+v, decl %s/%s", d.Ref, d.Decl.Name, d.Decl.Entry)
	}
	if !isLowerHex(string(d.Ref.SHA256), 64) {
		t.Fatalf("sha256 %q is not 64 lowercase hex", d.Ref.SHA256)
	}
	if !jsonEqual(t, d.Decl, want) {
		t.Fatal("Decl differs from the strictly decoded file")
	}
	if _, err := graph.New(want, researchResults(t)); err != nil {
		t.Fatalf("graph.New(research) = %v", err)
	}

	var other map[string]any
	if err := json.Unmarshal(researchBytes(t), &other); err != nil {
		t.Fatal(err)
	}
	other["name"] = "alpha"
	other["intake"].(map[string]any)["aliases"] = []any{map[string]any{"name": "alpha.one", "repos": "one"}}
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": researchBytes(t), "alpha.json": mustJSON(t, other)}))
	if err != nil {
		t.Fatalf("Load(research, alpha): %v", err)
	}
	if len(decls) != 2 || decls[0].Ref.Name != "alpha" || decls[1].Ref.Name != "research" {
		t.Fatalf("Load returned %d declarations, want alpha then research", len(decls))
	}
	if decls[0].Ref.SHA256 == decls[1].Ref.SHA256 {
		t.Fatal("two different declarations have the same sha256")
	}
}

func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f':
		default:
			return false
		}
	}
	return true
}

// TestLoaderRef: the hash is of the canonical declaration, so layout and member order do not change it and a value
// change does.
func TestLoaderRef(t *testing.T) {
	base := loadResearch(t).Ref.SHA256
	var d map[string]any
	if err := json.Unmarshal(researchBytes(t), &d); err != nil {
		t.Fatal(err)
	}
	load := func(b []byte) contract.SHA256 {
		t.Helper()
		decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": b}))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		return decls[0].Ref.SHA256
	}
	compact := mustJSON(t, d) // members sorted, no whitespace: other bytes, same content
	indented, err := json.MarshalIndent(d, "", "      ")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(compact, researchBytes(t)) {
		t.Fatal("the re-encoded file is byte-identical; the test proves nothing")
	}
	if load(compact) != base || load(indented) != base {
		t.Fatal("whitespace or member order changed the declaration sha256 (FR-12: a content hash)")
	}
	version := d["version"]
	d["version"] = version.(float64) + 1
	if next := load(mustJSON(t, d)); next == base {
		t.Fatal("a new version has the same sha256")
	}
	d["version"] = version
	d["summary"] = "Another summary."
	if load(mustJSON(t, d)) == base {
		t.Fatal("a changed summary has the same sha256")
	}
}

// TestLoaderRejects: every x-faro-loader-rule of work-type.v1 has a breaker the loader refuses, and graph.New refuses
// the per-declaration ones too; strict decoding refuses malformed files.
func TestLoaderRejects(t *testing.T) {
	edge := func(from, on string, stage, gate, end any) map[string]any {
		return map[string]any{"from": from, "on": on, "to": map[string]any{"stage": stage, "gate": gate, "end": end}}
	}
	stageAt := func(d map[string]any, i int) map[string]any { return d["stages"].([]any)[i].(map[string]any) }
	edges := func(d map[string]any) []any { return d["edges"].([]any) }
	breakers := map[string]func(d map[string]any){
		"duplicate stage id": func(d map[string]any) {
			d["stages"] = append(d["stages"].([]any), deepCopyJSON(stageAt(d, 1)))
		},
		"entry is not a stage": func(d map[string]any) { d["entry"] = "nope" },
		"edge to an unknown stage": func(d map[string]any) {
			edges(d)[0] = edge("execute", "done", "nope", nil, nil)
		},
		"edge with two targets": func(d map[string]any) {
			edges(d)[0] = edge("execute", "done", "deliver", nil, "delivered")
		},
		"edge with no target": func(d map[string]any) { edges(d)[0] = edge("execute", "done", nil, nil, nil) },
		"edge from an unknown stage": func(d map[string]any) {
			d["edges"] = append(edges(d), edge("nope", "done", nil, nil, "delivered"))
		},
		"outcome not producible": func(d map[string]any) {
			d["edges"] = append(edges(d), edge("execute", "delivered", nil, nil, "delivered"))
		},
		"duplicate (from, on)": func(d map[string]any) {
			d["edges"] = append(edges(d), edge("execute", "done", nil, "failure", nil))
		},
		"producible outcome without an edge": func(d map[string]any) { d["edges"] = edges(d)[:1] },
		"contract not allowed for the kind": func(d map[string]any) {
			stageAt(d, 0)["output_contract"] = "faro/delivery.v1"
		},
		"param of another kind": func(d map[string]any) {
			stageAt(d, 0)["params"] = map[string]any{"deliver_target": "vault"}
		},
		"deliver stage without a repo":    func(d map[string]any) { stageAt(d, 1)["params"] = map[string]any{"deliver_target": "vault"} },
		"deliver stage without a target":  func(d map[string]any) { stageAt(d, 1)["params"] = map[string]any{"deliver_repo": "second-brain"} },
		"agent stage without a role":      func(d map[string]any) { stageAt(d, 0)["role"] = nil },
		"agent stage without permissions": func(d map[string]any) { stageAt(d, 0)["permissions"] = []any{} },
		"faro stage with permissions":     func(d map[string]any) { stageAt(d, 1)["permissions"] = []any{"ro"} },
		"faro stage with a role":          func(d map[string]any) { stageAt(d, 1)["role"] = "dev" },
		"role_override on a faro stage":   func(d map[string]any) { stageAt(d, 1)["role_override"] = true },
		"gate kind not in gate_kinds":     func(d map[string]any) { d["gate_kinds"] = []any{"failure"} },
		"terminal_outcomes differ from the ends": func(d map[string]any) {
			d["terminal_outcomes"] = []any{"delivered", "cancelled"}
		},
		"alias names a null workspace slot": func(d map[string]any) {
			d["workspace"].(map[string]any)["one"] = nil
		},
		"unreachable stage": func(d map[string]any) {
			extra := deepCopyJSON(stageAt(d, 1)).(map[string]any)
			extra["id"] = "deliver2"
			d["stages"] = append(d["stages"].([]any), extra)
			d["edges"] = append(edges(d), edge("deliver2", "delivered", nil, nil, "delivered"),
				edge("deliver2", "rejected", nil, "failure", nil))
		},
	}
	for what, brk := range breakers {
		t.Run(what, func(t *testing.T) {
			var d map[string]any
			if err := json.Unmarshal(researchBytes(t), &d); err != nil {
				t.Fatal(err)
			}
			brk(d)
			b := mustJSON(t, d)
			if _, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": b})); err == nil {
				t.Fatalf("Load accepts a declaration with %s", what)
			}
			if v, err := decode.DecodeWithLimit("faro/work-type.v1", b, 0); err == nil {
				decl, ok := v.(contract.WorkType)
				if p, isPtr := v.(*contract.WorkType); isPtr {
					decl, ok = *p, true
				}
				if ok {
					if _, err := graph.New(decl, researchResults(t)); err == nil {
						t.Fatalf("graph.New accepts a declaration with %s", what)
					}
				}
			}
		})
	}

	research := researchBytes(t)
	var dup map[string]any
	if err := json.Unmarshal(research, &dup); err != nil {
		t.Fatal(err)
	}
	dup["name"] = "beta"
	files := map[string]map[string][]byte{
		"file name differs from name":          {"other.json": research},
		"alias used by two declarations":       {"research.json": research, "beta.json": mustJSON(t, dup)},
		"unknown member":                       {"research.json": bytes.Replace(research, []byte(`"entry"`), []byte(`"entrance": 1, "entry"`), 1)},
		"not JSON":                             {"research.json": research[:len(research)/2]},
		"duplicate member":                     {"research.json": bytes.Replace(research, []byte(`"entry": "execute"`), []byte(`"entry": "execute", "entry": "deliver"`), 1)},
		"member in another case":               {"research.json": bytes.Replace(research, []byte(`"entry"`), []byte(`"Entry"`), 1)},
		"enum value outside the contract":      {"research.json": bytes.Replace(research, []byte(`"resource_profile": "light"`), []byte(`"resource_profile": "heavy"`), 1)},
		"schema of another document":           {"research.json": bytes.Replace(research, []byte(`"faro.work-type.v1"`), []byte(`"faro.work-type.v2"`), 1)},
		"trailing bytes after the declaration": {"research.json": append(slices.Clone(research), []byte(" {}")...)},
	}
	for what, set := range files {
		t.Run(what, func(t *testing.T) {
			for name, b := range set {
				if name == "research.json" && what != "alias used by two declarations" && bytes.Equal(b, research) {
					t.Fatalf("breaker %q did not change the file; the test proves nothing", what)
				}
			}
			if _, err := worktype.Load(set); err == nil {
				t.Fatalf("Load accepts: %s", what)
			}
		})
	}
	if !strings.Contains(string(research), `"entry": "execute"`) || !strings.Contains(string(research), `"resource_profile": "light"`) {
		t.Fatal("research.json changed layout; update the byte breakers")
	}
}

func deepCopyJSON(v any) any {
	b, _ := json.Marshal(v)
	var c any
	_ = json.Unmarshal(b, &c)
	return c
}

// TestEscalateEdgeFailsLoad: no work type escalates, so a declaration naming an
// escalate target, even a null one, fails load and so stops startup.
func TestEscalateEdgeFailsLoad(t *testing.T) {
	for name, target := range map[string]any{
		"escalate target": map[string]any{"work_type": "research", "reason": "The findings need a follow-up."},
		"null escalate":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			var d map[string]any
			if err := json.Unmarshal(researchBytes(t), &d); err != nil {
				t.Fatal(err)
			}
			for _, item := range d["edges"].([]any) {
				edge := item.(map[string]any)
				if edge["from"] == "execute" && edge["on"] == "done" {
					to := edge["to"].(map[string]any)
					if target != nil {
						to["stage"] = nil
					}
					to["escalate"] = target
				}
			}
			b := mustJSON(t, d)
			if _, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": b})); err == nil {
				t.Fatal("Load accepts a declaration with an escalate edge")
			}
			if _, err := decode.DecodeWithLimit("faro/work-type.v1", b, 0); err == nil {
				t.Fatal("the work-type schema accepts an escalate edge")
			}
		})
	}
}
