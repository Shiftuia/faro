// Package gitleaks is the harvest.SecretScanner adapter of the gitleaks CLI (a tool the owner
// already runs in pre-push hooks): it scans the harvest's own commit and message directly, never
// passing a secret's own bytes on any argv.
package gitleaks

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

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

// flags are the options common to both of Scan's gitleaks invocations: the report goes to standard output as JSON,
// and --redact keeps every secret out of it (only File, StartLine and RuleID are read from it regardless, since
// Match and Message hold context text).
var flags = []string{"--no-banner", "--redact", "--ignore-gitleaks-allow", "--exit-code", strconv.Itoa(leaksFoundExitCode),
	"--report-format", "json", "--report-path", "-"}

// maxFileBytes is contract.SecretFinding.File's bound.
const maxFileBytes = 512

// Scan runs `gitleaks git` over base..commit in repo, inline allow comments ignored, then
// `gitleaks stdin` over message, which the git scan never reads: both run with repo as their
// working directory, never the workspace. Exit 0 of both is clean; the configured leak code of
// either is a leak whose report's findings are returned, those of both scans, ordered by file
// (the message's empty one first), line and rule. A leak code with no finding in its report, any
// other exit, or a start failure is an error naming the code and gitleaks' stderr.
func (s *Scanner) Scan(ctx context.Context, repo string, base, commit contract.GitSHA, message string) ([]contract.SecretFinding, error) {
	gitArgs := append(append([]string{"git"}, flags...), "--log-opts="+string(base)+".."+string(commit), repo)
	found, err := s.scan(ctx, repo, nil, gitArgs...)
	if err != nil {
		return nil, err
	}
	stdinArgs := append([]string{"stdin"}, flags...)
	inMessage, err := s.scan(ctx, repo, strings.NewReader(message), stdinArgs...)
	if err != nil {
		return nil, err
	}
	for i := range inMessage {
		inMessage[i].File = ""
	}
	found = append(found, inMessage...)
	slices.SortFunc(found, func(a, b contract.SecretFinding) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.StartLine, b.StartLine), cmp.Compare(a.RuleID, b.RuleID))
	})
	return found, nil
}

// scan runs one gitleaks invocation and returns its findings: none for exit 0.
func (s *Scanner) scan(ctx context.Context, dir string, stdin *strings.Reader, args ...string) ([]contract.SecretFinding, error) {
	code, stdout, stderr, err := s.run(ctx, dir, stdin, args...)
	if err != nil {
		return nil, err
	}
	switch code {
	case 0:
		return nil, nil
	case leaksFoundExitCode:
		return parseReport(args[0], stdout)
	default:
		return nil, fmt.Errorf("gitleaks: %s: exit %d: %s", args[0], code, stderr)
	}
}

// parseReport reads a leak's findings from gitleaks' JSON report; an unreadable report or one
// naming no finding is an error, since the owner could not judge a verdict with nothing behind it.
func parseReport(sub string, report []byte) ([]contract.SecretFinding, error) {
	var rows []struct {
		RuleID    string
		StartLine int
		File      string
	}
	if err := json.Unmarshal(report, &rows); err != nil {
		return nil, fmt.Errorf("gitleaks: %s: leak code with an unreadable report: %w", sub, err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("gitleaks: %s: leak code with a report naming no finding", sub)
	}
	out := make([]contract.SecretFinding, len(rows))
	for i, r := range rows {
		out[i] = contract.SecretFinding{File: cutUTF8(r.File, maxFileBytes), StartLine: max(r.StartLine, 1), RuleID: r.RuleID}
	}
	return out, nil
}

// cutUTF8 cuts s to at most n bytes on a character boundary.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// run runs the gitleaks binary with args in dir, reading stdin when given, and returns its exit
// code, stdout (the report) and stderr. A non-nil error means the process never produced a code to judge: a missing
// executable, or one gitleaks itself never reached.
func (s *Scanner) run(ctx context.Context, dir string, stdin *strings.Reader, args ...string) (code int, stdout []byte, stderr string, err error) {
	cmd := exec.CommandContext(ctx, s.Binary, args...)
	cmd.Dir = dir
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var buf, out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &buf
	if runErr := cmd.Run(); runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			return exitErr.ExitCode(), out.Bytes(), strings.TrimSpace(buf.String()), nil
		}
		return 0, nil, "", fmt.Errorf("gitleaks: %w", runErr)
	}
	return 0, out.Bytes(), strings.TrimSpace(buf.String()), nil
}
