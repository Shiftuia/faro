//go:build realproc && linux

package deploy_test

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// hyperFramesScene is the one-scene HyperFrames composition of testdata/hyperframes-scene, copied into a fresh,
// canonical folder the container may write.
func hyperFramesScene(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	entries, err := os.ReadDir("testdata/hyperframes-scene")
	must(t, err)
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join("testdata/hyperframes-scene", e.Name()))
		must(t, err)
		must(t, os.WriteFile(filepath.Join(dir, e.Name()), raw, 0o644))
	}
	return dir
}

// AC-3: the agent image, built as the deployer builds it and run as an agent.run turn's container is (read-only root,
// a fresh /tmp, keep-id, no capabilities, no network, the task's folder bound read-write at its own path as the working
// directory), answers `npx hyperframes --version` and `hyperframes --version` with studio's version and runs ffmpeg and
// ffprobe; `npx hyperframes snapshot` of the one-scene fixture, offline and on CPU, leaves a PNG in that folder, seen
// on the host once the container is gone.
func TestAgentImageRunsHyperFramesOffline(t *testing.T) {
	root := shipped.Root(t)
	row := manifest(t)["agent"]
	ref := fmt.Sprintf("%s:realproc-agent-%d", row.Name, os.Getpid())
	dir := filepath.Join(root, "images", row.Dir)
	hostCommand(t, "podman", "build", "--tag", ref, "--file", filepath.Join(dir, "Containerfile"), dir)
	t.Cleanup(func() { _ = exec.Command("podman", "rmi", "--force", ref).Run() })

	workdir := hyperFramesScene(t)
	script := strings.Join([]string{
		"set -eu",
		`mkdir -p "$HOME"`,
		`npx --no-install hyperframes --version | grep -F "` + studioHyperFramesVersion + `"`,
		`hyperframes --version | grep -F "` + studioHyperFramesVersion + `"`,
		"ffmpeg -version | head -n 1",
		"ffprobe -version | head -n 1",
		"npx --no-install hyperframes snapshot",
	}, "\n")
	hostCommand(t, "podman", "run", "--rm", "--pull", "never", "--userns", "keep-id", "--cap-drop", "all",
		"--security-opt", "no-new-privileges", "--read-only", "--read-only-tmpfs=false",
		"--tmpfs", "/tmp:size=1024m,mode=1777", "--network", "none",
		"--volume", workdir+":"+workdir+":rw", "--workdir", workdir,
		"--env", "HOME=/tmp/home", "--env", "TMPDIR=/tmp", "--entrypoint", "", ref, "sh", "-c", script)

	var pngs []string
	must(t, filepath.WalkDir(workdir, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.EqualFold(filepath.Ext(path), ".png") {
			pngs = append(pngs, path)
		}
		return err
	}))
	if len(pngs) == 0 {
		t.Fatalf("the snapshot left no PNG in the workdir %s", workdir)
	}
}
