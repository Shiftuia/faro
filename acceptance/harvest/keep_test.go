package harvest_test

// A protected refusal keeps its tree (task 70469): in KeepProtected mode a tree whose only refusal is protected edits
// is recorded whole, protected edits included, on the out ref, and the output names them; every other refusal stays
// as in refuse mode. Overlay is the one step that takes paths from one commit onto another.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

const (
	keptContract = "contracts/api.json"
	keptTest     = "acceptance/a_test.go"
)

// keepFixture is a fixture whose base holds keptContract and keptTest, with its request in keep mode protecting
// "contracts" beside the fixture's own entries and keptTest exactly.
func keepFixture(t *testing.T) (fixture, harvest.Request) {
	t.Helper()
	f := newFixture(t, map[string]string{keptContract: "{\"version\": 1}\n", keptTest: "package acceptance // want 2\n"})
	req := f.request(t)
	req.Protected = append(slices.Clone(protected), "contracts")
	req.ProtectedExact, req.OnProtected = []contract.RelPath{keptTest}, harvest.KeepProtected
	return f, req
}

// Keep mode records the whole tree as one commit on the base under the out ref: the code beside every protected edit
// (a contract, an exact test, an anchored doc and a deleted testdata file), named in git's order with their diff.
func TestKeepModeRecordsTheWholeTreeWithItsProtectedEdits(t *testing.T) {
	f, req := keepFixture(t)
	writeFiles(t, f.ws, map[string]string{
		"src/main.go": "package main // the code\n", keptContract: "{\"version\": 2}\n",
		keptTest: "package acceptance // want 1\n", "docs/guide.md": "a new guide\n",
	})
	must(t, os.Remove(filepath.Join(f.ws, "pkg", "x", "testdata", "case.txt")))
	out, err := harvest.Harvest(livewait.Context(t), req)
	if err != nil || out == nil || out.ProtectedEdits == nil {
		t.Fatalf("harvest = %+v, %v; want the whole tree recorded with its protected edits named", out, err)
	}
	want := []string{keptTest, keptContract, "docs/guide.md", "pkg/x/testdata/case.txt"}
	if !slices.Equal(out.ProtectedEdits.Paths, want) {
		t.Errorf("protected edits %q, want %q in git's order", out.ProtectedEdits.Paths, want)
	}
	for _, line := range []string{"diff --git a/" + keptContract, "-{\"version\": 1}", "+{\"version\": 2}",
		"+package acceptance // want 1", "+a new guide", "-case"} {
		if !strings.Contains(out.ProtectedEdits.Diff, line) {
			t.Errorf("the protected diff %q lacks %q", out.ProtectedEdits.Diff, line)
		}
	}
	if strings.Contains(out.ProtectedEdits.Diff, "src/main.go") {
		t.Errorf("the protected diff %q holds the unprotected code", out.ProtectedEdits.Diff)
	}
	equal(t, "the commit's parent", git(t, f.clone, "rev-parse", string(out.Commit)+"^"), string(f.base))
	equal(t, "the output's base", out.Base, f.base)
	equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
	tree := treeOf(t, f.clone, string(out.Commit))
	equal(t, "the recorded code", tree["src/main.go"].data, "package main // the code")
	equal(t, "the recorded contract", tree[keptContract].data, "{\"version\": 2}")
	equal(t, "the recorded test", tree[keptTest].data, "package acceptance // want 1")
	equal(t, "the recorded guide", tree["docs/guide.md"].data, "a new guide")
	if _, ok := tree["pkg/x/testdata/case.txt"]; ok {
		t.Error("the recorded tree still holds the deleted testdata file")
	}
}

// Keep mode on a tree with no protected edit is an ordinary harvest: no protected edits named.
func TestKeepModeWithoutAProtectedEditIsAnOrdinaryHarvest(t *testing.T) {
	f, req := keepFixture(t)
	writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // the code\n"})
	out, err := harvest.Harvest(livewait.Context(t), req)
	if err != nil || out == nil {
		t.Fatalf("harvest = %+v, %v; want the code recorded", out, err)
	}
	if out.ProtectedEdits != nil {
		t.Errorf("protected edits %+v, want none", *out.ProtectedEdits)
	}
	equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
}

