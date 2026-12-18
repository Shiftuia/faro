package harvest_test

// What a run changed is one rule for every check that reasons about it (task 20162): a path is the run's change only
// if the recorded tree differs at it from the run's start (Request.Start, else Base) AND from current main
// (Request.Main). The protected-path and protected-output refusals, the Faro-Sensitive trailers and the test weakening
// all read it, whether or not Prepare rebased the run: a run whose agent merged, rebased onto or checked out main
// (after an integrate failed, a gate's answer, or on its own) is never refused or named for what it took from main, and
// its own change still is. The commit is still recorded on Base, its scan still reads Base..commit.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// mainsTest is the fixture's test file at the base: two tests, each asserting.
const (
	mainsTestPath = "pkg/x/x_test.go"
	baseTest      = "package x\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif 1 != 1 {\n\t\tt.Fatal(\"a\")\n\t}\n}\n\n" +
		"func TestB(t *testing.T) {\n\tif 2 != 2 {\n\t\tt.Fatal(\"b\")\n\t}\n}\n"
	// mainsTest is main's version: main deleted TestB.
	mainsTest = "package x\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif 1 != 1 {\n\t\tt.Fatal(\"a\")\n\t}\n}\n"
	// ownTest is the run's own edit of main's version: it deletes TestA too.
	ownTest = "package x\n\nimport \"testing\"\n"
	// ownTestPath is a test file main leaves alone, which the run deletes.
	ownTestPath = "pkg/y/y_test.go"
)

// mainsChange is what main's newer commit changes over the fixture's base: a protected guide, a sensitive workflow, a
// test it deletes from the test file and an ordinary program line.
var mainsChange = map[string]string{
	"docs/guide.md":            "guide, as main has it now\n",
	".github/workflows/ci.yml": "on: [push, pull_request]\n",
	mainsTestPath:              mainsTest,
	"src/main.go":              "package main // main's line\n",
}

// movedMainFixture is newFixture holding the test file, whose clone's main then took a commit of mainsChange; it
// returns that commit, current main. The workspace stays at the base.
func movedMainFixture(t *testing.T) (fixture, contract.GitSHA) {
	t.Helper()
	f := newFixture(t, map[string]string{mainsTestPath: baseTest, ownTestPath: strings.Replace(baseTest, "package x", "package y", 1)})
	writeFiles(t, f.clone, mainsChange)
	git(t, f.clone, "add", "-A")
	git(t, f.clone, "commit", "-qm", "main moves")
	return f, contract.GitSHA(git(t, f.clone, "rev-parse", "HEAD"))
}

// mergeMain makes the workspace take main as an agent does by hand: it fetches main's commit from Faro's clone and
// merges it, the work tree then holding main's version of every path main changed.
func mergeMain(t *testing.T, f fixture, main contract.GitSHA) {
	t.Helper()
	git(t, f.ws, "fetch", "-q", "origin", string(main))
	git(t, f.ws, "merge", "-q", "--no-edit", string(main))
}

// mainRequest is f's request on the fixture's base with main as current main.
func mainRequest(t *testing.T, f fixture, main contract.GitSHA) harvest.Request {
	t.Helper()
	req := f.request(t)
	req.Main = main
	return req
}

// A run that merged current main and added its own note is recorded on its base, holding main's files as main has
// them: main's protected guide is no refusal, its workflow gets no Faro-Sensitive trailer and its deleted test is no
// test weakening, since the tree differs from main at none of them.
func TestHarvestLeavesOutWhatTheRunTookFromMain(t *testing.T) {
	f, main := movedMainFixture(t)
	mergeMain(t, f, main)
	writeFiles(t, f.ws, map[string]string{"notes/own.txt": "the run's own note\n"})
	out, err := harvest.Harvest(livewait.Context(t), mainRequest(t, f, main))
	if err != nil || out == nil {
		t.Fatalf("harvest = %+v, %v; want the tree recorded: what the run took from main is not its change", out, err)
	}
	equal(t, "the output's base", out.Base, f.base)
	equal(t, "the commit's parents", strings.TrimSpace(strings.TrimPrefix(
		git(t, f.clone, "rev-list", "--parents", "-n", "1", string(out.Commit)), string(out.Commit))), string(f.base))
	equal(t, "out ref", ref(t, f.clone, outRef), string(out.Commit))
	tree := treeOf(t, f.clone, string(out.Commit))
	for path, content := range mainsChange {
		equal(t, path, tree[path].data+"\n", content)
	}
	equal(t, "the run's note", tree["notes/own.txt"].data+"\n", "the run's own note\n")
	equal(t, "message", git(t, f.clone, "log", "-1", "--format=%B", string(out.Commit)), strings.TrimSpace(message))
	if out.TestWeakening != nil {
		t.Errorf("test weakening %+v, want none: TestB was deleted by main, not by the run", out.TestWeakening)
	}
}

