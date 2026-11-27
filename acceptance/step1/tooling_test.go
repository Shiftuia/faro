package acceptance_test

// Tooling of step 1: the Go module, make targets, scripts/check.sh, the lint and architecture-lint configs, the
// generator pin, the generated-code marker, "generated code is current" with zero generator output, and the
// retirement of scripts/validate_contracts.py. File checks are plain string scans (NFR-19).

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
// Spec: brief f3-01a ("A Go module github.com/Shiftuia/faro (Go 1.27)"); ADR-0001 §1; AGENTS.md (stack).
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

// TestMakeTargets: the Makefile has `contracts` (generate types, registry tables and wire copies) and `check`
// (run scripts/check.sh). Spec: brief f3-01a ("make contracts"); ADR-0003 §7.
func TestMakeTargets(t *testing.T) {
	lines := strings.Split(string(readRepoFile(t, "Makefile")), "\n")
	for _, target := range []string{"contracts", "check"} {
		found := false
		for _, line := range lines {
			name, _, isRule := strings.Cut(line, ":")
			if isRule && !strings.HasPrefix(strings.TrimSpace(line), "#") && !strings.HasPrefix(line, "\t") &&
				!strings.Contains(name, "=") && slices.Contains(strings.Fields(name), target) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Makefile has no %q target", target)
		}
	}
}

// TestCheckScriptRunsStepsInOrder: scripts/check.sh is executable, stops at the first failure, does not run the
// retired validate_contracts.py, and runs, outside comments and in this order: make contracts, git diff --exit-code,
// go vet ./..., golangci-lint run, go-arch-lint check, go test ./... . Spec: NFR-2 (CI fails on stale generated
// code); NFR-7; brief f3-01a (lint config, go-arch-lint, validator deleted).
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
				col += i + len(step.key)
				break
			}
		}
		if !found {
			t.Errorf("%s: step %q (%s %v) missing or out of order", rel, step.name, step.key, step.also)
			return
		}
	}
}

// TestLintConfig: golangci-lint enables depguard or forbidigo with regexp denied, enables exhaustive, has a core
// rule naming the NFR-6 bans, and does not exclude tests. Spec: ADR-0001 §1 (forbidigo/depguard); NFR-6; NFR-7;
// NFR-19; brief f3-01a.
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
}

// TestArchLintConfig: a go-arch-lint config declares components and their allowed dependencies, with core and
// contract among them (ADR-0001 §1 table). Spec: brief f3-01a ("go-arch-lint layer rules from ADR-0001").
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

// TestGeneratorIsPinned: go-jsonschema is pinned by a `tool` directive in go.mod (single line or block).
// Spec: ADR-0003 §7 (go-jsonschema v0.24.x); brief f3-01a ("go-jsonschema types").
func TestGeneratorIsPinned(t *testing.T) {
	inBlock := false
	for _, line := range codeLines(string(readRepoFile(t, "go.mod"))) {
		f := strings.Fields(line)
		switch {
		case len(f) > 1 && f[0] == "tool" && f[1] == "(":
			inBlock = true
		case inBlock && f[0] == ")":
			inBlock = false
		case (inBlock || f[0] == "tool") && strings.Contains(line, "go-jsonschema"):
			return
		}
	}
	t.Error("go.mod has no `tool` directive for go-jsonschema")
}

// TestContractPackageHasGeneratedCode: package contract holds committed generated code marked by the standard
// "// Code generated ... DO NOT EDIT." line before the package clause. Spec: NFR-2; ADR-0003 §7.
func TestContractPackageHasGeneratedCode(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(repoRoot, "contract"))
	if err != nil {
		t.Fatalf("read contract/: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(repoRoot, "contract", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			line = strings.TrimRight(line, "\r")
			if strings.HasPrefix(line, "package ") {
				break
			}
			if strings.HasPrefix(line, "// Code generated ") && strings.HasSuffix(line, " DO NOT EDIT.") {
				return
			}
		}
	}
	t.Error("package contract has no file marked \"// Code generated ... DO NOT EDIT.\"")
}

// generatedDirs are the outputs of `make contracts` that must be committed and current.
var generatedDirs = []string{"contract/", "contracts/wire/"}

// TestGeneratedCodeIsCurrent copies the work tree (tracked and untracked, not ignored; no .git) into a temporary
// directory, runs `make -s contracts` there offline, and requires no output at all (zero generator warnings) and
// contract/ and contracts/wire/ byte-identical: no file changed, added or removed. Skipped with -short.
// Spec: NFR-2 ("CI fails on stale generated code"); brief f3-01a ("zero generator warnings").
func TestGeneratedCodeIsCurrent(t *testing.T) {
	if testing.Short() {
		t.Skip("runs make contracts in a copy of the tree; skipped with -short")
	}
	for _, tool := range []string{"git", "make", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH: %v", tool, err)
		}
	}
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	ls := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	ls.Dir = root
	listing, err := ls.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	copyDir := t.TempDir()
	want := map[string][]byte{}
	isGenerated := func(rel string) bool {
		for _, d := range generatedDirs {
			if strings.HasPrefix(rel, d) {
				return true
			}
		}
		return false
	}
	for _, rel := range strings.Split(string(listing), "\x00") {
		if rel == "" {
			continue
		}
		src := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(src)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(copyDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
		if isGenerated(rel) && !strings.HasSuffix(rel, "_test.go") {
			want[rel] = data
		}
	}
	if len(want) == 0 {
		t.Fatal("no generated files in the work tree")
	}
	mk := exec.Command("make", "-s", "contracts")
	mk.Dir = copyDir
	mk.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	out, err := mk.CombinedOutput()
	if err != nil {
		t.Fatalf("make -s contracts in a copy of the tree failed: %v\n%s", err, out)
	}
	if len(bytes.TrimSpace(out)) > 0 {
		t.Errorf("make -s contracts printed output (generator warnings must be zero):\n%s", out)
	}
	got := map[string][]byte{}
	for _, d := range generatedDirs {
		base := filepath.Join(copyDir, filepath.FromSlash(d))
		err := filepath.WalkDir(base, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			rel, err := filepath.Rel(copyDir, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if strings.HasSuffix(rel, "_test.go") {
				return nil
			}
			data, err := os.ReadFile(p)
			got[rel] = data
			return err
		})
		if err != nil {
			t.Fatalf("read generated %s: %v", d, err)
		}
	}
	for rel, data := range got {
		old, ok := want[rel]
		switch {
		case !ok:
			t.Errorf("make contracts added %s, which is not committed", rel)
		case !bytes.Equal(old, data):
			t.Errorf("make contracts changed %s: the committed generated code is stale", rel)
		}
	}
	for rel := range want {
		if _, ok := got[rel]; !ok {
			t.Errorf("make contracts removed %s", rel)
		}
	}
}

// TestValidatorRetired: scripts/validate_contracts.py is deleted and the how-to docs no longer point to it.
// Spec: brief f3-01a ("validate_contracts.py is deleted"); ADR-0003 §9.
func TestValidatorRetired(t *testing.T) {
	if _, err := os.Stat(filepath.Join(repoRoot, "scripts", "validate_contracts.py")); err == nil {
		t.Error("scripts/validate_contracts.py still exists")
	}
	for _, rel := range []string{"README.md", "contracts/README.md", "AGENTS.md"} {
		if strings.Contains(string(readRepoFile(t, rel)), "validate_contracts") {
			t.Errorf("%s still points to validate_contracts.py", rel)
		}
	}
}
