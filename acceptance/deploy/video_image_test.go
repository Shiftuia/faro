package deploy_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// videoKey is the manifest key video-studio's repo contract names as its [dev] toolchain.
const videoKey = "video"

// videoImage is the video toolchain's manifest row and its Containerfile's text, failing the test without either.
func videoImage(t *testing.T) (imageRow, string) {
	t.Helper()
	row, ok := manifest(t)[videoKey]
	if !ok {
		t.Fatalf("images/images.toml has no [images.%s]", videoKey)
	}
	return row, string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile")))
}

// The video toolchain is a manifest row the deployer builds as it builds the Go one: its own directory and image
// name, FROM the agent image passed as AGENT_IMAGE, every build stage based on that image or an earlier stage of
// the same file (the deployer builds with --pull=never), and a build directory holding the Containerfile and
// exactly the files it copies, so no draft note or stray file ships beside it.
func TestImageManifestBuildsTheVideoToolchain(t *testing.T) {
	row, recipe := videoImage(t)
	if row.Dir != "toolchain-video" || row.Name != "localhost/faro-toolchain-video" || !row.FromAgent {
		t.Errorf("[images.%s] %+v, want dir toolchain-video, name localhost/faro-toolchain-video, from_agent", videoKey, row)
	}
	if !buildsFromAgent(recipe) {
		t.Errorf("images/%s/Containerfile does not start FROM ${AGENT_IMAGE} after ARG AGENT_IMAGE", row.Dir)
	}
	stages := []string{}
	copied := map[string]bool{}
	for line := range strings.Lines(strings.ReplaceAll(recipe, "\\\n", " ")) {
		fields := strings.Fields(line)
		switch {
		case len(fields) >= 2 && fields[0] == "FROM":
			if fields[1] != "${AGENT_IMAGE}" && !slices.Contains(stages, fields[1]) {
				t.Errorf("a build stage starts FROM %s, neither the agent image nor an earlier stage", fields[1])
			}
			if len(fields) == 4 && strings.EqualFold(fields[2], "AS") {
				stages = append(stages, fields[3])
			}
		case len(fields) >= 3 && fields[0] == "COPY" && !slices.ContainsFunc(fields, isCopyFromStage):
			sources := slices.DeleteFunc(slices.Clone(fields[1:len(fields)-1]), func(f string) bool { return strings.HasPrefix(f, "--") })
			for _, source := range sources {
				copied[filepath.Clean(source)] = true
			}
		}
	}
	dir := filepath.Join(shipped.Root(t), "images", row.Dir)
	entries, err := os.ReadDir(dir)
	must(t, err)
	present := map[string]bool{}
	for _, e := range entries {
		present[e.Name()] = true
		if e.Name() != "Containerfile" && !copied[e.Name()] {
			t.Errorf("images/%s/%s is in the build directory but no COPY uses it", row.Dir, e.Name())
		}
	}
	for source := range copied {
		if !present[source] {
			t.Errorf("the Containerfile copies %s, which images/%s lacks", source, row.Dir)
		}
	}
}

func isCopyFromStage(field string) bool { return strings.HasPrefix(field, "--from=") }

