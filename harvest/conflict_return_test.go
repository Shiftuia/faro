package harvest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

type noLeak struct{}

func (noLeak) Scan(context.Context, string, contract.GitSHA, contract.GitSHA, string) ([]contract.SecretFinding, error) {
	return nil, nil
}

// An integrate conflict return harvests a tree over the run's base (write_tests' output) while main has moved on:
// only a protected path main changed and the tree keeps as main has it is exempt.
func TestHarvestAfterConflictReturnExemptsOnlyMainsOwnProtectedChanges(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	gitIn := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		cmd.Dir = clone
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir string, files map[string]string) {
		t.Helper()
		for name, content := range files {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Mkdir(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn("init", "-q", "-b", "main", "--object-format=sha1")
	write(clone, map[string]string{"docs/guide.md": "v1\n", "src/a.go": "a\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "root")
	forkPoint := gitIn("rev-parse", "HEAD")
	write(clone, map[string]string{"tests/t_test.go": "t\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "write_tests")
	base := contract.GitSHA(gitIn("rev-parse", "HEAD"))
	gitIn("checkout", "-q", "-b", "main2", forkPoint)
	write(clone, map[string]string{"docs/guide.md": "v2\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "main moves")
	mainCommit := contract.GitSHA(gitIn("rev-parse", "HEAD"))

	// the rebased tree: main's files plus write_tests' test
	rebased := map[string]string{"docs/guide.md": "v2\n", "src/a.go": "a\n", "tests/t_test.go": "t\n"}
	with := func(over map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range rebased {
			out[k] = v
		}
		for k, v := range over {
			out[k] = v
		}
		return out
	}
	cases := []struct {
		name    string
		files   map[string]string
		refused string
	}{
		{"main's guide edit and an unchanged earlier test land", with(map[string]string{"src/a.go": "own\n"}), ""},
		{"deleting the earlier protected test is refused", func() map[string]string {
			f := with(nil)
			delete(f, "tests/t_test.go")
			return f
		}(), "tests/t_test.go"},
		{"editing the earlier protected test is refused", with(map[string]string{"tests/t_test.go": "own\n"}), "tests/t_test.go"},
		{"editing a protected path differently from main is refused", with(map[string]string{"docs/guide.md": "mine\n"}), "docs/guide.md"},
		{"adding a protected path is refused", with(map[string]string{"docs/new.md": "n\n"}), "docs/new.md"},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws := filepath.Join(root, fmt.Sprintf("ws%d", i))
			write(ws, c.files)
			run := contract.UUID(fmt.Sprintf("0193a1b2-c3d4-7e5f-8a9b-%012d", i))
			_, err := Harvest(context.Background(), Request{
				Clone: clone, Workspace: ws, Scratch: filepath.Join(root, fmt.Sprintf("scratch%d", i)),
				Base: base, ProtectedBase: mainCommit, Run: run,
				Protected: []contract.RelPath{"docs/"}, ProtectedExact: []contract.RelPath{"tests/t_test.go"},
				Limits: Limits{MaxChangedFiles: 10, MaxChangedBytes: 1 << 20, MaxFileBytes: 1 << 20},
				Author: contract.GitIdentity{Name: "t", Email: "t@example.invalid"}, When: time.Unix(1, 0).UTC(),
				Message: "m\n", TreePolicy: contract.TreePolicyChanged, Scanner: noLeak{}, GitTimeout: 30 * time.Second,
			})
			var refusal *Refusal
			switch {
			case c.refused == "" && err != nil:
				t.Fatalf("harvest = %v, want recorded", err)
			case c.refused != "" && (!errors.As(err, &refusal) || refusal.Path != c.refused):
				t.Fatalf("harvest = %v, want refusal of %s", err, c.refused)
			}
		})
	}
}

// A resolved conflict return is recorded on main's commit even when task and main changed another path identically
// (a path the run need not touch), and its sensitive trailers name what the commit changes against main.
func TestHarvestResolvedConflictReturnRecordsOnMainWithTrailersAgainstMain(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	gitIn := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		cmd.Dir = clone
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir string, files map[string]string) {
		t.Helper()
		for name, content := range files {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Mkdir(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn("init", "-q", "-b", "main", "--object-format=sha1")
	write(clone, map[string]string{"docs/status.md": "a\n", "gone.txt": "x\n", ".claude/s": "s\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "root")
	fork := gitIn("rev-parse", "HEAD")
	gitIn("checkout", "-q", "-b", "task")
	gitIn("rm", "-q", "gone.txt")
	write(clone, map[string]string{"docs/status.md": "task\n", ".claude/s": "t\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "task")
	base := contract.GitSHA(gitIn("rev-parse", "HEAD"))
	gitIn("checkout", "-q", "-b", "main2", fork)
	gitIn("rm", "-q", "gone.txt")
	write(clone, map[string]string{"docs/status.md": "main\n", ".github/ci.yml": "c\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "main moves")
	mainCommit := contract.GitSHA(gitIn("rev-parse", "HEAD"))

	ws := filepath.Join(root, "ws")
	write(ws, map[string]string{"docs/status.md": "resolved\n", ".claude/s": "t\n", ".github/ci.yml": "c\n"})
	out, err := Harvest(context.Background(), Request{
		Clone: clone, Workspace: ws, Scratch: filepath.Join(root, "scratch"),
		Base: base, ProtectedBase: mainCommit, Run: "0193a1b2-c3d4-7e5f-8a9b-000000000001",
		Sensitive: []contract.RelPath{".claude", ".github"},
		Limits:    Limits{MaxChangedFiles: 10, MaxChangedBytes: 1 << 20, MaxFileBytes: 1 << 20},
		Author:    contract.GitIdentity{Name: "t", Email: "t@example.invalid"}, When: time.Unix(1, 0).UTC(),
		Message: "m\n", TreePolicy: contract.TreePolicyChanged, Scanner: noLeak{}, GitTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("harvest = %v", err)
	}
	if out.Base != mainCommit {
		t.Fatalf("recorded on %s, want main's %s", out.Base, mainCommit)
	}
	msg := gitIn("log", "-1", "--format=%B", string(out.Commit))
	if !strings.Contains(msg, "Faro-Sensitive: .claude/s") || strings.Contains(msg, ".github") {
		t.Fatalf("trailers = %q, want .claude/s only", msg)
	}
}

// After a conflict return a protected file both main and the test author changed is exempt only when the tree holds
// what rebasing the test author's commit onto main yields; where that rebase conflicts, taking main's side would drop
// the test author's work, so any content there is the run's own edit.
func TestHarvestAfterConflictReturnRefusesAProtectedFileTheRebaseConflictsAt(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	gitIn := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
		cmd.Dir = clone
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(dir string, files map[string]string) {
		t.Helper()
		for name, content := range files {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Mkdir(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn("init", "-q", "-b", "main", "--object-format=sha1")
	write(clone, map[string]string{
		"docs/clean.md": "a\n\n\n\n\n\n\nz\n", "docs/clash.md": "one\n",
	})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "root")
	fork := gitIn("rev-parse", "HEAD")
	write(clone, map[string]string{"docs/clean.md": "a\n\n\n\n\n\n\nz-tests\n", "docs/clash.md": "tests\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "write_tests")
	base := contract.GitSHA(gitIn("rev-parse", "HEAD"))
	gitIn("checkout", "-q", "-b", "main2", fork)
	write(clone, map[string]string{"docs/clean.md": "a-main\n\n\n\n\n\n\nz\n", "docs/clash.md": "main\n"})
	gitIn("add", "-A")
	gitIn("commit", "-qm", "main moves")
	mainCommit := contract.GitSHA(gitIn("rev-parse", "HEAD"))

	// clash.md left as the task had it is no edit by the run; the clean merge of clean.md is what a rebase yields.
	const merged = "a-main\n\n\n\n\n\n\nz-tests\n"
	cases := []struct {
		name    string
		files   map[string]string
		refused string
	}{
		{"the clean merge lands", map[string]string{"docs/clean.md": merged, "docs/clash.md": "tests\n"}, ""},
		{"taking main's side of the conflicting file is refused", map[string]string{"docs/clean.md": merged, "docs/clash.md": "main\n"}, "docs/clash.md"},
		{"an extra hunk in the cleanly merged file is refused", map[string]string{"docs/clean.md": "a-main\nextra\n\n\n\n\nz-tests\n", "docs/clash.md": "tests\n"}, "docs/clean.md"},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws := filepath.Join(root, fmt.Sprintf("ws%d", i))
			write(ws, c.files)
			_, err := Harvest(context.Background(), Request{
				Clone: clone, Workspace: ws, Scratch: filepath.Join(root, fmt.Sprintf("scratch%d", i)),
				Base: base, ProtectedBase: mainCommit, Run: contract.UUID(fmt.Sprintf("0193a1b2-c3d4-7e5f-8a9b-%012d", i)),
				Protected: []contract.RelPath{"docs/"},
				Limits:    Limits{MaxChangedFiles: 10, MaxChangedBytes: 1 << 20, MaxFileBytes: 1 << 20},
				Author:    contract.GitIdentity{Name: "t", Email: "t@example.invalid"}, When: time.Unix(1, 0).UTC(),
				Message: "m\n", TreePolicy: contract.TreePolicyChanged, Scanner: noLeak{}, GitTimeout: 30 * time.Second,
			})
			var refusal *Refusal
			switch {
			case c.refused == "" && err != nil:
				t.Fatalf("harvest = %v, want recorded", err)
			case c.refused != "" && (!errors.As(err, &refusal) || refusal.Path != c.refused):
				t.Fatalf("harvest = %v, want refusal of %s", err, c.refused)
			}
		})
	}
}
