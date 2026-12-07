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

func (noLeak) Scan(context.Context, string, contract.GitSHA, contract.GitSHA, string) (bool, error) {
	return false, nil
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
				Message: "m\n", RequireChange: true, Scanner: noLeak{}, GitTimeout: 30 * time.Second,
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
