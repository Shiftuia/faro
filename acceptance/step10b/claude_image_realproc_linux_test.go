//go:build realproc && linux

package step10b_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// AC-1 (task 81201): the agent image builds with Claude Code 2.1.355 and, inside a confined offline
// container, `claude --version` reports 2.1.355 and CLAUDE_CODE_EXTRA_BODY is unset.
func TestAgentImageBuildsWithClaudeCode21355(t *testing.T) {
	root := shipped.Root(t)
	dir := filepath.Join(root, "images", "agent")
	ref := fmt.Sprintf("localhost/faro-agent:realproc-claude-%d", os.Getpid())

	build := exec.CommandContext(t.Context(), "podman", "build", "--tag", ref, "--file", filepath.Join(dir, "Containerfile"), dir)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("podman build agent image: %v\n%s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("podman", "rmi", "--force", ref).Run() })

	script := "set -eu; claude --version; test -z \"${CLAUDE_CODE_EXTRA_BODY-}\""
	run := exec.CommandContext(t.Context(), "podman", "run", "--rm", "--pull", "never",
		"--userns", "keep-id", "--cap-drop", "all", "--security-opt", "no-new-privileges",
		"--read-only", "--read-only-tmpfs=false", "--tmpfs", "/tmp:size=256m,mode=1777",
		"--network", "none", "--env", "HOME=/tmp/home", "--env", "TMPDIR=/tmp",
		"--entrypoint", "", ref, "sh", "-c", script)
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("podman run claude --version: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), claudeCodeVersion) {
		t.Errorf("claude --version = %q, want %s", strings.TrimSpace(string(out)), claudeCodeVersion)
	}
}
