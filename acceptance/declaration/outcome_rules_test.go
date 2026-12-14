package declaration_test

// declared-stage-outcomes: an execute stage declares what each of its outcomes means as data (work-type.v2
// stage_agent.outcomes): the tree policy its rw-main harvest applies (with tree_policy_after choosing another after a
// given run), the members its result must hold, the run it may or may not follow, and whether a protected test edit
// returns to the test author. The loader refuses a rule that names what the declaration does not have; the shipped
// declarations declare today's behaviour; a stored declaration without rules still loads for history.

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

// after is an outcome precondition, or a tree_policy_after entry when policy is set.
func after(stage, outcome string, policy ...string) map[string]any {
	m := map[string]any{"stage": stage, "outcome": outcome}
	if len(policy) == 1 {
		m["tree_policy"] = policy[0]
	}
	return m
}

// shippedRules is today's outcome behaviour as each shipped declaration's rules: by work type, then execute stage,
// then outcome. Every blocked is any on an rw-main stage; a member one outcome requires is null on the stage's
// others, which the loader derives.
func shippedRules() map[string]map[string]map[string]any {
	empty := map[string]any{}
	return map[string]map[string]map[string]any{
		"dev.repo": {
			// The read-only design (v12) needs its note on done; a blocked design asks its question.
			"design": {"done": map[string]any{"required_members": []any{"design_md"}}, "blocked": empty},
			"write_tests": {
				"done": map[string]any{"tree_policy": "changed",
					"tree_policy_after": []any{after("implement", "protected_edit", "any")}},
				"blocked": map[string]any{"tree_policy": "any"},
				"test_right": map[string]any{"tree_policy": "unchanged", "required_members": []any{"test_right"},
					"only_after": after("implement", "test_wrong")},
				"no_tests": map[string]any{"tree_policy": "unchanged", "required_members": []any{"no_tests"},
					"not_after": after("implement", "test_wrong")},
			},
			"implement": {
				"done": map[string]any{"tree_policy": "changed", "protected_edit": "return",
					"tree_policy_after": []any{after("write_tests", "done", "empty_commit"),
						after("write_tests", "test_right", "empty_commit")}},
				"blocked":    map[string]any{"tree_policy": "any"},
				"test_wrong": map[string]any{"tree_policy": "any", "required_members": []any{"test_wrong"}},
				"rerun": map[string]any{"tree_policy": "unchanged", "required_members": []any{"rerun"},
					"only_after": after("integrate", "failed")},
				"recheck": map[string]any{"tree_policy": "unchanged", "required_members": []any{"recheck"},
					"only_after": after("check", "failed")},
			},
			"review": {"approve": empty, "changes": empty, "redesign": empty, "blocked": empty},
		},
		"dev.repo-lite": {
			"implement": {"done": map[string]any{"tree_policy": "changed"}, "blocked": map[string]any{"tree_policy": "any"}},
		},
		"research": {"execute": {"done": empty, "blocked": empty}},
		"agent.run": {"execute": {"done": map[string]any{"required_members": []any{"output"}},
			"declined": map[string]any{"required_members": []any{"declined"}}}},
	}
}

// withRules sets every execute stage of d, a shipped declaration as a generic document, to its shippedRules.
func withRules(t testing.TB, d map[string]any) map[string]any {
	t.Helper()
	for id, outcomes := range shippedRules()[d["name"].(string)] {
		agentOf(t, d, id)["outcomes"] = copyJSON(t, outcomes)
	}
	return d
}

func agentOf(t testing.TB, d map[string]any, id string) map[string]any {
	t.Helper()
	return stage(t, d, id)["agent"].(map[string]any)
}

// ruleOf is the rule of stage id's outcome in d.
func ruleOf(t testing.TB, d map[string]any, id, outcome string) map[string]any {
	t.Helper()
	rule, ok := agentOf(t, d, id)["outcomes"].(map[string]any)[outcome].(map[string]any)
	if !ok {
		t.Fatalf("stage %s declares no rule for %s", id, outcome)
	}
	return rule
}

// normalRule is rule with the defaults spelt out, so two spellings of one rule compare equal.
func normalRule(rule contract.OutcomeRule) contract.OutcomeRule {
	if rule.ProtectedEdit == "" {
		rule.ProtectedEdit = contract.OutcomeRuleProtectedEditRefuse
	}
	if len(rule.RequiredMembers) == 0 {
		rule.RequiredMembers = nil
	}
	if len(rule.TreePolicyAfter) == 0 {
		rule.TreePolicyAfter = nil
	}
	return rule
}

