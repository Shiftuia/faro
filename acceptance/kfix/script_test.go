package kfix_test

import (
	"slices"
	"strings"
	"testing"
)

func codeLines(text string) []string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		if s := strings.TrimSpace(line); s != "" && !strings.HasPrefix(s, "#") {
			out = append(out, s)
		}
	}
	return out
}

// AC-5: scripts/check.sh runs TestHostresCheckoutDrift with -v after `go test ./...`, prints its DRIFT line, and
// neither fails nor skips silently on drift. Plain string scan (NFR-19); make check is never executed here.
func TestCheckScriptPrintsHostresDrift(t *testing.T) {
	lines := codeLines(string(repoFile(t, "scripts/check.sh")))
	all := -1
	for i, l := range lines {
		f := strings.Fields(l)
		if slices.Contains(f, "test") && strings.Contains(l, "go test") && slices.Contains(f, "./...") {
			all = i
			break
		}
	}
	if all < 0 {
		t.Fatal("scripts/check.sh has no `go test ./...` line")
	}
	run := -1
	for i := all + 1; i < len(lines); i++ {
		if strings.Contains(lines[i], "go test") && strings.Contains(lines[i], "TestHostresCheckoutDrift") {
			run = i
			break
		}
	}
	if run < 0 {
		t.Fatal("scripts/check.sh does not run TestHostresCheckoutDrift after `go test ./...`")
	}
	line := lines[run]
	if !slices.Contains(strings.Fields(line), "-v") {
		t.Errorf("the drift run lacks the -v flag, so a skip stays silent: %s", line)
	}
	if !strings.Contains(line, "-run") {
		t.Errorf("the drift run lacks -run: %s", line)
	}
	if strings.Contains(line, "||") {
		t.Errorf("the drift run must not swallow a real failure (a drift skip exits 0 by itself): %s", line)
	}
	printed := -1
	for i := run; i < len(lines); i++ {
		if strings.Contains(lines[i], "DRIFT") {
			printed = i
			break
		}
	}
	if printed < 0 {
		t.Fatal("scripts/check.sh never prints the DRIFT line after running the drift test")
	}
	// Under errexit a grep that finds no DRIFT line exits 1 and would fail make check on a clean checkout.
	l := lines[printed]
	if strings.Contains(l, "grep") && !strings.Contains(l, "|| true") && !strings.Contains(l, "|| :") && !strings.HasPrefix(l, "if ") {
		t.Errorf("the DRIFT grep can fail the script when there is no drift: %s", l)
	}
	for _, l := range lines[run:] {
		if strings.Contains(l, "DRIFT") && (strings.Contains(l, "exit 1") || strings.Contains(l, "FAIL")) {
			t.Errorf("drift must not fail make check: %s", l)
		}
	}
}
