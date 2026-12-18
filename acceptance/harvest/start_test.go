package harvest_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// explicit-rebase-base: a rebased run's workspace starts at Prepare's start commit, the task's change put on main's
// commit (the fixture's base) with conflict markers where the two edited the same lines. The harvest checks protected
// paths, protected outputs and gitlinks against the start's tree (Request.Start) and records its commit on Base: what
// the start already holds, a protected guide the test author and main both changed among it, is never the run's edit.

// The start commit's own content over the fixture's base: the guide merged from main's and the test author's edits
// (under a protected prefix), the test author's test, the task's note and the program with conflict markers.
const (
	startsGuide   = "guide, as main and the test author left it\n"
	startsTest    = "package tests // as the test author wrote it\n"
	startsProgram = "package main\n<<<<<<< main\n// main's line\n=======\n// the task's line\n>>>>>>> task\n"
	resolved      = "package main\n// main's line\n// the task's line\n"
	authoredTest  = "tests/a_test.go"
)

// startedFixture is newFixture whose clone holds a start commit on its base and whose workspace is detached at it.
func startedFixture(t *testing.T) (fixture, contract.GitSHA) {
	t.Helper()
	f := newFixture(t, nil)
	writeFiles(t, f.clone, map[string]string{
		"docs/guide.md": startsGuide, authoredTest: startsTest, "notes/change.txt": "the task's note\n", "src/main.go": startsProgram,
	})
	git(t, f.clone, "add", "-A")
	git(t, f.clone, "commit", "-qm", "start")
	start := contract.GitSHA(git(t, f.clone, "rev-parse", "HEAD"))
	git(t, f.ws, "fetch", "-q", "origin", string(start))
	git(t, f.ws, "checkout", "-q", "--detach", string(start))
	return f, start
}

// startedRequest is f's request from start under a rule that returns protected edits, the test author's test a
// protected output.
func startedRequest(t *testing.T, f fixture, start contract.GitSHA, policy contract.TreePolicy) harvest.Request {
	t.Helper()
	req := f.request(t)
	req.Start, req.TreePolicy = start, policy
	req.ProtectedExact, req.OnProtected = []contract.RelPath{authoredTest}, harvest.DropProtected
	return req
}

// recordedOnTheBase requires out to be one commit whose only parent is f's base under the run's out ref.
func recordedOnTheBase(t *testing.T, f fixture, out *harvest.Output, err error) map[string]treeEntry {
	t.Helper()
	if err != nil || out == nil {
		t.Fatalf("harvest = %+v, %v; want the tree recorded", out, err)
	}
	equal(t, "the output's base", out.Base, f.base)
	equal(t, "the commit's parents", strings.TrimSpace(strings.TrimPrefix(
		git(t, f.clone, "rev-list", "--parents", "-n", "1", string(out.Commit)), string(out.Commit))), string(f.base))
	equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
	return treeOf(t, f.clone, string(out.Commit))
}

// A run that resolves the markers and leaves the start's protected files alone is recorded on the base, the guide and
// the test as the start holds them, though both differ from the base; the scan reads the range from the base.
func TestHarvestChecksProtectedPathsAgainstTheStart(t *testing.T) {
	f, start := startedFixture(t)
	writeFiles(t, f.ws, map[string]string{"src/main.go": resolved})
	req := startedRequest(t, f, start, contract.TreePolicyChanged)
	rec := &recorder{inner: gitleaks.New(gitleaksPath(t)), clone: f.clone, t: t}
	req.Scanner = rec
	out, err := harvest.Harvest(livewait.Context(t), req)
	tree := recordedOnTheBase(t, f, out, err)
	if out.ProtectedEdits != nil {
		t.Errorf("dropped %+v, want nothing: the run left the protected test as the start holds it", *out.ProtectedEdits)
	}
	equal(t, "the resolved program", tree["src/main.go"].data+"\n", resolved)
	equal(t, "the guide", tree["docs/guide.md"].data+"\n", startsGuide)
	equal(t, "the test", tree[authoredTest].data+"\n", startsTest)
	if len(rec.calls) != 1 || rec.calls[0].base != f.base || rec.calls[0].commit != out.Commit {
		t.Errorf("scans %+v, want one of the range %s..%s", rec.calls, f.base, out.Commit)
	}
}