// Every shipped declaration's execute stages declare today's outcome behaviour as rules, one for every outcome of the
// stage's result schema: the test author's test_right and no_tests keep the tree and need their member, test_right
// only answering a test_wrong and no_tests never; dev.repo v9's implementer's done changes the tree but for an empty
// commit right after the test author's done or test_right, rerun keeps the tree only after a red merged check and
// recheck only after a failed check; since v12 (task 20166) implement's done hands its protected edits on as
// protected_edit, and the test author's done may leave the tree unchanged right after one, refusing the edit;
// agent.run's done needs its output and its declined its reason.
func TestShippedDeclarationsDeclareTodaysOutcomeRules(t *testing.T) {
	decls, err := worktype.Load(shipped.AllWorkTypes(t))
	must(t, err)
	want := shippedRules()
	if got := len(decls); got != len(want) {
		t.Fatalf("%d shipped declarations, want %d", got, len(want))
	}
	for _, d := range decls {
		stages := want[string(d.Ref.Name)]
		if stages == nil {
			t.Fatalf("an unexpected shipped declaration %s", d.Ref.Name)
		}
		for _, s := range d.Decl.Stages {
			if s.Agent == nil {
				continue
			}
			outcomes, ok := stages[string(s.ID)]
			if !ok {
				t.Fatalf("%s has an unexpected execute stage %s", d.Ref.Name, s.ID)
			}
			if got, wantKeys := slices.Sorted(maps.Keys(s.Agent.Outcomes)), slices.Sorted(maps.Keys(outcomes)); !slices.Equal(got, wantKeys) {
				t.Errorf("%s %s declares rules for %v, want %v", d.Ref.Name, s.ID, got, wantKeys)
				continue
			}
			for outcome, raw := range outcomes {
				var rule contract.OutcomeRule
				must(t, json.Unmarshal(encode(t, raw), &rule))
				if got := normalRule(s.Agent.Outcomes[outcome]); !reflect.DeepEqual(got, normalRule(rule)) {
					t.Errorf("%s %s.%s rule %s, want %s", d.Ref.Name, s.ID, outcome, encode(t, got), encode(t, normalRule(rule)))
				}
			}
		}
	}
}

// A declared rule names only what the declaration has: an outcome of its stage's result schema, members that schema
// declares (never status), and in only_after, not_after and tree_policy_after a stage of the declaration with an
// outcome that stage can produce. Each refusal names the stage and what it got wrong.
func TestOutcomeRulesNameOnlyDeclaredMembersAndOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		edit     func(t *testing.T, d map[string]any)
		mentions []string
	}{
		{"a rule for an outcome the schema lacks", func(t *testing.T, d map[string]any) {
			agentOf(t, d, "implement")["outcomes"].(map[string]any)["approve"] = map[string]any{"tree_policy": "any"}
		}, []string{"implement", "approve"}},
		{"a required member the schema lacks", func(t *testing.T, d map[string]any) {
			ruleOf(t, d, "write_tests", "test_right")["required_members"] = []any{"test_right", "verdict"}
		}, []string{"write_tests", "verdict"}},
		{"status as a required member", func(t *testing.T, d map[string]any) {
			ruleOf(t, d, "write_tests", "done")["required_members"] = []any{"status"}
		}, []string{"write_tests", "status"}},
		{"only_after an outcome its stage cannot produce", func(t *testing.T, d map[string]any) {
			ruleOf(t, d, "implement", "rerun")["only_after"] = after("integrate", "rejected")
		}, []string{"implement", "rejected"}},
		{"only_after a stage the declaration lacks", func(t *testing.T, d map[string]any) {
			ruleOf(t, d, "implement", "rerun")["only_after"] = after("merge", "failed")
		}, []string{"implement", "merge"}},
		{"not_after an outcome its stage cannot produce", func(t *testing.T, d map[string]any) {
			ruleOf(t, d, "write_tests", "no_tests")["not_after"] = after("implement", "test_right")
		}, []string{"write_tests", "test_right"}},
		{"tree_policy_after an outcome its stage cannot produce", func(t *testing.T, d map[string]any) {
			ruleOf(t, d, "implement", "done")["tree_policy_after"] = []any{after("write_tests", "rerun", "empty_commit")}
		}, []string{"implement", "rerun"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := withRules(t, shippedDoc(t, "dev.repo"))
			tc.edit(t, d)
			_, err := loadNamed(t, d)
			if err == nil {
				t.Fatal("the declaration loaded")
			}
			for _, word := range tc.mentions {
				if !strings.Contains(err.Error(), word) {
					t.Errorf("load = %v, want a refusal naming %s", err, word)
				}
			}
		})
	}

	t.Run("today's rules load", func(t *testing.T) {
		decls, err := loadNamed(t, withRules(t, shippedDoc(t, "dev.repo")))
		must(t, err)
		impl, _ := decls[0].Graph.Stage("implement")
		if impl.Agent == nil || len(impl.Agent.Outcomes) != 5 {
			t.Fatalf("implement %+v, want its five rules kept", impl.Agent)
		}
	})
}

