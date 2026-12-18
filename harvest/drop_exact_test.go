package harvest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// noLeak is a scanner that finds nothing.
type noLeak struct{}

func (noLeak) Scan(context.Context, string, contract.GitSHA, contract.GitSHA, string) ([]contract.SecretFinding, error) {
	return nil, nil
}

// In drop mode every protected path, a ProtectedExact test under a Protected entry and a contract under another
// alike, is dropped from the tree and reported; the rest of the tree is recorded.
func TestDropProtectedDropsATestAndAContract(t *testing.T) {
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
	files := map[string]string{"acceptance/s/t_test.go": "t\n", "contracts/api.json": "{}\n", "src/a.go": "a\n"}
	write(clone, files)
	gitIn("add", "-A")
	gitIn("commit", "-qm", "root")
	base := contract.GitSHA(gitIn("rev-parse", "HEAD"))

	cases := []struct {
		name    string
		edits   map[string]string
		dropped []string
		refused string
	}{
		{"the test alone", map[string]string{"acceptance/s/t_test.go": "fixed\n"}, []string{"acceptance/s/t_test.go"}, ""},
		{"the test with code", map[string]string{"acceptance/s/t_test.go": "fixed\n", "src/a.go": "b\n"}, []string{"acceptance/s/t_test.go"}, ""},
		{"the test beside a contract edit", map[string]string{"acceptance/s/t_test.go": "fixed\n", "contracts/api.json": "{\"x\":1}\n"},
			[]string{"acceptance/s/t_test.go", "contracts/api.json"}, ""},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws := filepath.Join(root, "ws", string(rune('a'+i)))
			write(ws, files)
			write(ws, c.edits)
			out, err := Harvest(context.Background(), Request{
				Clone: clone, Workspace: ws, Scratch: filepath.Join(root, "scratch"+string(rune('a'+i))),
				Base: base, Main: base, Run: contract.UUID("0193a1b2-c3d4-7e5f-8a9b-00000000000" + string(rune('1'+i))),
				Protected: []contract.RelPath{"acceptance", "contracts"}, ProtectedExact: []contract.RelPath{"acceptance/s/t_test.go"},
				OnProtected: DropProtected,
				Limits:      Limits{MaxChangedFiles: 10, MaxChangedBytes: 1 << 20, MaxFileBytes: 1 << 20},
				Author:      contract.GitIdentity{Name: "t", Email: "t@example.invalid"}, When: time.Unix(1, 0).UTC(),
				Message: "m\n", TreePolicy: contract.TreePolicyChanged, Scanner: noLeak{}, GitTimeout: 30 * time.Second,
			})
			if c.refused != "" {
				var refusal *Refusal
				if !errors.As(err, &refusal) || refusal.Path != c.refused {
					t.Fatalf("harvest = %v, want refusal of %s", err, c.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("harvest = %v, want recorded", err)
			}
			if out.ProtectedEdits == nil || strings.Join(out.ProtectedEdits.Paths, ",") != strings.Join(c.dropped, ",") {
				t.Fatalf("dropped = %+v, want %v", out.ProtectedEdits, c.dropped)
			}
			if got := gitIn("show", string(out.Commit)+":acceptance/s/t_test.go"); got != "t" {
				t.Fatalf("recorded test = %q, want the base's", got)
			}
		})
	}
}
