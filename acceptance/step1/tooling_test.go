package acceptance_test

// Tooling of step 1: the Go module, scripts/check.sh, the lint and architecture-lint configs and the retirement of
// scripts/validate_contracts.py. File checks are plain string scans. That generated code is current, untracked
// output included, is check.sh's own generation step (TestCheckScriptRunsStepsInOrder pins it); the generator pin,
// the make targets and the generated-code marker fail that step when they break.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// codeLines returns the trimmed lines of a file, without blank lines and lines that start with "#".
func codeLines(text string) []string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		if s := strings.TrimSpace(line); s != "" && !strings.HasPrefix(s, "#") {
			out = append(out, s)
		}
	}
	return out
}

// stopsOnError reports whether a shell script turns on errexit (`set -e` in any short-option group,
// `set -o errexit`, or -e on the #! line).
func stopsOnError(script string) bool {
	for n, line := range strings.Split(script, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 {
			continue
		}
		var opts []string
		switch {
		case fields[0] == "set":
			opts = fields[1:]
		case n == 0 && strings.HasPrefix(fields[0], "#!"):
			opts = fields[1:]
		default:
			continue
		}
		for i, f := range opts {
			if strings.HasPrefix(f, "-") && !strings.HasPrefix(f, "--") && strings.Contains(f, "e") {
				return true
			}
			if f == "-o" && i+1 < len(opts) && opts[i+1] == "errexit" {
				return true
			}
		}
	}
	return false
}

// TestGoModule: the module is github.com/Shiftuia/faro and targets Go 1.27.
func TestGoModule(t *testing.T) {
	var module, goVersion string
	for line := range strings.SplitSeq(string(readRepoFile(t, "go.mod")), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "module" && module == "" {
			module = strings.Trim(f[1], `"`)
		}
		if len(f) == 2 && f[0] == "go" && goVersion == "" {
			goVersion = f[1]
		}
	}
	if module != modulePath {
		t.Errorf("go.mod module = %q, want %q", module, modulePath)
	}
	if goVersion != "1.27" && !strings.HasPrefix(goVersion, "1.27.") {
		t.Errorf("go.mod go = %q, want 1.27 or 1.27.x", goVersion)
	}
}

