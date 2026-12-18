package deploy_test

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// cftURL is the Chrome for Testing chrome-headless-shell download of version.
func cftURL(version string) string {
	return "https://storage.googleapis.com/chrome-for-testing-public/" + version + "/linux64/chrome-headless-shell-linux64.zip"
}

// videoBrowsers is where the video image's two browsers are baked: hfVar is the ENV variable naming the HyperFrames
// chrome-headless-shell, set to hfValue (its binary, or a directory holding the unpacked browser), and hfBinary is
// that binary, all read from the agent image's Containerfile, which owns that browser and the video image inherits;
// pwRoot is PLAYWRIGHT_BROWSERS_PATH and env the video image's own ENV, read from its Containerfile. A missing piece
// fails the test.
type videoBrowsers struct {
	hfVar, hfValue, hfBinary, pwRoot string
	env                              map[string]string
}

// unpackedAt is the directory recipe unzips the Chrome for Testing download of version into, empty without one.
func unpackedAt(recipe, version string) string {
	image := parseContainerfile(recipe)
	unzips := unzipTargets(recipe, image.args)
	for path, url := range image.downloads {
		if url == cftURL(version) {
			return unzips[path]
		}
	}
	return ""
}

// hyperFramesBrowser is the agent image's HyperFrames chrome-headless-shell: the binary it unpacks at its
// HF_CHROME_VERSION and the first ENV variable, by name, that names it or a directory holding it.
func hyperFramesBrowser(t *testing.T, agentRecipe string) (variable, value, binary string) {
	t.Helper()
	args := parseContainerfile(agentRecipe).args
	hfDir := unpackedAt(agentRecipe, args["HF_CHROME_VERSION"])
	if args["HF_CHROME_VERSION"] == "" || hfDir == "" {
		t.Fatalf("the agent image unpacks no chrome-headless-shell at its HF_CHROME_VERSION %q", args["HF_CHROME_VERSION"])
	}
	binary = filepath.Join(hfDir, "chrome-headless-shell-linux64", "chrome-headless-shell")
	env := envAssignments(agentRecipe, args)
	for _, name := range slices.Sorted(maps.Keys(env)) {
		value := env[name]
		if value == "/" || filepath.Dir(value) == "/" {
			continue
		}
		if value == binary || strings.HasPrefix(hfDir+"/", value+"/") {
			return name, value, binary
		}
	}
	t.Fatalf("no ENV of the agent image names the HyperFrames chrome-headless-shell %s (unpacked at %s)", binary, hfDir)
	return "", "", ""
}

func bakedBrowsers(t *testing.T, agentRecipe, recipe string) videoBrowsers {
	t.Helper()
	image := parseContainerfile(recipe)
	env := envAssignments(recipe, image.args)
	b := videoBrowsers{pwRoot: env["PLAYWRIGHT_BROWSERS_PATH"], env: env}
	b.hfVar, b.hfValue, b.hfBinary = hyperFramesBrowser(t, agentRecipe)
	pwDir := unpackedAt(recipe, image.args["PW_CHROME_VERSION"])
	if want := filepath.Join(b.pwRoot, "chromium_headless_shell-"+image.args["PW_CHROME_REVISION"]); b.pwRoot == "" || pwDir != want {
		t.Fatalf("Playwright's chrome-headless-shell is unpacked at %q, want %q under PLAYWRIGHT_BROWSERS_PATH %q",
			pwDir, want, b.pwRoot)
	}
	return b
}

// Both browsers a video check runs are baked into the image at fixed paths its ENV names, so no check downloads one
// into HOME (on the check's /scratch): the HyperFrames chrome-headless-shell, the agent image's at the version its
// HF_CHROME_VERSION pins, is unpacked at a path holding that version, outside HOME, /scratch and /opt/video-home (the
// tree with-video-home links into HOME), and an ENV variable names it; Playwright's is unpacked as chromium_headless_shell-<revision>
// under PLAYWRIGHT_BROWSERS_PATH, also outside HOME and /scratch, with PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1, so a
// revision the image lacks fails at first use instead of downloading.
func TestVideoImageBakesItsBrowsersAtFixedPaths(t *testing.T) {
	_, recipe := videoImage(t)
	agent := agentContainerfile(t)
	b := bakedBrowsers(t, agent, recipe)
	version := parseContainerfile(agent).args["HF_CHROME_VERSION"]
	if !strings.Contains(b.hfBinary, version) {
		t.Errorf("the HyperFrames browser %s is at a path that does not hold its pinned version %s", b.hfBinary, version)
	}
	home := b.env["HOME"]
	if home == "" {
		t.Fatal("the video image sets no HOME")
	}
	for what, path := range map[string]string{"the HyperFrames browser": b.hfBinary, b.hfVar: b.hfValue, "PLAYWRIGHT_BROWSERS_PATH": b.pwRoot} {
		for _, outside := range []string{home, "/scratch", "/opt/video-home", "/tmp"} {
			if path == outside || strings.HasPrefix(path, outside+"/") {
				t.Errorf("%s is %s, inside %s: a check would find it per run, not baked into the image", what, path, outside)
			}
		}
	}
	if got := b.env["PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD"]; got != "1" {
		t.Errorf("PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD is %q, want 1 so Playwright never downloads a browser", got)
	}
}

// envAssignments are the NAME=value pairs of every ENV instruction of a Containerfile, continuation lines joined,
// each value with the file's ARG defaults (args) expanded, the last one winning.
func envAssignments(text string, args map[string]string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(strings.ReplaceAll(text, "\\\n", " ")) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "ENV" {
			continue
		}
		for _, f := range fields[1:] {
			if name, value, ok := strings.Cut(f, "="); ok && name != "" {
				out[name] = os.Expand(strings.Trim(value, `"'`), func(k string) string { return args[k] })
			}
		}
	}
	return out
}

// unzipTargets maps each archive a RUN step unpacks with `unzip ... <archive> -d <dir>` to dir, both with args
// expanded.
func unzipTargets(text string, args map[string]string) map[string]string {
	expand := func(s string) string {
		return os.Expand(strings.Trim(s, `"'`), func(k string) string { return args[k] })
	}
	out := map[string]string{}
	for line := range strings.Lines(strings.ReplaceAll(text, "\\\n", " ")) {
		script, ok := strings.CutPrefix(strings.TrimSpace(line), "RUN ")
		if !ok {
			continue
		}
		for step := range strings.SplitSeq(script, "&&") {
			fields := strings.Fields(step)
			if len(fields) == 0 || fields[0] != "unzip" {
				continue
			}
			archive, dir := "", ""
			for i := 1; i < len(fields); i++ {
				switch {
				case fields[i] == "-d" && i+1 < len(fields):
					dir = expand(fields[i+1])
					i++
				case !strings.HasPrefix(fields[i], "-") && archive == "":
					archive = expand(fields[i])
				}
			}
			if archive != "" && dir != "" {
				out[archive] = filepath.Clean(dir)
			}
		}
	}
	return out
}
