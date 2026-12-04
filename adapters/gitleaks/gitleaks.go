// Package gitleaks is the harvest.SecretScanner adapter of the gitleaks CLI (a tool the owner
// already runs in pre-push hooks): it writes every item as a numbered file under a scratch
// directory and scans them in one pass, never passing a secret's own bytes on any argv.
package gitleaks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/harvest"
)

// leaksFoundExitCode is the exit code Faro asks gitleaks to use when its report holds a finding
// (harvest's decision: "The scanner's verdict comes from its report, never its exit status
// alone"): distinct from an ordinary process failure (2) and a usage error (1).
const leaksFoundExitCode = 91

// Scanner runs the gitleaks binary at Binary.
type Scanner struct {
	Binary string
}

// New returns a harvest.SecretScanner that runs the gitleaks executable at binary.
func New(binary string) *Scanner {
	return &Scanner{Binary: binary}
}

// finding is one element of gitleaks' own JSON report.
type finding struct {
	RuleID string `json:"RuleID"`
	File   string `json:"File"`
}

// Scan writes each of items to <scratch>/scan/<index> and runs gitleaks over that directory once,
// mapping a reported finding's file back to its item.
func (s *Scanner) Scan(ctx context.Context, scratch string, items []harvest.Item) ([]harvest.Finding, error) {
	dir := filepath.Join(scratch, "scan")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("gitleaks: scan dir: %w", err)
	}
	// The scan's own copies hold every secret the harvest ever reads unredacted: removed on every
	// path, the finding included, so none outlives this call under the run dir.
	defer func() { _ = os.RemoveAll(dir) }()
	for i, item := range items {
		path := filepath.Join(dir, strconv.Itoa(i))
		if err := os.WriteFile(path, item.Data, 0o600); err != nil {
			return nil, fmt.Errorf("gitleaks: %s: %w", path, err)
		}
	}
	report := filepath.Join(scratch, "report.json")
	exitCode, err := s.run(ctx, scratch, dir, report)
	if err != nil {
		return nil, err
	}
	raw, readErr := readReport(report)
	switch exitCode {
	case 0:
		if readErr != nil {
			return nil, fmt.Errorf("gitleaks: clean exit: %w", readErr)
		}
		// JSON null decodes to a nil slice: only a present, empty array ("[]") is clean.
		if raw == nil {
			return nil, errors.New("gitleaks: clean exit with no findings array")
		}
		if len(raw) != 0 {
			return nil, errors.New("gitleaks: clean exit with a non-empty report")
		}
		return nil, nil
	case leaksFoundExitCode:
		if readErr != nil {
			return nil, fmt.Errorf("gitleaks: findings exit: %w", readErr)
		}
		if len(raw) == 0 {
			return nil, errors.New("gitleaks: findings exit with an empty report")
		}
		findings := make([]harvest.Finding, 0, len(raw))
		for _, f := range raw {
			item, ok := itemIndexOf(dir, f.File, len(items))
			if f.RuleID == "" || !ok {
				return nil, fmt.Errorf("gitleaks: findings exit with an invalid finding %+v", f)
			}
			findings = append(findings, harvest.Finding{Rule: f.RuleID, Item: item})
		}
		return findings, nil
	default:
		return nil, fmt.Errorf("gitleaks: unexpected exit code %d", exitCode)
	}
}

// itemIndexOf reports the index n (0 <= n < itemCount) whose scan copy file names exactly,
// rejecting a path game of "../", a subdirectory or a non-canonical number (e.g. "00" for "0")
// that a basename-only match would miss.
func itemIndexOf(dir, file string, itemCount int) (int, bool) {
	for n := 0; n < itemCount; n++ {
		if file == filepath.Join(dir, strconv.Itoa(n)) {
			return n, true
		}
	}
	return 0, false
}

// run runs the gitleaks binary over dir, reporting to report, and returns its exit code. An error
// means the process never produced a code to judge: a missing executable, or one gitleaks itself
// never reached.
func (s *Scanner) run(ctx context.Context, scratch, dir, report string) (int, error) {
	cmd := exec.CommandContext(ctx, s.Binary,
		"dir", dir, "--no-banner", "--redact", "--ignore-gitleaks-allow",
		"--report-format", "json", "--report-path", report, "--exit-code", strconv.Itoa(leaksFoundExitCode))
	cmd.Dir = scratch
	cmd.Env = filterGitleaksEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 0, fmt.Errorf("gitleaks: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return 0, nil
}

// filterGitleaksEnv is env without any GITLEAKS_* variable, so no ambient setting steers the scan.
func filterGitleaksEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, "GITLEAKS_") {
			out = append(out, kv)
		}
	}
	return out
}

// readReport decodes path's JSON array, preserving JSON null as a nil slice (distinct from a
// present, empty array): the caller reads that distinction to judge a clean exit.
func readReport(path string) ([]finding, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("gitleaks: report: %w", err)
	}
	var findings []finding
	if err := json.Unmarshal(raw, &findings); err != nil {
		return nil, fmt.Errorf("gitleaks: report: %w", err)
	}
	return findings, nil
}
