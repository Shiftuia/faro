package declaration_test

// The protected handoff (task 20166): a change to a protected path the implementing stage may not make goes, by the
// declaration's edges, to the stage allowed to make it. An outcome rule's protected_edit "return" makes its stage end
// protected_edit, and an edge declaring protected_return routes it; an integrate stage ends conflict_protected only
// when such an edge routes that outcome. The edge leads to a stage that writes protected paths or to a decision gate,
// so the owner can approve instead with no code change. v8's protected test return, which turned a test edit into the
// test_wrong edge's outcome, is gone: a return rule without a protected_return edge is refused.

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// handoffEdge is an edge declaring protected_return from (from, on) to the stage to, bounded twice to the failure gate.
func handoffEdge(from, on, to string) map[string]any {
	return map[string]any{"from": from, "on": on, "to": toStage(to), "max_traversals": 2,
		"exhausted": map[string]any{"gate": "failure", "end": nil}, "protected_return": true}
}

// handoffDoc is dev.repo v11 as released with task 20166's handoff added by hand, so the loader rules are pinned apart
// from the shipped data: implement's done returns its protected edits, implement.protected_edit and
// integrate.conflict_protected go to write_tests on edges declaring protected_return, write_tests reads integrate, and
// its done may leave the tree unchanged right after a protected_edit.
func handoffDoc(t testing.TB) map[string]any {
	t.Helper()
	d := releasedDoc(t, "dev.repo", 11)
	d["version"] = 12
	ruleOf(t, d, "implement", "done")["protected_edit"] = "return"
	ruleOf(t, d, "write_tests", "done")["tree_policy_after"] = []any{after("implement", "protected_edit", "any")}
	tests := stage(t, d, "write_tests")
	tests["input_from"] = append(tests["input_from"].([]any), "integrate")
	d["edges"] = append(d["edges"].([]any), handoffEdge("implement", "protected_edit", "write_tests"),
		handoffEdge("integrate", "conflict_protected", "write_tests"))
	return d
}

// loadOne loads d and returns its one declaration.
func loadOne(t testing.TB, d map[string]any) worktype.Declaration {
	t.Helper()
	decls, err := loadNamed(t, d)
	must(t, err)
	if len(decls) != 1 {
		t.Fatalf("%d declarations loaded, want one", len(decls))
	}
	return decls[0]
}

// wantRefused requires d to be refused with an error naming every one of mentions.
func wantRefused(t testing.TB, d map[string]any, mentions ...string) {
	t.Helper()
	_, err := loadNamed(t, d)
	if err == nil {
		t.Fatalf("load succeeded, want a refusal naming %q", mentions)
	}
	for _, m := range mentions {
		if !strings.Contains(err.Error(), m) {
			t.Errorf("load = %v, want a refusal naming %q", err, mentions)
			return
		}
	}
}

// wantProtectedEditRules requires the loaded declaration's execute stages to return protected edits on exactly the
// outcomes want lists, by stage.
func wantProtectedEditRules(t testing.TB, d worktype.Declaration, want map[contract.Key][]string) {
	t.Helper()
	for _, s := range d.Decl.Stages {
		if s.Agent == nil {
			continue
		}
		for outcome, rule := range s.Agent.Outcomes {
			returns := rule.ProtectedEdit == contract.OutcomeRuleProtectedEditReturn
			if listed := contains(want[s.ID], outcome); returns != listed {
				t.Errorf("%s.%s protected_edit %q, want return %v", s.ID, outcome, rule.ProtectedEdit, listed)
			}
		}
	}
}

// wantTreePolicyAfter requires stage's rule for outcome to apply policy right after p.
func wantTreePolicyAfter(t testing.TB, d worktype.Declaration, stage contract.Key, outcome string, p contract.OutcomePrecondition,
	policy contract.TreePolicy) {
	t.Helper()
	s, ok := d.Graph.Stage(stage)
	if !ok || s.Agent == nil {
		t.Fatalf("no agent stage %s", stage)
	}
	for _, after := range s.Agent.Outcomes[outcome].TreePolicyAfter {
		if after.Stage == p.Stage && after.Outcome == p.Outcome {
			if after.TreePolicy != policy {
				t.Errorf("%s.%s after %s.%s is %s, want %s", stage, outcome, p.Stage, p.Outcome, after.TreePolicy, policy)
			}
			return
		}
	}
	t.Errorf("%s.%s names no tree policy after %s.%s, want %s", stage, outcome, p.Stage, p.Outcome, policy)
}

