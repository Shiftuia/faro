package deploy_test

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// hostTools are what a toolchain container lacks and the host has: the container runtime, the service manager and
// the broker daemon.
var hostTools = map[string]bool{"podman": true, "systemctl": true, "systemd-run": true, "busctl": true, "hostres": true}

// hostDrivingPackages are the packages whose tests drive containers, units or the broker, each through a fake on its
// own PATH or behind the realproc tag.
var hostDrivingPackages = []string{"./cmd/faro", "./acceptance/daemon", "./acceptance/step10", "./acceptance/step10b"}

// The gate passes inside the toolchain container: with no container runtime, service manager or broker daemon on
// PATH and no user bus, the tests that drive them pass, skipping where they need the real host. What the image
// itself must carry, gitleaks and dbus-daemon among it, TestDeployerBuildsTheToolchainThatRunsFarosGate checks in
// the built image (realproc).
func TestGateTestsNeedNoHostContainerOrServiceManager(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the host-driving packages again with a reduced PATH; skipped with -short")
	}
	bin := t.TempDir()
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		entries, err := os.ReadDir(dir)
		if err != nil || dir == "" {
			continue
		}
		for _, e := range entries {
			link := filepath.Join(bin, e.Name())
			if hostTools[e.Name()] {
				continue
			}
			if _, err := os.Lstat(link); err == nil {
				continue
			}
			target, err := filepath.Abs(filepath.Join(dir, e.Name()))
			must(t, err)
			must(t, os.Symlink(target, link))
		}
	}
	env := []string{"PATH=" + bin}
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != "PATH" && name != "DBUS_SESSION_BUS_ADDRESS" && name != "XDG_RUNTIME_DIR" {
			env = append(env, kv)
		}
	}
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"test", "-count=1"}, hostDrivingPackages...)...)
	cmd.Dir = shipped.Root(t)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go test without %v on PATH: %v\n%s", slices.Sorted(maps.Keys(hostTools)), err, out)
	}
}
