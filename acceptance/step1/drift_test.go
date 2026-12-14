package acceptance_test

// Review 0005 R1-12: besides the offline pin test (TestVendoredEqualsPinnedModule, module cache), a checkout-drift
// check against a local hostres checkout, when one exists. It restores the old checker's separate signal that the
// hostres schemas moved on.

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// hostresCheckout returns $HOSTRES_CHECKOUT, else ~/dev/hostres, if it is a git work tree; else "".
func hostresCheckout() string {
	dir := os.Getenv("HOSTRES_CHECKOUT")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, "dev", "hostres")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return ""
	}
	return dir
}

// gitIn runs a read-only git command in dir.
func gitIn(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	return cmd.Output()
}

// contractsAt reads contracts/v1/*.schema.json of the checkout at a revision with `git show` (no checkout change).
func contractsAt(t *testing.T, dir, rev string) map[string][]byte {
	t.Helper()
	names, err := gitIn(dir, "ls-tree", "--name-only", rev+":contracts/v1")
	if err != nil {
		t.Fatalf("git ls-tree %s:contracts/v1 in %s: %v", rev, dir, err)
	}
	out := map[string][]byte{}
	for name := range strings.SplitSeq(strings.TrimSpace(string(names)), "\n") {
		if !strings.HasSuffix(name, ".schema.json") {
			continue
		}
		data, err := gitIn(dir, "show", rev+":contracts/v1/"+name)
		if err != nil {
			t.Fatalf("git show %s:contracts/v1/%s: %v", rev, name, err)
		}
		out[name] = data
	}
	return out
}

// contractDrift lists the files that differ between the vendored set and another set, in both directions.
func contractDrift(vend, other map[string][]byte) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(other)) {
		if mine, ok := vend[name]; !ok {
			out = append(out, name+" (not vendored)")
		} else if !bytes.Equal(mine, other[name]) {
			out = append(out, name+" (differs)")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(vend)) {
		if _, ok := other[name]; !ok {
			out = append(out, name+" (not upstream)")
		}
	}
	return out
}

// TestHostresCheckoutDrift runs only when a hostres checkout exists ($HOSTRES_CHECKOUT or ~/dev/hostres):
//   - at the pinned commit (`git show <pin>:contracts/v1/...`), the checkout's contracts must equal the vendored
//     files byte for byte, in both directions; a difference is a failure;
//   - at the checkout's HEAD, a difference is drift: hostres moved past the pin. It is reported as a skip with a
//     message (re-vendor and re-pin), not a failure.
//
// A checkout that lacks the pinned commit is skipped too (fetch it). Read-only: git ls-tree and git show only.
func TestHostresCheckoutDrift(t *testing.T) {
	dir := hostresCheckout()
	if dir == "" {
		t.Skip("no hostres checkout ($HOSTRES_CHECKOUT or ~/dev/hostres); the offline pin test still runs")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skipf("git not on PATH: %v", err)
	}
	hostresPin := readHostresPin(t).Commit
	if _, err := gitIn(dir, "cat-file", "-e", hostresPin+"^{commit}"); err != nil {
		t.Skipf("hostres checkout %s lacks the pinned commit %s; fetch it to compare", dir, hostresPin[:12])
	}
	vend := map[string][]byte{}
	for name := range loadVendored(t) {
		data, err := os.ReadFile(filepath.Join(vendoredDir, name))
		if err != nil {
			t.Fatal(err)
		}
		vend[name] = data
	}
	if d := contractDrift(vend, contractsAt(t, dir, hostresPin)); len(d) > 0 {
		t.Fatalf("contracts/hostres/v1 differs from %s contracts/v1 at the pin %s: %v (re-vendor at the pin)", dir, hostresPin[:12], d)
	}
	head, err := gitIn(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("git rev-parse HEAD in %s: %v", dir, err)
	}
	if d := contractDrift(vend, contractsAt(t, dir, "HEAD")); len(d) > 0 {
		t.Skipf("DRIFT: hostres %s HEAD %s moved past the pin %s: %v; re-vendor and re-pin (ADR-0003 §11)",
			dir, strings.TrimSpace(string(head))[:12], hostresPin[:12], d)
	}
}

// TestCheckScriptPrintsHostresDrift: scripts/check.sh runs TestHostresCheckoutDrift with -v after `go test ./...`,
// prints its DRIFT line, and neither fails nor skips silently on drift. Plain string scan; make check is never
// executed here.
func TestCheckScriptPrintsHostresDrift(t *testing.T) {
	lines := codeLines(string(readRepoFile(t, "scripts/check.sh")))
	all := slices.IndexFunc(lines, func(l string) bool {
		return strings.Contains(l, "go test") && slices.Contains(strings.Fields(l), "./...")
	})
	if all < 0 {
		t.Fatal("scripts/check.sh has no `go test ./...` line")
	}
	run := -1
	for i := all + 1; i < len(lines) && run < 0; i++ {
		if strings.Contains(lines[i], "go test") && strings.Contains(lines[i], "TestHostresCheckoutDrift") {
			run = i
		}
	}
	if run < 0 {
		t.Fatal("scripts/check.sh does not run TestHostresCheckoutDrift after `go test ./...`")
	}
	line := lines[run]
	if !slices.Contains(strings.Fields(line), "-v") || !strings.Contains(line, "-run") || strings.Contains(line, "||") {
		t.Errorf("the drift run needs -v and -run and must not swallow a real failure: %s", line)
	}
	printed := slices.IndexFunc(lines[run:], func(l string) bool { return strings.Contains(l, "DRIFT") })
	if printed < 0 {
		t.Fatal("scripts/check.sh never prints the DRIFT line after running the drift test")
	}
	// Under errexit a grep that finds no DRIFT line exits 1 and would fail make check on a clean checkout.
	l := lines[run+printed]
	if strings.Contains(l, "grep") && !strings.Contains(l, "|| true") && !strings.Contains(l, "|| :") && !strings.HasPrefix(l, "if ") {
		t.Errorf("the DRIFT grep can fail the script when there is no drift: %s", l)
	}
	for _, l := range lines[run:] {
		if strings.Contains(l, "DRIFT") && (strings.Contains(l, "exit 1") || strings.Contains(l, "FAIL")) {
			t.Errorf("drift must not fail make check: %s", l)
		}
	}
}
