//go:build realproc && linux

package deploy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The deployer's build of the video toolchain on the host: its check image is smaller than the one agents run and
// holds no agent CLI. Inside a check container with no network, a 64 MiB /dev/shm and a host directory mounted
// read-only at /opt/video-models with ENGINE_MODELS_DIR set, the image runs each pinned tool at its pinned
// version (Node the base image's) and automation's shell tools (jq, rsync, zstd, sqlite3, mke2fs) from PATH, both
// browsers are where the image's ENV names them before anything seeds HOME (the HyperFrames chrome-headless-shell executable, Playwright's
// revision complete), HOME itself not yet made, with-video-home seeds HOME on /scratch with the pinned FFmpeg, and
// the mount refuses a write.
func TestDeployerBuildsTheVideoToolchain(t *testing.T) {
	images := newDeployerBuild(t)
	image := images.checkImage(t, videoKey)
	assertCheckImageWithoutCLIs(t, images, videoKey)
	_, recipe := videoImage(t)
	pins := parseContainerfile(recipe).args
	basePins := parseContainerfile(recipeOf(t, baseKey)).args
	browsers := bakedBrowsers(t, recipeOf(t, baseKey), recipe)

	models := t.TempDir()
	must(t, os.WriteFile(filepath.Join(models, "built-at"), []byte("/opt/video-models\n"), 0o644))
	script := strings.Join([]string{
		"set -eu",
		`test "$(node --version)" = "v` + basePins["NODE_VERSION"] + `"`,
		`uv --version | grep -F "` + pins["UV_VERSION"] + `"`,
		`go version | grep -F "go` + pins["GO_VERSION"] + ` "`,
		`openspec --version | grep -F "` + pins["OPENSPEC_VERSION"] + `"`,
		`psql --version | grep -F " ` + pins["PG_MAJOR"] + `."`,
		`ffmpeg -version | head -n 1 | grep -F "9.0.1"`,
		"command -v whisper-cli ffprobe python3 bash make git",
		"jq --version && rsync --version && zstd --version && sqlite3 --version && mke2fs -V",
		`python3 -c 'import sys; assert sys.version_info[:2] == (3, 13)'`,
		`test ! -e "$HOME"`,
		`test "$` + browsers.hfVar + `" = "` + browsers.hfValue + `"`,
		`test -x "` + browsers.hfBinary + `"`,
		`test -f "$PLAYWRIGHT_BROWSERS_PATH/chromium_headless_shell-` + pins["PW_CHROME_REVISION"] + `/INSTALLATION_COMPLETE"`,
		`test "$ENGINE_MODELS_DIR" = /opt/video-models && test -f "$ENGINE_MODELS_DIR/built-at"`,
		"! touch /opt/video-models/written 2>/dev/null",
		"touch /dev/shm/semaphore",
		`with-video-home sh -c 'test "$HOME" = /scratch/home && test -x "$HOME/.hermes/tools/ffmpeg-9.0.1-linux-x64/bin/ffmpeg"'`,
	}, "\n")
	hostCommand(t, "podman", append(checkContainer(), "--network", "none",
		"--tmpfs", "/dev/shm:size=64m,mode=1777",
		"--volume", models+":/opt/video-models:ro", "--env", "ENGINE_MODELS_DIR=/opt/video-models",
		image, "sh", "-c", script)...)
}
