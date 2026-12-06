//go:build realproc && linux

package deploy_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// gateExecutables are what faro's own `make check` runs beyond a Debian base: the Go toolchain and its linters,
// sqlc, the openspec CLI doccheck previews with and the Node it runs on, gitleaks for the harvest suite and
// dbus-daemon for the private bus the cmd/faro tests start.
var gateExecutables = []string{"go", "make", "git", "sqlc", "go-arch-lint", "golangci-lint", "node", "openspec",
	"gitleaks", "dbus-daemon"}

// The deployer's build, run on the host: agent first, then every from_agent row FROM the agent image by digest
// with --pull=never, each pin checked as the image downloads it. The Go toolchain image then carries every
// executable the gate runs, at the gate's versions, and the gate tests that need gitleaks and a private bus pass
// inside a container confined as a check container is, with the checkout and the module cache mounted.
func TestDeployerBuildsTheToolchainThatRunsFarosGate(t *testing.T) {
	root := shipped.Root(t)
	rows := manifest(t)
	tag := fmt.Sprintf("realproc-%d", os.Getpid())
	build := func(key string, extra ...string) string {
		row := rows[key]
		ref := row.Name + ":" + tag
		dir := filepath.Join(root, "images", row.Dir)
		args := append(append([]string{"build", "--tag", ref}, extra...), "--file", filepath.Join(dir, "Containerfile"), dir)
		hostCommand(t, "podman", args...)
		t.Cleanup(func() { _ = exec.Command("podman", "rmi", "--force", ref).Run() })
		return ref
	}
	agent := build("agent")
	digest := strings.TrimSpace(hostCommand(t, "podman", "image", "inspect", agent, "--format", "{{.Digest}}"))
	built := map[string]string{"agent": agent}
	for key, row := range rows {
		if row.FromAgent {
			built[key] = build(key, "--pull=never", "--build-arg", "AGENT_IMAGE="+rows["agent"].Name+"@"+digest)
		}
	}
	image := built[faroToolchain(t)]
	if image == "" {
		t.Fatalf("no image built for faro's toolchain from %v", rows)
	}

	t.Run("gate executables", func(t *testing.T) {
		script := "set -e; for x in " + strings.Join(gateExecutables, " ") + "; do command -v \"$x\"; done; " +
			"go version; sqlc version; go-arch-lint version; golangci-lint version; gitleaks version; " +
			"dbus-daemon --version; node --version; openspec --version"
		out := hostCommand(t, "podman", append(checkContainer(), image, "sh", "-c", script)...)
		gate := assignments(string(shipped.Read(t, "scripts/check.sh")), "")
		for _, want := range []string{gate["sqlc_version"], gate["go_arch_lint_version"], "go" + goModVersion(t)} {
			if !strings.Contains(out, want) {
				t.Errorf("the toolchain image does not report %s:\n%s", want, out)
			}
		}
	})

	t.Run("gate tests needing gitleaks and a private bus", func(t *testing.T) {
		modcache := strings.TrimSpace(hostCommand(t, "go", "env", "GOMODCACHE"))
		args := append(checkContainer(),
			"--volume", root+":"+root+":ro", "--volume", modcache+":"+modcache+":ro", "--workdir", root,
			"--env", "GOMODCACHE="+modcache, "--env", "GOPROXY=off", "--env", "GOFLAGS=-buildvcs=false -count=1",
			image, "go", "test", "./acceptance/harvest", "./cmd/faro")
		hostCommand(t, "podman", args...)
	})

	// The image's headless chromium photographs the UI with no network at all: the ui-shots suite runs inside it,
	// confined as a check container and without a network namespace of its own.
	t.Run("ui-shots offline", func(t *testing.T) {
		modcache := strings.TrimSpace(hostCommand(t, "go", "env", "GOMODCACHE"))
		args := append(checkContainer(), "--network", "none",
			"--volume", root+":"+root+":ro", "--volume", modcache+":"+modcache+":ro", "--workdir", root,
			"--env", "GOMODCACHE="+modcache, "--env", "GOPROXY=off", "--env", "GOFLAGS=-buildvcs=false -count=1",
			image, "sh", "-c", "chromium --version && test -s /usr/share/fonts/truetype/dejavu/DejaVuSans.ttf && "+
				"go test -tags realproc -run '^TestUIShots' ./acceptance/uishots")
		hostCommand(t, "podman", args...)
	})
}

// checkContainer is `podman run` confined as faro's check container is (adapters/podman checkCreateArgs): the
// owner's uid, no capability or new privilege, a read-only image with tmpfs /tmp and the repo contract's /scratch.
// An explicit, empty --entrypoint overrides the image's own inherited one (tini supervising sleep infinity), so
// the argv that follows the image name runs directly, as production's own podman exec does after its create.
func checkContainer() []string {
	return []string{"run", "--rm", "--pull", "never", "--userns", "keep-id", "--cap-drop", "all",
		"--security-opt", "no-new-privileges", "--read-only", "--read-only-tmpfs=false",
		"--tmpfs", "/tmp:size=512m,mode=1777", "--tmpfs", "/scratch:size=4096m,mode=1777", "--env", "TMPDIR=/tmp",
		"--entrypoint", ""}
}

// hostCommand runs a host command to its end, failing the test with its output when it fails.
func hostCommand(t *testing.T, name string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return string(out)
}
