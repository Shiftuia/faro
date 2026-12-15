package acceptance_test

// Target state only (task 22724): the repository holds code, tests, specs, contracts and docs on how the system works
// today, never a state ledger. Open work lives in faro's task list and history in git, so faro keeps no status file:
// none exists, no tracked file links to it, reads it, budgets it or tells anyone to write it.

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
)

// statusFile is the retired status page, spelled from its parts so this file does not name it.
var statusFile = path.Join("docs", "status"+".md")

// frozenCopy reports whether a tracked file is a frozen copy of something already released: a released declaration
// or result schema keeps its bytes under its version, and a shipped declaration's text is pinned by its own suite
// (acceptance/declaration pins dev.repo's guidance).
func frozenCopy(rel string) bool {
	return strings.HasPrefix(rel, "acceptance/internal/shipped/released/") ||
		strings.HasPrefix(rel, "config/work-types/") ||
		strings.Contains(rel, "/testdata/")
}

// trackedFiles lists the files git tracks in the repository, by path from its root.
func trackedFiles(t *testing.T) []string {
	t.Helper()
	out, err := gitIn(repoRoot, "ls-files", "-z")
	if err != nil {
		t.Fatalf("git ls-files in %s: %v", repoRoot, err)
	}
	var files []string
	for rel := range strings.SplitSeq(string(out), "\x00") {
		if rel != "" {
			files = append(files, rel)
		}
	}
	if len(files) == 0 {
		t.Fatal("git ls-files lists no file")
	}
	return files
}

func TestTheRepositoryKeepsNoStatusFile(t *testing.T) {
	_, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(statusFile)))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s still exists (stat: %v)", statusFile, err)
	}
	for _, rel := range trackedFiles(t) {
		if rel == statusFile {
			t.Errorf("%s is still tracked", statusFile)
		}
	}
}

// No tracked file names the status file: no instruction to update it (AGENTS.md), no link (README.md, the acceptance
// READMEs, whose relative links end in its base name), no merge rule (.gitattributes), no spec, script or test reading it.
func TestNoTrackedFileNamesTheStatusFile(t *testing.T) {
	base := path.Base(statusFile)
	for _, rel := range trackedFiles(t) {
		if frozenCopy(rel) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted in the work tree, not yet in the index
		}
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		text := string(raw)
		if strings.Contains(text, statusFile) {
			t.Errorf("%s names %s", rel, statusFile)
		} else if strings.HasSuffix(rel, ".md") && strings.Contains(text, base) {
			t.Errorf("%s links to %s", rel, base)
		}
	}
}

// doccheck budgets no status file: doccheck.toml sets no status_* key, in [budgets] or anywhere else.
func TestDoccheckConfigBudgetsNoStatusFile(t *testing.T) {
	for _, line := range codeLines(string(readRepoFile(t, "doccheck.toml"))) {
		if strings.HasPrefix(line, "status_") {
			t.Errorf("doccheck.toml sets %s", line)
		}
	}
}
