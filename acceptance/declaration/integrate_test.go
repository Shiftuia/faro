package declaration_test

// The integrate stage's loader rules (task 2260): it holds the task's primary repo lease, so at most one integrate
// run per repo is admitted at a time; it takes a check stage's result alone; it sets its own sub-object and no other;
// and only a writable execute stage takes its result as input.

import (
	"strings"
	"testing"
)

// The shipped dev.repo's integrate stage loads; each breaker of an integrate rule is refused naming the stage. INV-3
func TestIntegrateStageLoaderRules(t *testing.T) {
	_, err := loadNamed(t, shippedDoc(t, "dev.repo"))
	must(t, err)
	sub := func() map[string]any { return map[string]any{"image": "repo-toolchain", "params": map[string]any{}} }
	set := func(stageID, key string, value func() any) func(t *testing.T, d map[string]any) {
		return func(t *testing.T, d map[string]any) { stage(t, d, stageID)[key] = value() }
	}
	for _, tc := range []struct {
		name, mention string
		edit          func(t *testing.T, d map[string]any)
	}{
		{"without a repo lease", "integrate", set("integrate", "repo_lease", func() any { return nil })},
		{"leasing a configured repo", "integrate", set("integrate", "repo_lease",
			func() any { return map[string]any{"from": "config", "repo_id": "hostres"} })},
		{"taking implement's output", "integrate", set("integrate", "input_from", func() any { return []any{"implement"} })},
		{"taking no input", "integrate", set("integrate", "input_from", func() any { return []any{} })},
		{"with a check sub-object too", "integrate", set("integrate", "check", func() any { return sub() })},
		{"without its sub-object", "integrate", set("integrate", "integrate", func() any { return nil })},
		{"its sub-object on a check stage", "check", set("check", "integrate", func() any { return sub() })},
		{"its result read by a read-only stage", "review", set("review", "input_from",
			func() any { return []any{"implement", "integrate"} })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := shippedDoc(t, "dev.repo")
			tc.edit(t, d)
			if _, err := loadNamed(t, d); err == nil || !strings.Contains(err.Error(), tc.mention) {
				t.Fatalf("load = %v, want a refusal naming %s", err, tc.mention)
			}
		})
	}
}