func contains(list []string, s string) bool {
	for _, e := range list {
		if e == s {
			return true
		}
	}
	return false
}

// A declaration routes a protected edit and a protected conflict to the stage that writes protected paths on edges
// declaring protected_return, each bounded: it loads, implement's done is its one return rule, and write_tests' done
// may keep the tree right after a protected_edit.
func TestAProtectedHandoffLoadsOnItsMarkedEdges(t *testing.T) {
	dev := loadOne(t, handoffDoc(t))
	wantEdge(t, dev, "implement", contract.StageOutcomeProtectedEdit, "stage write_tests")
	wantBound(t, dev, "implement", contract.StageOutcomeProtectedEdit, 2, "gate failure")
	wantEdge(t, dev, "integrate", contract.StageOutcomeConflictProtected, "stage write_tests")
	wantBound(t, dev, "integrate", contract.StageOutcomeConflictProtected, 2, "gate failure")
	wantProtectedEditRules(t, dev, map[contract.Key][]string{"implement": {"done"}})
	wantTreePolicyAfter(t, dev, "write_tests", "done",
		contract.OutcomePrecondition{Stage: "implement", Outcome: contract.StageOutcomeProtectedEdit}, contract.TreePolicyAny)
	// protected_edit is faro's outcome, not the agent's: implement's result schema keeps its own statuses.
	if r, ok := dev.Graph.Result("implement"); !ok || contains(outcomeStrings(r.RoutingKeys), "protected_edit") {
		t.Errorf("implement's result %+v, want its schema's statuses without protected_edit", r)
	}
}

func outcomeStrings(keys []contract.StageOutcome) []string {
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, string(k))
	}
	return out
}

// A return rule needs a protected_return edge from its stage: without implement's edge the declaration is refused,
// naming implement and protected_edit. v8's return, which the test_return edge alone carried, is that case: the
// special case of a protected test returned as test_wrong is gone, not kept beside the general handoff. An edge on
// protected_edit from a stage none of whose rules returns is refused as well: that stage never ends protected_edit.
func TestAReturnRuleNeedsAProtectedReturnEdge(t *testing.T) {
	t.Run("implement's edge dropped", func(t *testing.T) {
		d := handoffDoc(t)
		var edges []any
		for _, e := range d["edges"].([]any) {
			if m := e.(map[string]any); m["from"] != "implement" || m["on"] != "protected_edit" {
				edges = append(edges, e)
			}
		}
		d["edges"] = edges
		wantRefused(t, d, "implement", "protected_edit")
	})
	t.Run("v8's return on the test_return edge alone", func(t *testing.T) {
		d := releasedDoc(t, "dev.repo", 8)
		ruleOf(t, d, "implement", "done")["protected_edit"] = "return"
		ruleOf(t, d, "implement", "test_wrong")["protected_edit"] = "return"
		wantRefused(t, d, "implement", "protected_edit")
	})
	t.Run("an edge on protected_edit without a return rule", func(t *testing.T) {
		d := handoffDoc(t)
		delete(ruleOf(t, d, "implement", "done"), "protected_edit")
		wantRefused(t, d, "implement", "protected_edit")
	})
}