// A tree policy is the rw-main harvest's: a rule of a stage on any other workspace kind (dev.repo's read-only review)
// that sets tree_policy or tree_policy_after is refused, naming the stage.
func TestTreePolicyOnlyOnRwMainStages(t *testing.T) {
	for name, edit := range map[string]func(rule map[string]any){
		"tree_policy":       func(rule map[string]any) { rule["tree_policy"] = "changed" },
		"tree_policy_after": func(rule map[string]any) { rule["tree_policy_after"] = []any{after("implement", "done", "any")} },
	} {
		t.Run(name, func(t *testing.T) {
			d := withRules(t, shippedDoc(t, "dev.repo"))
			edit(ruleOf(t, d, "review", "approve"))
			_, err := loadNamed(t, d)
			if err == nil || !strings.Contains(err.Error(), "review") || !strings.Contains(err.Error(), name) {
				t.Fatalf("load = %v, want a refusal naming review and %s", err, name)
			}
		})
	}
}

// protected_edit = "return" sits only on a stage a protected_return edge leaves: on the test author, on the read-only
// review, or on dev.repo-lite's implement (no such edge), it is refused, naming the stage and protected_edit.
func TestProtectedReturnOnlyWhereAProtectedReturnEdgeLeaves(t *testing.T) {
	for _, tc := range []struct{ name, decl, stage, outcome string }{
		{"the test author", "dev.repo", "write_tests", "done"},
		{"the read-only review", "dev.repo", "review", "approve"},
		{"an implementer without the edge", "dev.repo-lite", "implement", "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := withRules(t, shippedDoc(t, tc.decl))
			ruleOf(t, d, tc.stage, tc.outcome)["protected_edit"] = "return"
			_, err := loadNamed(t, d)
			if err == nil || !strings.Contains(err.Error(), tc.stage) || !strings.Contains(err.Error(), "protected_edit") {
				t.Fatalf("load = %v, want a refusal naming %s and protected_edit", err, tc.stage)
			}
		})
	}
}

// A released declaration stored before its stages declared rules still loads, for the history of the tasks pinned
// to it: dev.repo and research without any outcomes member. Such a declaration had no protected handoff either (its
// edges need a return rule, task 20166), so dev.repo's go with its rules. Config's own declarations must declare them
// (step5).
func TestStoredDeclarationsWithoutOutcomeRulesStillLoad(t *testing.T) {
	for _, name := range []string{"dev.repo", "research", "agent.run"} {
		t.Run(name, func(t *testing.T) {
			d := shippedDoc(t, name)
			for _, s := range d["stages"].([]any) {
				if a, ok := s.(map[string]any)["agent"].(map[string]any); ok {
					delete(a, "outcomes")
				}
			}
			var edges []any
			for _, e := range d["edges"].([]any) {
				if handoff, _ := e.(map[string]any)["protected_return"].(bool); !handoff {
					edges = append(edges, e)
				}
			}
			d["edges"] = edges
			decls, err := loadNamed(t, d)
			must(t, err)
			for _, s := range decls[0].Decl.Stages {
				if s.Agent != nil && len(s.Agent.Outcomes) != 0 {
					t.Errorf("stage %s carries rules %v it never declared", s.ID, s.Agent.Outcomes)
				}
			}
		})
	}
}