// A run that changes nothing past its start still holds the rebased change: under any its tree is recorded on the
// base, so a question asked with the markers untouched keeps the conflict's main for the run that resumes it.
func TestHarvestRecordsAnUntouchedStartOnTheBase(t *testing.T) {
	f, start := startedFixture(t)
	out, err := harvest.Harvest(livewait.Context(t), startedRequest(t, f, start, contract.TreePolicyAny))
	tree := recordedOnTheBase(t, f, out, err)
	equal(t, "the recorded tree", git(t, f.clone, "rev-parse", string(out.Commit)+"^{tree}"),
		git(t, f.clone, "rev-parse", string(start)+"^{tree}"))
	equal(t, "the program", tree["src/main.go"].data+"\n", startsProgram)
}

// Against the start, a run's own edit of a protected path is left out and handed on when the rule returns protected
// edits (task 20166): the guide main and the test author left, a new file under the same prefix and the protected test
// alike, each with its diff against the start's version, the recorded tree holding the start's version and the
// resolution kept on the base. Refusing protected edits, each such edit is refused permission_violation naming it.
func TestHarvestRefusesOrReturnsEditsPastTheStart(t *testing.T) {
	for _, tc := range []struct{ name, path, start, content string }{
		{"the guide the start holds", "docs/guide.md", startsGuide, "guide, rewritten by the run\n"},
		{"a new protected file", "docs/agent.md", "", "the run's own doc\n"},
		{"the protected test", authoredTest, startsTest, "package tests // corrected by the run\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, start := startedFixture(t)
			writeFiles(t, f.ws, map[string]string{"src/main.go": resolved, tc.path: tc.content})
			out, err := harvest.Harvest(livewait.Context(t), startedRequest(t, f, start, contract.TreePolicyChanged))
			tree := recordedOnTheBase(t, f, out, err)
			if out.ProtectedEdits == nil || len(out.ProtectedEdits.Paths) != 1 || out.ProtectedEdits.Paths[0] != tc.path {
				t.Fatalf("dropped %+v, want %s alone", out.ProtectedEdits, tc.path)
			}
			lines := []string{"+" + strings.TrimSuffix(tc.content, "\n")}
			if tc.start != "" {
				lines = append(lines, "-"+strings.TrimSuffix(tc.start, "\n"))
			}
			for _, line := range lines {
				if !strings.Contains(out.ProtectedEdits.Diff, line) {
					t.Errorf("dropped diff %q lacks %q: it must run from the start's version", out.ProtectedEdits.Diff, line)
				}
			}
			recorded, ok := tree[tc.path]
			if tc.start == "" && ok {
				t.Errorf("the recorded tree holds the run's new %s %q", tc.path, recorded.data)
			}
			if tc.start != "" {
				equal(t, "the recorded "+tc.path, recorded.data+"\n", tc.start)
			}
			equal(t, "the recorded program", tree["src/main.go"].data+"\n", resolved)
			equal(t, "the workspace's edit", string(read(t, filepath.Join(f.ws, filepath.FromSlash(tc.path)))), tc.content)
		})
		t.Run(tc.name+" refusing protected edits", func(t *testing.T) {
			f, start := startedFixture(t)
			writeFiles(t, f.ws, map[string]string{"src/main.go": resolved, tc.path: tc.content})
			req := startedRequest(t, f, start, contract.TreePolicyChanged)
			req.OnProtected = harvest.RefuseProtected
			out, err := harvest.Harvest(livewait.Context(t), req)
			r := refused(t, f, out, err, contract.FailureClassPermissionViolation, "protected")
			equal(t, "refused path", r.Path, tc.path)
		})
	}
}
