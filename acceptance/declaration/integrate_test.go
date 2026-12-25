package declaration_test

// The integrate stage's loader rules (task 2260): it holds the task's primary repo lease, so at most one integrate
// run per repo is admitted at a time; it takes a check stage's result alone; it sets its own sub-object and no other;
// and only a writable execute stage or a check stage takes its result as input. Since task 48775 integrate runs no
// check: its sub-object names no image, its outcomes are landed, skipped, conflict and unchecked (conflict_protected
// where a protected_return edge routes it), never failed, and a check stage may read it (the merged check).

import (
	"strings"
	"testing"
)

// The shipped dev.repo's integrate stage loads; each breaker of an integrate rule is refused naming the stage or the
// outcome. INV-3
func TestIntegrateStageLoaderRules(t *testing.T) {
	_, err := loadNamed(t, shippedDoc(t, "dev.repo"))
	must(t, err)
	sub := func() map[string]any { return map[string]any{"params": map[string]any{}} }
	checkSub := func() map[string]any { return map[string]any{"image": "repo-toolchain", "params": map[string]any{}} }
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
		{"with a check sub-object too", "integrate", set("integrate", "check", func() any { return checkSub() })},
		{"without its sub-object", "integrate", set("integrate", "integrate", func() any { return nil })},
		{"its sub-object naming the image of a check it no longer runs", "integrate", set("integrate", "integrate",
			func() any { return checkSub() })},
		{"its sub-object on a check stage", "check", set("check", "integrate", func() any { return sub() })},
		{"its result read by a read-only stage", "review", set("review", "input_from",
			func() any { return []any{"implement", "integrate"} })},
		{"the merged check reading the delivery", "merged_check", set("merged_check", "input_from",
			func() any { return []any{"deliver"} })},
		{"an edge on integrate's retired failed", "failed", func(t *testing.T, d map[string]any) {
			d["edges"] = append(d["edges"].([]any), map[string]any{"from": "integrate", "on": "failed",
				"to":             map[string]any{"stage": "implement", "gate": nil, "end": nil},
				"max_traversals": 1, "exhausted": map[string]any{"gate": nil, "end": "integrate_failed"}})
		}},
		{"no edge for integrate's unchecked", "unchecked", func(t *testing.T, d map[string]any) {
			var kept []any
			for _, e := range d["edges"].([]any) {
				if m := e.(map[string]any); m["from"] != "integrate" || m["on"] != "unchecked" {
					kept = append(kept, e)
				}
			}
			d["edges"] = kept
			terminal := []any{}
			for _, o := range d["terminal_outcomes"].([]any) {
				if o != "unchecked_exhausted" {
					terminal = append(terminal, o)
				}
			}
			d["terminal_outcomes"] = terminal
		}},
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

// AC-2: an integrate stage's unchecked edge is exempt from the bounded-cycle rule, so integrate -> unchecked ->
// merged_check -> passed -> integrate loads without max_traversals; any other unbounded cycle (such as
// integrate/conflict -> implement -> check -> review -> deliver -> integrate, or merged_check/failed without a bound)
// is still refused. INV-3
func TestUnboundedUncheckedCycleLoadsWhileOtherUnboundedCyclesAreRefused(t *testing.T) {
	// Start from released v18 (which bounded integrate/unchecked) and drop its bound: it must load.
	d := releasedDoc(t, "dev.repo", 18)
	u := edgeOf(t, d, "integrate", "unchecked")
	delete(u, "max_traversals")
	delete(u, "exhausted")
	var terms []any
	for _, o := range d["terminal_outcomes"].([]any) {
		if o != "unchecked_exhausted" {
			terms = append(terms, o)
		}
	}
	d["terminal_outcomes"] = terms
	decls, err := loadNamed(t, d)
	must(t, err)
	if _, _, bounded := decls[0].Graph.Bound("integrate", "unchecked"); bounded {
		t.Fatal("integrate/unchecked loaded as bounded, want unbounded")
	}

	// Dropping merged_check/failed's bound leaves an unbounded cycle (merged_check -> implement -> ... -> integrate ->
	// unchecked -> merged_check, or via implement/rerun -> merged_check/integrate): still refused!
	d2 := releasedDoc(t, "dev.repo", 18)
	f := edgeOf(t, d2, "merged_check", "failed")
	delete(f, "max_traversals")
	delete(f, "exhausted")
	var terms2 []any
	for _, o := range d2["terminal_outcomes"].([]any) {
		if o != "integrate_failed" {
			terms2 = append(terms2, o)
		}
	}
	d2["terminal_outcomes"] = terms2
	if _, err := loadNamed(t, d2); err == nil {
		t.Fatal("an unbounded cycle through merged_check/failed loaded, want refusal")
	}
}