// The video toolchain image pins every download as the Go one does: it downloads exactly the video rows of
// testdata/upstream.toml, each checked against its recorded sha256 or sha512 before use, nothing else (no key,
// model or installer fetched unpinned); every git fetch names a full commit and checks HEAD against it after the
// fetch. Models and venvs come from the read-only mount, never the image: the image itself sets no
// ENGINE_MODELS_DIR. The pinned Node it downloads is the one on its PATH.
func TestVideoToolchainImagePinsItsDownloads(t *testing.T) {
	row, recipe := videoImage(t)
	image := parseContainerfile(recipe)
	byURL := publishedFor(t, videoKey)
	if len(byURL) == 0 {
		t.Fatalf("testdata/upstream.toml has no %s row", videoKey)
	}
	for path, url := range image.downloads {
		a, known := byURL[url]
		if !known {
			t.Errorf("the video image downloads %q to %s, which no %s row of testdata/upstream.toml covers", url, path, videoKey)
			continue
		}
		delete(byURL, url)
		check, checked := image.checks[path]
		want := map[string]string{"sha256sum": a.SHA256, "sha512sum": a.SHA512}[check.tool]
		if !checked || want == "" || check.digest != want {
			t.Errorf("%s is not checked against its recorded digest before use: %+v, want %s", url, check, a.From)
		}
	}
	for url := range byURL {
		t.Errorf("the video image does not download %s", url)
	}
	for _, fetch := range image.gitFetches {
		if !isFullCommit(fetch.revision) {
			t.Errorf("git fetch of %s names %q, not a full commit", fetch.url, fetch.revision)
		}
		if !slices.Contains(image.verified, fetch.revision) {
			t.Errorf("git fetch of %s at %s is never checked by `test \"$(git rev-parse HEAD)\" = ...`", fetch.url, fetch.revision)
		}
	}
	for line := range strings.Lines(strings.ReplaceAll(recipe, "\\\n", " ")) {
		if fields := strings.Fields(line); len(fields) > 0 && fields[0] == "ENV" && strings.Contains(line, "ENGINE_MODELS_DIR") {
			t.Errorf("images/%s/Containerfile sets ENGINE_MODELS_DIR itself; the models mount sets it", row.Dir)
		}
	}
	node := image.args["NODE_VERSION"]
	if node == "" || !strings.Contains(recipe, "/opt/video-node/v"+node+"/bin") &&
		!strings.Contains(recipe, "/opt/video-node/v${NODE_VERSION}/bin") {
		t.Errorf("the video image's PATH does not hold its pinned Node %q at /opt/video-node/v<version>/bin", node)
	}
}

// isFullCommit reports whether s is 40 lowercase hex digits.
func isFullCommit(s string) bool {
	return len(s) == 40 && !strings.ContainsFunc(s, func(r rune) bool { return (r < '0' || r > '9') && (r < 'a' || r > 'f') })
}

// automationShellTools are the commands automation's test suite runs without a skip guard, each with the Debian
// package that ships it.
var automationShellTools = []struct{ command, pkg string }{
	{"jq", "jq"}, {"rsync", "rsync"}, {"zstd", "zstd"}, {"sqlite3", "sqlite3"}, {"mke2fs", "e2fsprogs"},
}

// The video toolchain image carries the shell tools automation's suite calls (jq, rsync, zstd, sqlite3 and mke2fs)
// from Debian's own apt, pinned by the distro as its other packages are, never a download of their own
// (TestVideoToolchainImagePinsItsDownloads covers every download); its PATH holds the sbin directory Debian's
// e2fsprogs installs mke2fs into, so a check finds mke2fs by name.
func TestVideoToolchainImageInstallsAutomationsShellTools(t *testing.T) {
	row, recipe := videoImage(t)
	image := parseContainerfile(recipe)
	// Only the final stage's packages reach the image: a builder stage's apt (whisper's) ships nothing but what it copies.
	final := recipe[strings.LastIndex(recipe, "\nFROM ")+1:]
	installed := map[string]bool{}
	for _, p := range parseContainerfile(final).aptPackages {
		name, _, _ := strings.Cut(p, "=")
		installed[name] = true
	}
	for _, tool := range automationShellTools {
		if !installed[tool.pkg] {
			t.Errorf("images/%s/Containerfile's final stage does not apt install %s (for %s)", row.Dir, tool.pkg, tool.command)
		}
	}
	path := envAssignments(recipe, image.args)["PATH"]
	if !slices.ContainsFunc(strings.Split(path, ":"), func(dir string) bool { return dir == "/usr/sbin" || dir == "/sbin" }) {
		t.Errorf("the video image's PATH %q holds neither /usr/sbin nor /sbin, where e2fsprogs installs mke2fs", path)
	}
}
