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

// A protected output path is the test author's work, returned rather than refused only when it is a test: with
// DropProtected the harvest leaves an edit of such a path out of its commit and reports it in Dropped, and when the
// repo contract declares test_paths, an edit of a protected output path outside them (a contract the test author
// wrote) is refused permission_violation naming it. Without test_paths every protected output path is a test; without
// DropProtected each one is refused.
func TestHarvestReturnsOnlyDeclaredTestPaths(t *testing.T) {
	const test, apiContract = "acceptance/a_test.go", "api/contract.json"
	written := map[string]string{test: "package acceptance // want 2\n", apiContract: "{\"version\": 1}\n"}
	exact := []contract.RelPath{apiContract, test}
	for _, tc := range []struct {
		name      string
		drop      bool
		testPaths []contract.RelPath
		edits     map[string]string
		dropped   []string
		refusal   string
	}{
		{"a test edit within test_paths", true, []contract.RelPath{"acceptance"},
			map[string]string{test: "package acceptance // want 1\n"}, []string{test}, ""},
		{"a contract edit outside test_paths", true, []contract.RelPath{"acceptance"},
			map[string]string{test: "package acceptance // want 1\n", apiContract: "{\"version\": 2}\n"}, nil, apiContract},
		{"no test_paths declared", true, nil,
			map[string]string{test: "package acceptance // want 1\n", apiContract: "{\"version\": 2}\n"},
			[]string{test, apiContract}, ""},
		{"refused without DropProtected", false, []contract.RelPath{"acceptance"},
			map[string]string{test: "package acceptance // want 1\n"}, nil, test},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, written)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // the code\n"})
			writeFiles(t, f.ws, tc.edits)
			req := f.request(t)
			req.ProtectedExact, req.DropProtected, req.TestPaths = exact, tc.drop, tc.testPaths
			out, err := harvest.Harvest(livewait.Context(t), req)
			if tc.refusal != "" {
				r := refused(t, f, out, err, contract.FailureClassPermissionViolation, "protected")
				equal(t, "the refused path", r.Path, tc.refusal)
				return
			}
			if err != nil || out == nil || out.Dropped == nil {
				t.Fatalf("harvest = %+v, %v; want the code recorded and the protected edits dropped", out, err)
			}
			got := slices.Clone(out.Dropped.Paths)
			slices.Sort(got)
			want := slices.Clone(tc.dropped)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("dropped %v, want %v", got, want)
			}
			if !strings.Contains(out.Dropped.Diff, "+package acceptance // want 1") {
				t.Errorf("the dropped diff %q lacks the test edit", out.Dropped.Diff)
			}
			tree := treeOf(t, f.clone, string(out.Commit))
			equal(t, "the recorded code", tree["src/main.go"].data, "package main // the code")
			equal(t, "the test as its author wrote it", tree[test].data, "package acceptance // want 2")
		})
	}
}

// A run whose only change is a protected test it returns has nothing else to record, yet is no unchanged tree: under
// the changed policy the harvest records an empty commit on the base and reports the dropped edit, never
// harvest_refused(no_change), so the return carries its diff.
func TestHarvestOfAProtectedTestEditAloneRecordsAnEmptyCommitWithTheDrop(t *testing.T) {
	const test = "acceptance/a_test.go"
	f := newFixture(t, map[string]string{test: "package acceptance // want 2\n"})
	writeFiles(t, f.ws, map[string]string{test: "package acceptance // want 1\n"})
	req := f.request(t)
	req.ProtectedExact, req.DropProtected = []contract.RelPath{test}, true
	out, err := harvest.Harvest(livewait.Context(t), req)
	if err != nil || out == nil || out.Dropped == nil {
		t.Fatalf("harvest = %+v, %v; want an empty commit with the test edit dropped", out, err)
	}
	if !slices.Equal(out.Dropped.Paths, []string{test}) || !strings.Contains(out.Dropped.Diff, "+package acceptance // want 1") {
		t.Errorf("dropped %+v, want %s with its edit", *out.Dropped, test)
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
