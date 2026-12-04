// Package gitleaks is the harvest.SecretScanner adapter of the gitleaks CLI (a tool the owner
// already runs in pre-push hooks): it scans the harvest's own commit and message directly, never
// passing a secret's own bytes on any argv.
package gitleaks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// leaksFoundExitCode is the exit code Faro asks gitleaks to use when it finds a leak: distinct
// from an ordinary process failure (2) and a usage error (1), the verdict is Faro's own exit code
// alone, never gitleaks' report.
const leaksFoundExitCode = 91

// Scanner runs the gitleaks binary at Binary.
type Scanner struct {
	Binary string
}

// New returns a harvest.SecretScanner that runs the gitleaks executable at binary.
func New(binary string) *Scanner {
	return &Scanner{Binary: binary}
}

// flags are the options common to both of Scan's gitleaks invocations.
var flags = []string{"--no-banner", "--redact", "--ignore-gitleaks-allow", "--exit-code", strconv.Itoa(leaksFoundExitCode)}

// Scan runs `gitleaks git` over base..commit in repo, inline allow comments ignored, then
// `gitleaks stdin` over message, which the git scan never reads: both run with repo as their
// working directory, never the workspace. Exit 0 of both is clean; the configured leak code of
// either is a leak; any other exit, or a start failure, is an error naming the code and gitleaks'
// stderr.
func (s *Scanner) Scan(ctx context.Context, repo string, base, commit contract.GitSHA, message string) (bool, error) {
	gitArgs := append(append([]string{"git"}, flags...), "--log-opts="+string(base)+".."+string(commit), repo)
	code, stderr, err := s.run(ctx, repo, nil, gitArgs...)
	if err != nil {
		return false, err
	}
	switch code {
	case 0:
	case leaksFoundExitCode:
		return true, nil
	default:
		return false, fmt.Errorf("gitleaks: git: exit %d: %s", code, stderr)
	}
	stdinArgs := append([]string{"stdin"}, flags...)
	code, stderr, err = s.run(ctx, repo, strings.NewReader(message), stdinArgs...)
	if err != nil {
		return false, err
	}
	switch code {
	case 0:
		return false, nil
	case leaksFoundExitCode:
		return true, nil
	default:
		return false, fmt.Errorf("gitleaks: stdin: exit %d: %s", code, stderr)
	}
}

// run runs the gitleaks binary with args in dir, reading stdin when given, and returns its exit
// code and stderr. A non-nil error means the process never produced a code to judge: a missing
// executable, or one gitleaks itself never reached.
func (s *Scanner) run(ctx context.Context, dir string, stdin *strings.Reader, args ...string) (code int, stderr string, err error) {
	cmd := exec.CommandContext(ctx, s.Binary, args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var buf bytes.Buffer
	cmd.Stderr = &buf
	if runErr := cmd.Run(); runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return exitErr.ExitCode(), strings.TrimSpace(buf.String()), nil
		}
		return 0, "", fmt.Errorf("gitleaks: %w", runErr)
	}
	return 0, strings.TrimSpace(buf.String()), nil
}
