package codex_test

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// AC-1: the agent image carries the Codex CLI beside Claude Code, installed at an exact version
// pin the image recipe declares, so a codex route runs in the same agent container.
func TestAgentImageInstallsAPinnedCodexCLI(t *testing.T) {
	raw, err := os.ReadFile("../../images/agent/Containerfile")
	must(t, err)
	var version, install bool
	recipe := strings.ReplaceAll(string(raw), "\\\n", " ")
	for line := range strings.SplitSeq(recipe, "\n") {
		instruction, operands, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch instruction {
		case "ARG":
			key, value, _ := strings.Cut(strings.TrimSpace(operands), "=")
			if key == "CODEX_VERSION" {
				parts := strings.Split(value, ".")
				version = len(parts) == 3 && !slices.ContainsFunc(parts, func(part string) bool {
					return part == "" || strings.ContainsFunc(part, func(r rune) bool { return r < '0' || r > '9' })
				})
			}
		case "RUN":
			for _, field := range strings.Fields(operands) {
				if strings.HasPrefix(field, "@openai/codex") {
					install = field == "@openai/codex@${CODEX_VERSION}"
				}
			}
		}
	}
	if !version || !install {
		t.Errorf("agent image: CODEX_VERSION exact=%v, installs @openai/codex@${CODEX_VERSION}=%v", version, install)
	}
}