// After taking main, the run's own changes are still its own: an edit of main's protected guide to content of its own,
// a new file under the protected prefix and its own edit of a protected output main changed are refused (main's version
// of that output is not); a sensitive file it adds is named alone, and a test file it deletes is the only weakening.
func TestHarvestStillJudgesTheRunsOwnChangeAfterItTookMain(t *testing.T) {
	for _, tc := range []struct{ name, path, content string }{
		{"main's guide, rewritten by the run", "docs/guide.md", "guide, rewritten by the run\n"},
		{"a new protected file", "docs/agent.md", "the run's own doc\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, main := movedMainFixture(t)
			mergeMain(t, f, main)
			writeFiles(t, f.ws, map[string]string{"notes/own.txt": "the run's own note\n", tc.path: tc.content})
			out, err := harvest.Harvest(livewait.Context(t), mainRequest(t, f, main))
			r := refused(t, f, out, err, contract.FailureClassPermissionViolation, "protected")
			equal(t, "refused path", r.Path, tc.path)
		})
	}
	for _, drop := range []bool{false, true} {
		t.Run(fmt.Sprintf("main's version of a protected output, dropped by rule %v", drop), func(t *testing.T) {
			f, main := movedMainFixture(t)
			mergeMain(t, f, main)
			req := mainRequest(t, f, main)
			req.ProtectedExact = []contract.RelPath{mainsTestPath}
			if drop {
				req.OnProtected = harvest.DropProtected
			}
			out, err := harvest.Harvest(livewait.Context(t), req)
			if err != nil || out == nil {
				t.Fatalf("harvest = %+v, %v; want the tree recorded: main's version of a protected output is not the run's edit", out, err)
			}
			if out.ProtectedEdits != nil {
				t.Errorf("dropped %+v, want nothing: the run left main's version as main has it", *out.ProtectedEdits)
			}
			equal(t, "the recorded output", treeOf(t, f.clone, string(out.Commit))[mainsTestPath].data+"\n", mainsTest)
		})
	}
	t.Run("its own edit of a protected output main changed", func(t *testing.T) {
		f, main := movedMainFixture(t)
		mergeMain(t, f, main)
		writeFiles(t, f.ws, map[string]string{mainsTestPath: ownTest})
		req := mainRequest(t, f, main)
		req.ProtectedExact = []contract.RelPath{mainsTestPath}
		out, err := harvest.Harvest(livewait.Context(t), req)
		r := refused(t, f, out, err, contract.FailureClassPermissionViolation, "protected")
		equal(t, "refused path", r.Path, mainsTestPath)
	})
	t.Run("its own sensitive file and deleted test file", func(t *testing.T) {
		f, main := movedMainFixture(t)
		mergeMain(t, f, main)
		writeFiles(t, f.ws, map[string]string{"tools/.envrc": "export FIXTURE=1\n"})
		must(t, os.Remove(filepath.Join(f.ws, filepath.FromSlash(ownTestPath))))
		out, err := harvest.Harvest(livewait.Context(t), mainRequest(t, f, main))
		if err != nil || out == nil {
			t.Fatalf("harvest = %+v, %v; want the tree recorded", out, err)
		}
		equal(t, "message", git(t, f.clone, "log", "-1", "--format=%B", string(out.Commit)),
			strings.TrimSpace(message+"Faro-Sensitive: tools/.envrc\n"))
		if len(out.TestWeakening) != 1 || out.TestWeakening[0].Path != ownTestPath ||
			out.TestWeakening[0].Kind != contract.TestWeakeningKindDeletedFile {
			t.Fatalf("test weakening %+v, want the run's deleted %s alone: TestB was main's", out.TestWeakening, ownTestPath)
		}
	})
}

// The one rule holds for a rebased run too: a run Prepare started on the conflict's main whose agent then merges a
// newer main, holding that main's protected guide, is recorded on its base; the start's own protected files are no
// refusal either.
func TestHarvestOfARebasedRunThatTookANewerMain(t *testing.T) {
	f, start := startedFixture(t)
	git(t, f.clone, "checkout", "-q", "--detach", string(f.base))
	newerGuide := "guide, as the newer main has it\n"
	writeFiles(t, f.clone, map[string]string{"docs/guide.md": newerGuide, "docs/release.md": "main's release notes\n"})
	git(t, f.clone, "add", "-A")
	git(t, f.clone, "commit", "-qm", "main moves again")
	newer := contract.GitSHA(git(t, f.clone, "rev-parse", "HEAD"))
	git(t, f.ws, "fetch", "-q", "origin", string(newer))
	git(t, f.ws, "checkout", "-q", string(newer), "--", "docs/guide.md", "docs/release.md")
	writeFiles(t, f.ws, map[string]string{"src/main.go": resolved})
	req := startedRequest(t, f, start, contract.TreePolicyChanged)
	req.Main = newer
	out, err := harvest.Harvest(livewait.Context(t), req)
	tree := recordedOnTheBase(t, f, out, err)
	if out.ProtectedEdits != nil {
		t.Errorf("dropped %+v, want nothing: the run left the protected test as the start holds it", *out.ProtectedEdits)
	}
	equal(t, "the newer main's guide", tree["docs/guide.md"].data+"\n", newerGuide)
	equal(t, "the newer main's release notes", tree["docs/release.md"].data+"\n", "main's release notes\n")
	equal(t, "the test", tree[authoredTest].data+"\n", startsTest)
	equal(t, "the resolved program", tree["src/main.go"].data+"\n", resolved)
}
