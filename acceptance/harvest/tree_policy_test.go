package harvest_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// declared-stage-outcomes: the harvest takes one tree policy, the outcome's as the job resolved it, instead of a flag
// per outcome. Each policy over an unchanged and over a changed tree: changed refuses the unchanged tree as no_change
// with nothing written; unchanged refuses the changed tree as invalid_output with no ref and records nothing for an
// unchanged one; any records only the changed tree; empty_commit records the unchanged tree as an empty commit on the
// base, under the run's out ref.
func TestHarvestTreePolicies(t *testing.T) {
	type want int
	const (
		nothing want = iota
		recorded
		emptyCommit
		noChange
		changedRefused
	)
	for _, tc := range []struct {
		policy  contract.TreePolicy
		changed bool
		want    want
	}{
		{contract.TreePolicyChanged, false, noChange},
		{contract.TreePolicyChanged, true, recorded},
		{contract.TreePolicyUnchanged, false, nothing},
		{contract.TreePolicyUnchanged, true, changedRefused},
		{contract.TreePolicyAny, false, nothing},
		{contract.TreePolicyAny, true, recorded},
		{contract.TreePolicyEmptyCommit, false, emptyCommit},
		{contract.TreePolicyEmptyCommit, true, recorded},
	} {
		name := string(tc.policy) + " unchanged"
		if tc.changed {
			name = string(tc.policy) + " changed"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			if tc.changed {
				writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // changed\n"})
			}
			req := f.request(t)
			req.TreePolicy = tc.policy
			before := objects(t, f.clone)
			out, err := harvest.Harvest(livewait.Context(t), req)
			switch tc.want {
			case nothing:
				if err != nil || out != nil {
					t.Fatalf("harvest = %+v, %v; want no output and no error", out, err)
				}
				if got := ref(t, f.clone, outRef); got != "" {
					t.Errorf("an unrecorded tree left %s at %s", outRef, got)
				}
			case noChange:
				_ = refused(t, f, out, err, contract.FailureClassHarvestRefused, "no_change")
				if after := objects(t, f.clone); after != before {
					t.Errorf("an unchanged tree left %d objects in the clone, %d before", after, before)
				}
			case changedRefused:
				_ = refused(t, f, out, err, contract.FailureClassInvalidOutput, "changed")
			case recorded:
				if err != nil || out == nil {
					t.Fatalf("harvest = %+v, %v; want the changed tree recorded", out, err)
				}
				equal(t, "the recorded change", treeOf(t, f.clone, string(out.Commit))["src/main.go"].data, "package main // changed")
				equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
			case emptyCommit:
				if err != nil || out == nil {
					t.Fatalf("harvest = %+v, %v; want an empty commit", out, err)
				}
				equal(t, "the empty commit's parent", git(t, f.clone, "rev-parse", string(out.Commit)+"^"), string(f.base))
				equal(t, "the empty commit's tree", git(t, f.clone, "rev-parse", string(out.Commit)+"^{tree}"),
					git(t, f.clone, "rev-parse", string(f.base)+"^{tree}"))
				equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
				equal(t, "output base", out.Base, f.base)
			}
		})
	}
}

