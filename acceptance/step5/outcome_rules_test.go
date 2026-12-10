package step5_test

// declared-stage-outcomes: a declaration config loads as active declares a rule for every outcome of each execute
// stage's result schema, and each rule of an rw-main stage its tree policy, so no run of it is judged by a default.

import (
	"strings"
	"testing"
)

// An active declaration whose execute stage declares no outcomes, or no rule for one of its schema's outcomes, fails
// config load naming the stage and what it lacks; an rw-main stage's rule without a tree_policy does too; with every
// rule declared the config loads.
func TestConfigRefusesAnActiveDeclarationWithoutOutcomeRules(t *testing.T) {
	skills := t.TempDir()
	for _, tc := range []struct {
		name     string
		edit     func(stages []any)
		mentions []string
	}{
		{"no outcomes", func(s []any) { delete(agentObject(s, 0), "outcomes") }, []string{"execute", "outcomes"}},
		{"no rule for blocked", func(s []any) {
			agentObject(s, 0)["outcomes"] = map[string]any{"done": map[string]any{}}
		}, []string{"execute", "blocked"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := load(t, configTOML(t, skills, researchTypesDir(t, tc.edit)))
			if err == nil {
				t.Fatal("the config loaded")
			}
			for _, word := range tc.mentions {
				if !strings.Contains(err.Error(), word) {
					t.Errorf("load = %v, want a refusal naming %s", err, word)
				}
			}
		})
	}

	t.Run("every rule declared", func(t *testing.T) {
		_, err := load(t, configTOML(t, skills, researchTypesDir(t, func(s []any) {
			agentObject(s, 0)["outcomes"] = map[string]any{"done": map[string]any{}, "blocked": map[string]any{}}
		})))
		check(t, err)
	})

	t.Run("an rw-main rule without a tree policy", func(t *testing.T) {
		const dev = "\n[roles.dev]\npermission_ceiling = [\"ro\", \"rw\"]\nwork_types = [\"survey\"]\n"
		_, err := loadWithTypes(t, configTOML(t, skills, rwSurveyDir(t))+dev+harvestSettings)
		check(t, err)
		dir := rwSurveyDirWith(t, map[string]any{"done": map[string]any{}, "blocked": map[string]any{"tree_policy": "any"}})
		_, err = loadWithTypes(t, configTOML(t, skills, dir)+dev+harvestSettings)
		if err == nil || !strings.Contains(err.Error(), "execute") || !strings.Contains(err.Error(), "tree_policy") {
			t.Fatalf("load = %v, want a refusal naming execute and tree_policy", err)
		}
	})
}
