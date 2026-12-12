package step10b_test

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

// The verified release: the Docker Registry manifest for debian:13-slim returned
// this digest, and the integrity-checked npm artifact for Claude Code 2.1.332
// Linux x64 contains both flags Faro passes. Moving either needs a new check.
const (
	verifiedBase    = "docker.io/library/debian:13-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0"
	verifiedVersion = "2.1.332"
)

// AC-1. Inspect the production recipe without building an image or running
// the pinned CLI. Every external base must carry a digest.
func TestAgentImageRecipePinsBaseAndCLI(t *testing.T) {
	raw, err := os.ReadFile("../../images/agent/Containerfile")
	if err != nil {
		t.Fatalf("read production agent image recipe: %v", err)
	}
	var bases int
	var cliVersion, installation, entrypoint bool
	recipe := strings.ReplaceAll(string(raw), "\\\n", " ")
	for line := range strings.SplitSeq(recipe, "\n") {
		instruction, operands, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch instruction {
		case "FROM":
			fields := strings.Fields(operands)
			if len(fields) > 0 && strings.HasPrefix(fields[0], "--platform=") {
				fields = fields[1:]
			}
			if len(fields) == 0 {
				t.Error("FROM omits the base image")
			} else if fields[0] != "scratch" {
				bases++
				verifyImageDigest(t, fields[0])
				if fields[0] != verifiedBase {
					t.Errorf("agent image base %q is not the verified debian:13-slim index digest", fields[0])
				}
			}
		case "ARG":
			key, value, _ := strings.Cut(strings.TrimSpace(operands), "=")
			if key == "CLAUDE_CODE_VERSION" {
				cliVersion = exactVersion(value)
				if value != verifiedVersion {
					t.Errorf("agent image installs Claude Code %q, not the verified release %s", value, verifiedVersion)
				}
			}
		case "RUN":
			// The CLI reaches the model API over the container's default network: no bridge to a proxy socket.
			if slices.Contains(strings.Fields(operands), "socat") {
				t.Error("the agent image installs socat, a bridge to a proxy the container no longer has")
			}
			if strings.Contains(operands, "@anthropic-ai/claude-code") {
				installation = strings.Contains(operands, "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}")
				if !installation {
					t.Error("Claude Code installation must reference its version pin")
				}
			}
		case "ENTRYPOINT":
			var argv []string
			entrypoint = json.Unmarshal([]byte(operands), &argv) == nil && len(argv) > 0 &&
				slices.Contains([]string{"/usr/bin/tini", "/sbin/tini", "/usr/local/bin/tini"}, argv[0])
		}
	}
	if bases == 0 || !cliVersion || !installation || !entrypoint {
		t.Errorf("agent image needs a digest-pinned base, an exact Claude Code installation and tini PID 1 (bases=%d, version=%t, install=%t, tini=%t)",
			bases, cliVersion, installation, entrypoint)
	}
}

func verifyImageDigest(t *testing.T, base string) {
	t.Helper()
	name, digest, found := strings.Cut(base, "@sha256:")
	if _, err := hex.DecodeString(digest); !found || name == "" || len(digest) != 64 || err != nil {
		t.Errorf("FROM base %q has no literal SHA-256 digest", base)
	}
}

func exactVersion(s string) bool {
	parts := strings.Split(s, ".")
	return len(parts) == 3 && !slices.ContainsFunc(parts, func(part string) bool {
		return part == "" || strings.ContainsFunc(part, func(r rune) bool { return r < '0' || r > '9' })
	})
}