// In drop mode (the outcome's rule returns protected edits, task 20166) the harvest leaves every protected path
// the tree changes out of its commit and reports it in ProtectedEdits: a path under the repo contract's protected_paths (a
// contract, matched by component) as much as a protected output's exact path (a test); the commit records the rest of
// the tree. Refusing protected edits, each one is refused permission_violation naming it.
func TestHarvestDropsEveryProtectedPathWhenTheRuleReturns(t *testing.T) {
	const test, apiContract = "acceptance/a_test.go", "contracts/api.json"
	written := map[string]string{test: "package acceptance // want 2\n", apiContract: "{\"version\": 1}\n"}
	for _, tc := range []struct {
		name    string
		drop    bool
		edits   map[string]string
		dropped []string
		refusal string
	}{
		{"a protected output's test", true, map[string]string{test: "package acceptance // want 1\n"}, []string{test}, ""},
		{"a contract under protected_paths", true, map[string]string{apiContract: "{\"version\": 2}\n"}, []string{apiContract}, ""},
		{"both at once", true, map[string]string{test: "package acceptance // want 1\n", apiContract: "{\"version\": 2}\n"},
			[]string{test, apiContract}, ""},
		{"a contract refused in refuse mode", false, map[string]string{apiContract: "{\"version\": 2}\n"}, nil, apiContract},
		{"a test refused in refuse mode", false, map[string]string{test: "package acceptance // want 1\n"}, nil, test},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, written)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // the code\n"})
			writeFiles(t, f.ws, tc.edits)
			req := f.request(t)
			req.Protected, req.ProtectedExact = []contract.RelPath{"contracts"}, []contract.RelPath{test}
			if tc.drop {
				req.OnProtected = harvest.DropProtected
			}
			out, err := harvest.Harvest(livewait.Context(t), req)
			if tc.refusal != "" {
				r := refused(t, f, out, err, contract.FailureClassPermissionViolation, "protected")
				equal(t, "the refused path", r.Path, tc.refusal)
				return
			}
			if err != nil || out == nil || out.ProtectedEdits == nil {
				t.Fatalf("harvest = %+v, %v; want the code recorded and the protected edits dropped", out, err)
			}
			got := slices.Clone(out.ProtectedEdits.Paths)
			slices.Sort(got)
			want := slices.Clone(tc.dropped)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("dropped %v, want %v", got, want)
			}
			for path, content := range tc.edits {
				if line := "+" + strings.TrimSuffix(content, "\n"); !strings.Contains(out.ProtectedEdits.Diff, line) {
					t.Errorf("the dropped diff %q lacks %s's edit %q", out.ProtectedEdits.Diff, path, line)
				}
			}
			tree := treeOf(t, f.clone, string(out.Commit))
			equal(t, "the recorded code", tree["src/main.go"].data, "package main // the code")
			equal(t, "the test as its author wrote it", tree[test].data, "package acceptance // want 2")
			equal(t, "the contract as main has it", tree[apiContract].data, "{\"version\": 1}")
			equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
		})
	}
}

// A run whose only change is a protected path it hands on has nothing else to record, yet is no unchanged tree: under
// the changed policy the harvest records an empty commit on the base and reports the dropped edit, never
// harvest_refused(no_change), so the handoff carries its diff.
func TestHarvestOfAProtectedEditAloneRecordsAnEmptyCommitWithTheDrop(t *testing.T) {
	const apiContract = "contracts/api.json"
	f := newFixture(t, map[string]string{apiContract: "{\"version\": 1}\n"})
	writeFiles(t, f.ws, map[string]string{apiContract: "{\"version\": 2}\n"})
	req := f.request(t)
	req.Protected, req.OnProtected = []contract.RelPath{"contracts"}, harvest.DropProtected
	out, err := harvest.Harvest(livewait.Context(t), req)
	if err != nil || out == nil || out.ProtectedEdits == nil {
		t.Fatalf("harvest = %+v, %v; want an empty commit with the contract edit dropped", out, err)
	}
	if !slices.Equal(out.ProtectedEdits.Paths, []string{apiContract}) || !strings.Contains(out.ProtectedEdits.Diff, "+{\"version\": 2}") {
		t.Errorf("dropped %+v, want %s with its edit", *out.ProtectedEdits, apiContract)
	}
	equal(t, "the empty commit's tree", git(t, f.clone, "rev-parse", string(out.Commit)+"^{tree}"),
		git(t, f.clone, "rev-parse", string(f.base)+"^{tree}"))
	equal(t, "the empty commit's parent", git(t, f.clone, "rev-parse", string(out.Commit)+"^"), string(f.base))
	equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
}

func equal[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}
