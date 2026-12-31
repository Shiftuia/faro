//go:build realproc && linux

package deploy_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// gateExecutables are what faro's own `make check` runs beyond a Debian base: the Go toolchain and its linters,
// sqlc, the openspec CLI doccheck previews with and the Node it runs on, gitleaks for the harvest suite and
// dbus-daemon for the private bus the cmd/faro tests start.
var gateExecutables = []string{"go", "make", "git", "sqlc", "go-arch-lint", "golangci-lint", "node", "openspec",
	"gitleaks", "dbus-daemon"}

// deployerBuild builds manifest images on the host as the deployer does, each once: a row FROM the row it names, by
// digest, as BASE_IMAGE with --pull=never, each pin checked as the image downloads it.
type deployerBuild struct {
	rows  map[string]imageRow
	tag   string
	built map[string]string
}

func newDeployerBuild(t *testing.T) *deployerBuild {
	return &deployerBuild{rows: manifest(t), tag: fmt.Sprintf("realproc-%d", os.Getpid()), built: map[string]string{}}
}

// image is the ref of key's image, the one its agents run.
func (b *deployerBuild) image(t *testing.T, key string) string {
	t.Helper()
	return b.build(t, key, b.rows[key].Name, b.rows[key].From)
}

// checkImage is the ref of the image key's checks run: the same directory built FROM its check_from row.
func (b *deployerBuild) checkImage(t *testing.T, key string) string {
	t.Helper()
	if b.rows[key].CheckFrom == "" {
		t.Fatalf("[images.%s] names no check_from", key)
	}
	return b.build(t, key, b.rows[key].Name+"-check", b.rows[key].CheckFrom)
}

func (b *deployerBuild) build(t *testing.T, key, name, from string) string {
	t.Helper()
	if ref := b.built[name]; ref != "" {
		return ref
	}
	ref, dir := name+":"+b.tag, filepath.Join(shipped.Root(t), "images", b.rows[key].Dir)
	args := []string{"build", "--tag", ref}
	if from != "" {
		base := b.image(t, from)
		digest := strings.TrimSpace(hostCommand(t, "podman", "image", "inspect", base, "--format", "{{.Digest}}"))
		args = append(args, "--pull=never", "--build-arg", "BASE_IMAGE="+b.rows[from].Name+"@"+digest)
	}
	hostCommand(t, "podman", append(args, "--file", filepath.Join(dir, "Containerfile"), dir)...)
	t.Cleanup(func() { _ = exec.Command("podman", "rmi", "--force", ref).Run() })
	b.built[name] = ref
	return ref
}

// assertCheckImageWithoutCLIs builds both images of key's toolchain, logs their sizes and checks that every agent CLI
// is on the PATH of the one agents run and none on the PATH of the smaller one checks run.
func assertCheckImageWithoutCLIs(t *testing.T, b *deployerBuild, key string) {
	t.Helper()
	size := func(ref string) int64 {
		n, err := strconv.ParseInt(strings.TrimSpace(hostCommand(t, "podman", "image", "inspect", ref, "--format", "{{.Size}}")), 10, 64)
		must(t, err)
		return n
	}
	agents, checks := b.image(t, key), b.checkImage(t, key)
	for command := range agentCLIs {
		hostCommand(t, "podman", append(checkContainer(), agents, "sh", "-c", "command -v "+command)...)
		hostCommand(t, "podman", append(checkContainer(), checks, "sh", "-c", "! command -v "+command)...)
	}
	before, after := size(agents), size(checks)
	t.Logf("[images.%s] %d bytes with the agent CLIs, %d bytes for checks", key, before, after)
	if after >= before {
		t.Errorf("the check image of [images.%s] is %d bytes, not smaller than the %d bytes agents run", key, after, before)
	}
}

// The deployer's build, run on the host, of the Go toolchain. Its check image holds no agent CLI, carries every
// executable the gate runs, at the gate's versions, and the gate tests that need gitleaks and a private bus pass
// inside a container confined as a check container is, with the checkout and the module cache mounted.
func TestDeployerBuildsTheToolchainThatRunsFarosGate(t *testing.T) {
	root := shipped.Root(t)
	images := newDeployerBuild(t)
	image := images.checkImage(t, faroToolchain(t))

	t.Run("no agent CLI", func(t *testing.T) { assertCheckImageWithoutCLIs(t, images, faroToolchain(t)) })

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