// TestCheckScriptRunsStepsInOrder: scripts/check.sh is executable, stops at the first failure, does not run the
// retired validate_contracts.py, and runs, outside comments and in this order: make contracts, git diff --exit-code,
// go vet ./..., golangci-lint run, go-arch-lint check, go test ./... .
func TestCheckScriptRunsStepsInOrder(t *testing.T) {
	const rel = "scripts/check.sh"
	info, err := os.Stat(filepath.Join(repoRoot, rel))
	if err != nil {
		t.Fatalf("stat %s: %v", rel, err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("%s is not executable", rel)
	}
	raw := string(readRepoFile(t, rel))
	if !stopsOnError(raw) {
		t.Errorf("%s does not stop at the first failure (set -e, set -o errexit, or -e on the #! line)", rel)
	}
	lines := codeLines(raw)
	for _, l := range lines {
		if strings.Contains(l, "validate_contracts") {
			t.Errorf("%s still runs validate_contracts.py: %s", rel, l)
		}
	}
	steps := []struct {
		name, key string
		also      []string
	}{
		{"generate", "contracts", []string{"make"}},
		{"diff the generated code", "git diff", []string{"--exit-code"}},
		{"go vet", "go vet", []string{"./..."}},
		{"lint", "golangci-lint", []string{"run"}},
		{"architecture lint", "go-arch-lint", []string{"check"}},
		{"go test", "go test", []string{"./..."}},
	}
	line, col := 0, 0
	at := map[string]int{} // step name -> line index
	for _, step := range steps {
		found := false
		for ; line < len(lines); line, col = line+1, 0 {
			rest := lines[line][col:]
			i := strings.Index(rest, step.key)
			if i < 0 {
				continue
			}
			ok := true
			for _, w := range step.also {
				ok = ok && strings.Contains(rest, w)
			}
			if ok {
				found = true
				at[step.name] = line
				col += i + len(step.key)
				break
			}
		}
		if !found {
			t.Errorf("%s: step %q (%s %v) missing or out of order", rel, step.name, step.key, step.also)
			return
		}
	}
	// Untracked outputs (review 0005 R1-7): `git diff --exit-code` ignores a regenerated file that was never
	// committed, so between generation and go vet the script also lists untracked files: `git status --porcelain`
	// or `git ls-files --others`.
	untracked, exempt := false, false
	for _, l := range lines[at["generate"]+1 : at["go vet"]] {
		if strings.Contains(l, "git") && (strings.Contains(l, "--porcelain") || strings.Contains(l, "--others")) {
			untracked = true
		}
		// Untracked tests are exempt (review 0006 R2-11): the untracked check
		// filters `_test.go` (a pathspec such as ':!*_test.go', or a filter on the listing).
		if strings.Contains(l, "_test.go") {
			exempt = true
		}
	}
	if !untracked {
		t.Errorf("%s: no untracked-output check (git status --porcelain or git ls-files --others) between make contracts and go vet", rel)
	}
	if !exempt {
		t.Errorf("%s: the untracked-output check does not exempt untracked _test.go files (review 0006 R2-11)", rel)
	}
}

// TestLintConfig: golangci-lint enables depguard or forbidigo with regexp denied, enables exhaustive, has a core
// rule naming the pure-core bans, and does not exclude tests.
func TestLintConfig(t *testing.T) {
	var name, text string
	for _, c := range []string{".golangci.yml", ".golangci.yaml"} {
		if data, err := os.ReadFile(filepath.Join(repoRoot, c)); err == nil {
			name, text = c, strings.Join(codeLines(string(data)), "\n")
			break
		}
	}
	if name == "" {
		t.Fatal("no .golangci.yml or .golangci.yaml at the module root")
	}
	if !strings.Contains(text, "depguard") && !strings.Contains(text, "forbidigo") {
		t.Errorf("%s enables neither depguard nor forbidigo", name)
	}
	for _, w := range []string{"regexp", "exhaustive", "core", "os/exec", "database/sql", "math/rand", "crypto/rand", "net"} {
		if !strings.Contains(text, w) {
			t.Errorf("%s does not mention %s", name, w)
		}
	}
	if strings.Contains(strings.ReplaceAll(text, " ", ""), "tests:false") {
		t.Errorf("%s excludes test files (tests: false)", name)
	}
	if strings.Contains(strings.ReplaceAll(text, " ", ""), "default-signifies-exhaustive:true") {
		t.Errorf("%s sets default-signifies-exhaustive: true; a default must not hide a missing enum value (review 0005 R1-5)", name)
	}
}

// TestArchLintConfig: a go-arch-lint config declares components and their allowed dependencies, with core and
// contract among them.
func TestArchLintConfig(t *testing.T) {
	var name, text string
	for _, c := range []string{".go-arch-lint.yml", ".go-arch-lint.yaml"} {
		if data, err := os.ReadFile(filepath.Join(repoRoot, c)); err == nil {
			name, text = c, strings.Join(codeLines(string(data)), "\n")
			break
		}
	}
	if name == "" {
		t.Fatal("no .go-arch-lint.yml or .go-arch-lint.yaml at the module root")
	}
	for _, w := range []string{"version:", "components:", "deps:", "mayDependOn", "core", "contract"} {
		if !strings.Contains(text, w) {
			t.Errorf("%s does not mention %s", name, w)
		}
	}
}

// TestValidatorRetired: scripts/validate_contracts.py is deleted.
func TestValidatorRetired(t *testing.T) {
	if _, err := os.Stat(filepath.Join(repoRoot, "scripts", "validate_contracts.py")); err == nil {
		t.Error("scripts/validate_contracts.py still exists")
	}
}
