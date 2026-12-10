package harvest_test

// A repo's own ignore rules never decide whether Faro can leave out its owner marker: a repo that ignores
// .faro-owner (seen 2026-12-07 on #1516, where every harvest failed) harvests as any other.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// ignoringOwner is each way a repo can ignore the owner marker: its root .gitignore by name, anchored or by a
// pattern, or Faro's clone's own info/exclude, which git reads for a harvest with that clone as git dir.
var ignoringOwner = []struct {
	name      string
	gitignore string
	exclude   string
}{
	{name: "by name", gitignore: "*.log\n.faro-owner\n"},
	{name: "anchored", gitignore: "*.log\n/.faro-owner\n"},
	{name: "by a pattern", gitignore: "*.log\n.faro-*\n"},
	{name: "in the clone's info/exclude", gitignore: "*.log\n", exclude: ".faro-owner\n"},
}

// newIgnoringFixture is newFixture whose repo has gitignore as its root .gitignore and, when set, exclude as its
// clone's info/exclude.
func newIgnoringFixture(t *testing.T, gitignore, exclude string) fixture {
	t.Helper()
	f := newFixture(t, map[string]string{".gitignore": gitignore})
	if exclude != "" {
		must(t, os.WriteFile(filepath.Join(f.clone, ".git", "info", "exclude"), []byte(exclude), 0o644))
	}
	return f
}

func TestHarvestSucceedsInARepoThatIgnoresTheOwnerMarker(t *testing.T) {
	for _, tc := range ignoringOwner {
		t.Run(tc.name, func(t *testing.T) {
			f := newIgnoringFixture(t, tc.gitignore, tc.exclude)
			writeFiles(t, f.ws, map[string]string{
				"src/main.go": "package main\n\nfunc main() {}\n",
				"src/new.go":  "package main\n\nvar added = 1\n",
				"debug.log":   "ignored\n",
			})
			out, err := harvest.Harvest(livewait.Context(t), f.request(t))
			if err != nil {
				t.Fatalf("harvest in a repo ignoring the owner marker: %v", err)
			}
			if out == nil {
				t.Fatal("a changed tree recorded no output")
			}
			if got := ref(t, f.clone, outRef); got != string(out.Commit) {
				t.Errorf("%s = %q, want the commit %s", outRef, got, out.Commit)
			}
			changed := git(t, f.clone, "diff-tree", "--no-commit-id", "--name-only", "-r", string(f.base), string(out.Commit))
			equalText(t, "changed paths", changed, "src/main.go\nsrc/new.go")
			tree := treeOf(t, f.clone, string(out.Commit))
			if tree["src/new.go"] != (treeEntry{"100644", "package main\n\nvar added = 1"}) {
				t.Errorf("src/new.go recorded as %+v", tree["src/new.go"])
			}
			for _, gone := range []string{ownerMarker, "debug.log"} {
				if _, ok := tree[gone]; ok {
					t.Errorf("%s is in the recorded tree", gone)
				}
			}
		})
	}
}

// An ignoring repo's unchanged tree is still the ordinary answer for an unchanged tree, never a failure.
func TestHarvestOfAnUnchangedTreeInARepoThatIgnoresTheOwnerMarker(t *testing.T) {
	tc := ignoringOwner[0]
	t.Run("done", func(t *testing.T) {
		f := newIgnoringFixture(t, tc.gitignore, tc.exclude)
		out, err := harvest.Harvest(livewait.Context(t), f.request(t))
		_ = refused(t, f, out, err, contract.FailureClassHarvestRefused, "no_change")
	})
	t.Run("blocked", func(t *testing.T) {
		f := newIgnoringFixture(t, tc.gitignore, tc.exclude)
		req := f.request(t)
		req.TreePolicy = contract.TreePolicyAny
		out, err := harvest.Harvest(livewait.Context(t), req)
		if err != nil || out != nil {
			t.Fatalf("harvest = %+v, %v; want nothing for an unchanged blocked tree", out, err)
		}
		if got := ref(t, f.clone, outRef); got != "" {
			t.Errorf("an unchanged tree left %s at %s", outRef, got)
		}
	})
}

// Integrate's snapshot leaves out the owner marker and the paths it is given whatever the repo ignores: here the
// repo ignores both the marker and OpenSpec's archive folder, which integrate never lands.
func TestSnapshotInARepoThatIgnoresWhatItLeavesOut(t *testing.T) {
	const archive = "openspec/changes/archive"
	for _, tc := range ignoringOwner {
		t.Run(tc.name, func(t *testing.T) {
			f := newIgnoringFixture(t, tc.gitignore+archive+"/\n", tc.exclude)
			writeFiles(t, f.ws, map[string]string{
				"src/main.go":                         "package main // archived\n",
				"openspec/specs/x/spec.md":            "spec\n",
				archive + "/2026-12-07-x/proposal.md": "archived\n",
			})
			req := f.request(t)
			tree, err := harvest.Snapshot(livewait.Context(t), req, archive)
			if err != nil {
				t.Fatalf("snapshot in a repo ignoring what it leaves out: %v", err)
			}
			if got := ref(t, f.clone, outRef); got != "" {
				t.Errorf("a snapshot wrote %s at %s", outRef, got)
			}
			changed := git(t, f.clone, "diff-tree", "--name-only", "-r", string(f.base)+"^{tree}", string(tree))
			equalText(t, "changed paths", changed, "openspec/specs/x/spec.md\nsrc/main.go")
		})
	}
}
