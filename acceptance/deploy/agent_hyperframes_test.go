package deploy_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// studioHyperFramesVersion is the HyperFrames version studio renders with (its engine/node_modules), the one the agent
// image pins so a turn's lint, snapshot and render match the final render.
const studioHyperFramesVersion = "0.10.44"

// agentContainerfile is the agent image's Containerfile text, failing the test without its manifest row.
func agentContainerfile(t *testing.T) string {
	t.Helper()
	row, ok := manifest(t)["agent"]
	if !ok {
		t.Fatal("no manifest row for the agent image")
	}
	return string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile")))
}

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

// AC-3: the agent image pins the HyperFrames CLI at studio's render version by one variable: ARG HYPERFRAMES_VERSION
// holds it, the version's text appears nowhere else in the file, the install takes the package at that variable, the
// file's header names the variable, and no other image declares it.
func TestAgentImagePinsHyperFramesOnce(t *testing.T) {
	recipe := agentContainerfile(t)
	image := parseContainerfile(recipe)
	if got := image.args["HYPERFRAMES_VERSION"]; got != studioHyperFramesVersion {
		t.Fatalf("ARG HYPERFRAMES_VERSION = %q, want studio's %s", got, studioHyperFramesVersion)
	}
	if n := strings.Count(recipe, studioHyperFramesVersion); n != 1 {
		t.Errorf("the agent Containerfile names %s %d times, want once, in its one pin", studioHyperFramesVersion, n)
	}
	if !strings.Contains(recipe, "@${HYPERFRAMES_VERSION}") {
		t.Error("the agent image installs no package at @${HYPERFRAMES_VERSION}")
	}
	if !strings.Contains(header(recipe), "HYPERFRAMES_VERSION") {
		t.Errorf("the agent Containerfile's header does not name HYPERFRAMES_VERSION:\n%s", header(recipe))
	}
	for key, row := range manifest(t) {
		if key == "agent" {
			continue
		}
		other := string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile")))
		if strings.Contains(other, "HYPERFRAMES_VERSION") || strings.Contains(other, studioHyperFramesVersion) {
			t.Errorf("images/%s/Containerfile pins HyperFrames too; the agent image owns the pin", row.Dir)
		}
	}
}

// AC-3: the agent image owns the downloads a HyperFrames turn needs, each checked against its testdata/upstream.toml
// agent row (agentDownloads): the pinned Node, FFmpeg with ffprobe, and HyperFrames' chrome-headless-shell unpacked at
// a path holding its HF_CHROME_VERSION, which HYPERFRAMES_BROWSER_PATH and PRODUCER_HEADLESS_SHELL_PATH name, outside
// /tmp, which a turn's container mounts fresh.
func TestAgentImageBakesHyperFramesBrowserFFmpegAndNode(t *testing.T) {
	image, recipe := agentDownloads(t)
	for _, arg := range []string{"NODE_VERSION", "FFMPEG_URL", "HF_CHROME_VERSION"} {
		if image.args[arg] == "" {
			t.Errorf("the agent image declares no ARG %s", arg)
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
		t.Error("the agent image unpacks no ffprobe")
	}
}

// AC-3: one owner per pin: the video image declares none of the pins it now inherits from the agent image (Node,
// FFmpeg, HyperFrames' browser) and sets neither browser variable itself.
func TestVideoImageInheritsTheAgentsPins(t *testing.T) {
	_, recipe := videoImage(t)
	image := parseContainerfile(recipe)
	for _, arg := range []string{"NODE_VERSION", "NODE_SHA256", "FFMPEG_URL", "FFMPEG_SHA256", "HF_CHROME_VERSION", "HF_CHROME_SHA256"} {
		if _, declared := image.args[arg]; declared {
			t.Errorf("the video image declares ARG %s; the agent image owns it", arg)
		}
	}
	env := envAssignments(recipe, image.args)
	for _, name := range []string{"HYPERFRAMES_BROWSER_PATH", "PRODUCER_HEADLESS_SHELL_PATH"} {
		if _, set := env[name]; set {
			t.Errorf("the video image sets %s itself; it inherits the agent image's", name)
		}
	}
}