// protected_return marks exactly the edges on protected_edit and conflict_protected: either handoff without the
// marker, or the marker on any other edge, is refused, naming the edge's stage and outcome or protected_return.
func TestProtectedReturnMarksExactlyTheHandoffEdges(t *testing.T) {
	for _, tc := range []struct {
		name     string
		edit     func(t *testing.T, d map[string]any)
		mentions []string
	}{
		{"implement's handoff unmarked", func(t *testing.T, d map[string]any) {
			delete(edgeOf(t, d, "implement", "protected_edit"), "protected_return")
		}, []string{"implement", "protected_edit"}},
		{"integrate's handoff unmarked", func(t *testing.T, d map[string]any) {
			delete(edgeOf(t, d, "integrate", "conflict_protected"), "protected_return")
		}, []string{"integrate", "conflict_protected"}},
		{"the marker on a check's failed edge", func(t *testing.T, d map[string]any) {
			edgeOf(t, d, "check", "failed")["protected_return"] = true
		}, []string{"protected_return"}},
		{"the marker on integrate's plain conflict", func(t *testing.T, d map[string]any) {
			edgeOf(t, d, "integrate", "conflict")["protected_return"] = true
		}, []string{"protected_return"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := handoffDoc(t)
			tc.edit(t, d)
			wantRefused(t, d, tc.mentions...)
		})
	}
}

// A handoff goes only where the protected change may be made: to a stage that declares writes_protected_paths, or to
// a decision gate where the owner answers. A handoff back to implement or to the check, or straight to a failure
// gate, is refused naming protected_return; a return rule on the read-only review, which records no tree, is refused
// naming review.
func TestAProtectedHandoffGoesOnlyWhereProtectedPathsMayChange(t *testing.T) {
	for _, tc := range []struct {
		name     string
		edit     func(t *testing.T, d map[string]any)
		mentions []string
	}{
		{"implement's handoff back to implement", func(t *testing.T, d map[string]any) {
			edgeOf(t, d, "implement", "protected_edit")["to"] = toStage("implement")
		}, []string{"protected_return"}},
		{"integrate's handoff to implement", func(t *testing.T, d map[string]any) {
			edgeOf(t, d, "integrate", "conflict_protected")["to"] = toStage("implement")
		}, []string{"protected_return"}},
		{"integrate's handoff straight to a failure gate", func(t *testing.T, d map[string]any) {
			e := edgeOf(t, d, "integrate", "conflict_protected")
			e["to"] = map[string]any{"stage": nil, "gate": "failure", "end": nil}
			delete(e, "max_traversals")
			delete(e, "exhausted")
		}, []string{"protected_return"}},
		{"a return rule on the read-only review", func(t *testing.T, d map[string]any) {
			ruleOf(t, d, "review", "approve")["protected_edit"] = "return"
			d["edges"] = append(d["edges"].([]any), handoffEdge("review", "protected_edit", "write_tests"))
		}, []string{"review"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := handoffDoc(t)
			tc.edit(t, d)
			wantRefused(t, d, tc.mentions...)
		})
	}
}

// The same handoff may ask the owner instead (AC-4): both edges pointed at a decision gate, unbounded as every gate
// edge is, load with no other change, and route there.
func TestAProtectedHandoffMayAskTheOwnerInstead(t *testing.T) {
	d := handoffDoc(t)
	for _, key := range [][2]string{{"implement", "protected_edit"}, {"integrate", "conflict_protected"}} {
		e := edgeOf(t, d, key[0], key[1])
		e["to"] = map[string]any{"stage": nil, "gate": "decision", "end": nil}
		delete(e, "max_traversals")
		delete(e, "exhausted")
	}
	dev := loadOne(t, d)
	wantEdge(t, dev, "implement", contract.StageOutcomeProtectedEdit, "gate decision")
	wantEdge(t, dev, "integrate", contract.StageOutcomeConflictProtected, "gate decision")
}

// A declaration without a handoff keeps loading as before: dev.repo v11 as released routes no conflict_protected, so
// its integrate stage needs no edge for it and never ends it, and no rule of it returns a protected edit.
func TestADeclarationWithoutAHandoffStillLoads(t *testing.T) {
	dev := loadOne(t, releasedDoc(t, "dev.repo", 11))
	equal(t, "version", dev.Ref.Version, 11)
	for _, key := range []struct {
		from contract.Key
		on   contract.StageOutcome
	}{{"integrate", contract.StageOutcomeConflictProtected}, {"implement", contract.StageOutcomeProtectedEdit}} {
		if to, ok := dev.Graph.Next(key.from, key.on); ok {
			t.Errorf("v11 routes %s.%s to %+v, want no route", key.from, key.on, to)
		}
	}
	wantProtectedEditRules(t, dev, nil)
}
