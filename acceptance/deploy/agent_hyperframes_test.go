package deploy_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// studioHyperFramesVersion is the HyperFrames version studio renders with (its engine/node_modules), the one the base
// image pins so a turn's lint, snapshot and render match the final render.
const studioHyperFramesVersion = "0.10.44"

// baseKey is the manifest key of the image every other one builds FROM: what agents and checks share.
const baseKey = "base"

// header is a Containerfile's leading comment block, the image's own doc.
func header(recipe string) string {
	var out strings.Builder
	for line := range strings.Lines(recipe) {
		if !strings.HasPrefix(line, "#") {
			break
		}
		out.WriteString(line)
	}
	return out.String()
}

// AC-3: the base image, which the agent image and every check image build FROM, pins the HyperFrames CLI at studio's render version by one variable: ARG HYPERFRAMES_VERSION
// holds it, the version's text appears nowhere else in the file, the install takes the package at that variable, the
// file's header names the variable, and no other image declares it.
func TestBaseImagePinsHyperFramesOnce(t *testing.T) {
	recipe := recipeOf(t, baseKey)
	image := parseContainerfile(recipe)
	if got := image.args["HYPERFRAMES_VERSION"]; got != studioHyperFramesVersion {
		t.Fatalf("ARG HYPERFRAMES_VERSION = %q, want studio's %s", got, studioHyperFramesVersion)
	}
	if n := strings.Count(recipe, studioHyperFramesVersion); n != 1 {
		t.Errorf("the base Containerfile names %s %d times, want once, in its one pin", studioHyperFramesVersion, n)
	}
	if !strings.Contains(recipe, "@${HYPERFRAMES_VERSION}") {
		t.Error("the base image installs no package at @${HYPERFRAMES_VERSION}")
	}
	if !strings.Contains(header(recipe), "HYPERFRAMES_VERSION") {
		t.Errorf("the base Containerfile's header does not name HYPERFRAMES_VERSION:\n%s", header(recipe))
	}
	for key, row := range manifest(t) {
		if key == baseKey {
			continue
		}
		other := string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile")))
		if strings.Contains(other, "HYPERFRAMES_VERSION") || strings.Contains(other, studioHyperFramesVersion) {
			t.Errorf("images/%s/Containerfile pins HyperFrames too; the base image owns the pin", row.Dir)
		}
	}
}

// AC-3: the base image owns the downloads a HyperFrames turn needs, each checked against its testdata/upstream.toml
// base row (pinnedDownloads): the pinned Node, FFmpeg with ffprobe, and HyperFrames' chrome-headless-shell unpacked at
// a path holding its HF_CHROME_VERSION, which HYPERFRAMES_BROWSER_PATH and PRODUCER_HEADLESS_SHELL_PATH name, outside
// /tmp, which a turn's container mounts fresh.
func TestBaseImageBakesHyperFramesBrowserFFmpegAndNode(t *testing.T) {
	image, recipe := pinnedDownloads(t, baseKey)
	for _, arg := range []string{"NODE_VERSION", "FFMPEG_URL", "HF_CHROME_VERSION"} {
		if image.args[arg] == "" {
			t.Errorf("the base image declares no ARG %s", arg)
		}
	}
	_, _, binary := hyperFramesBrowser(t, recipe)
	if !strings.Contains(binary, image.args["HF_CHROME_VERSION"]) {
		t.Errorf("the HyperFrames browser %s is at a path that does not hold its pinned version", binary)
	}
	if binary == "/tmp" || strings.HasPrefix(binary, "/tmp/") {
		t.Errorf("the HyperFrames browser %s is under /tmp", binary)
	}
	env := envAssignments(recipe, image.args)
	for _, name := range []string{"HYPERFRAMES_BROWSER_PATH", "PRODUCER_HEADLESS_SHELL_PATH"} {
		if env[name] != binary {
			t.Errorf("ENV %s = %q, want the HyperFrames browser %s", name, env[name], binary)
		}
	}
	if !strings.Contains(recipe, "ffprobe") {
		t.Error("the base image unpacks no ffprobe")
	}
}

// AC-3: one owner per pin: the video image declares none of the pins it now inherits from the base image (Node,
// FFmpeg, HyperFrames' browser) and sets neither browser variable itself.
func TestVideoImageInheritsTheBasesPins(t *testing.T) {
	_, recipe := videoImage(t)
	image := parseContainerfile(recipe)
	for _, arg := range []string{"NODE_VERSION", "NODE_SHA256", "FFMPEG_URL", "FFMPEG_SHA256", "HF_CHROME_VERSION", "HF_CHROME_SHA256"} {
		if _, declared := image.args[arg]; declared {
			t.Errorf("the video image declares ARG %s; the base image owns it", arg)
		}
	}
	env := envAssignments(recipe, image.args)
	for _, name := range []string{"HYPERFRAMES_BROWSER_PATH", "PRODUCER_HEADLESS_SHELL_PATH"} {
		if _, set := env[name]; set {
			t.Errorf("the video image sets %s itself; it inherits the base image's", name)
		}
	}
}