// Keep mode keeps nothing a refuse-mode harvest would refuse for another reason: a secret beside the protected edit,
// a gitlink, or a tree over the limits is refused as before and writes no out ref.
func TestKeepModeStillRefusesASecretAGitlinkOrTheLimits(t *testing.T) {
	block, _ := privateKey()
	for _, tc := range []struct {
		name          string
		edit          func(t *testing.T, ws string, req *harvest.Request)
		class         contract.FailureClass
		reason, path  string
		pathSensitive bool
	}{
		{"a secret", func(t *testing.T, ws string, _ *harvest.Request) {
			writeFiles(t, ws, map[string]string{"notes/key.pem": "# fixture\n" + block + "\n"})
		}, contract.FailureClassSecretInOutput, "secret", "", false},
		{"a gitlink", func(t *testing.T, ws string, _ *harvest.Request) {
			dir := filepath.Join(ws, "vendor", "sub")
			writeFiles(t, dir, map[string]string{"lib.go": "package lib\n"})
			git(t, dir, "init", "-q")
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-qm", "nested")
		}, contract.FailureClassHarvestRefused, "gitlink", "vendor/sub", true},
		{"the limits", func(_ *testing.T, _ string, req *harvest.Request) {
			req.Limits.MaxChangedFiles = 1
		}, contract.FailureClassHarvestRefused, "limit", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, req := keepFixture(t)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // the code\n", keptContract: "{\"version\": 2}\n"})
			tc.edit(t, f.ws, &req)
			out, err := harvest.Harvest(livewait.Context(t), req)
			r := refused(t, f, out, err, tc.class, tc.reason)
			if tc.pathSensitive && strings.TrimSuffix(r.Path, "/") != tc.path {
				t.Errorf("refusal names %q, want %q", r.Path, tc.path)
			}
		})
	}
}

// commitOn commits files onto parent in f's clone (a value "" deletes the path) and returns the commit, leaving the
// clone's main checked out.
func commitOn(t *testing.T, f fixture, parent contract.GitSHA, files map[string]string) contract.GitSHA {
	t.Helper()
	git(t, f.clone, "checkout", "-q", "--detach", string(parent))
	for name, content := range files {
		if content == "" {
			git(t, f.clone, "rm", "-q", "--", name)
			delete(files, name)
		}
	}
	writeFiles(t, f.clone, files)
	git(t, f.clone, "add", "-A")
	git(t, f.clone, "commit", "-qm", "fixture commit")
	commit := contract.GitSHA(git(t, f.clone, "rev-parse", "HEAD"))
	git(t, f.clone, "checkout", "-q", "main")
	return commit
}

// Overlay is the tree of Onto with exactly Paths as From holds them: an edited path takes From's content, an added one
// appears, a deleted one goes, and every other path, one From also changed included, stays as Onto has it. It records
// no commit and moves no ref.
func TestOverlayTakesThePathsFromOneCommitOntoAnother(t *testing.T) {
	f := newFixture(t, nil)
	onto := commitOn(t, f, f.base, map[string]string{"README.md": "onto's readme\n", "docs/guide.md": "onto's guide\n"})
	from := commitOn(t, f, f.base, map[string]string{
		"src/main.go": "package main // from\n", "new/added.txt": "added\n", "src/old.txt": "", "README.md": "from's readme\n",
	})
	refsBefore := git(t, f.clone, "for-each-ref")
	tree, err := harvest.Overlay(livewait.Context(t), harvest.OverlayRequest{
		Clone: f.clone, Scratch: filepath.Join(f.run, "overlay"), Onto: onto, From: from,
		Paths: []contract.RelPath{"src/main.go", "new/added.txt", "src/old.txt"}, GitTimeout: livewait.Bound(t),
	})
	if err != nil || tree == "" {
		t.Fatalf("overlay = %q, %v; want a tree", tree, err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(git(t, f.clone, "ls-tree", "-r", string(tree)), "\n") {
		meta, path, _ := strings.Cut(line, "\t")
		got[path] = git(t, f.clone, "cat-file", "blob", strings.Fields(meta)[2])
	}
	equal(t, "the edited path", got["src/main.go"], "package main // from")
	equal(t, "the added path", got["new/added.txt"], "added")
	if _, ok := got["src/old.txt"]; ok {
		t.Error("the overlaid tree still holds the path From deleted")
	}
	equal(t, "a path outside Paths", got["README.md"], "onto's readme")
	equal(t, "Onto's own change", got["docs/guide.md"], "onto's guide")
	equal(t, "an untouched path", got[".gitignore"], "*.log")
	equal(t, "the clone's refs", git(t, f.clone, "for-each-ref"), refsBefore)
}
