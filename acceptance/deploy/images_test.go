package deploy_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/worker/prepare"
)

// imageRow is one [images.<key>] of images/images.toml: the build directory under images/, the image name the
// deployer tags, the key of the row it builds FROM (none: the Containerfile's own digest-pinned base) and, for a
// toolchain, the key of the row its check image builds the same directory FROM.
type imageRow struct {
	Dir       string `toml:"dir"`
	Name      string `toml:"name"`
	From      string `toml:"from"`
	CheckFrom string `toml:"check_from"`
}

func manifest(t *testing.T) map[string]imageRow {
	t.Helper()
	var doc struct {
		Images map[string]imageRow `toml:"images"`
	}
	meta, err := toml.Decode(string(shipped.Read(t, "images/images.toml")), &doc)
	must(t, err)
	if extra := meta.Undecoded(); len(extra) > 0 {
		t.Fatalf("images/images.toml holds unknown keys %v", extra)
	}
	return doc.Images
}

// Every image key a shipped declaration can resolve, the ones its stages name and the toolchain faro's own repo
// contract names, has a manifest row the deployer can build: a directory with a Containerfile and a name of its own.
func TestImageManifestCoversEveryShippedImageKey(t *testing.T) {
	rows := manifest(t)
	keys := []string{faroToolchain(t)}
	for name, raw := range shipped.AllWorkTypes(t) {
		if strings.HasPrefix(name, "schemas/") {
			continue
		}
		var d contract.WorkType
		must(t, json.Unmarshal(raw, &d))
		for _, s := range d.Stages {
			if s.Agent != nil {
				keys = append(keys, string(s.Agent.Image))
			}
			if s.Check != nil {
				keys = append(keys, string(s.Check.Image))
			}
		}
	}
	keys = slices.DeleteFunc(keys, func(k string) bool { return k == string(graph.ReservedToolchainImageKey) })
	if len(keys) == 0 {
		t.Fatal("shipped declarations and faro's repo contract resolve no image key")
	}
	names := map[string]string{}
	for _, key := range keys {
		row, ok := rows[key]
		if !ok {
			t.Errorf("images/images.toml has no [images.%s]", key)
			continue
		}
		if row.Name == "" || names[row.Name] != "" && names[row.Name] != key {
			t.Errorf("[images.%s] name %q is empty or shared", key, row.Name)
		}
		names[row.Name] = key
		if recipeOf(t, key) == "" {
			t.Errorf("images/%s/Containerfile is empty", row.Dir)
		}
	}
}

// Every manifest row builds on one rule: the root row alone starts FROM a base of its own, pinned by digest; every
// other row names in from the row it builds FROM, whose digest the deployer passes as BASE_IMAGE, and starts there.
// check_from names a row too, and no chain of rows comes back to itself.
func TestEveryImageBuildsFromTheRowItNames(t *testing.T) {
	rows := manifest(t)
	var roots []string
	for key, row := range rows {
		if row.From == "" {
			roots = append(roots, key)
			if row.CheckFrom != "" {
				t.Errorf("[images.%s] names check_from %q but no from", key, row.CheckFrom)
			}
			continue
		}
		if !buildsFromBase(recipeOf(t, key)) {
			t.Errorf("images/%s/Containerfile does not start FROM ${BASE_IMAGE} after ARG BASE_IMAGE", row.Dir)
		}
		baseChain(t, rows, row.From)
		if row.CheckFrom != "" {
			baseChain(t, rows, row.CheckFrom)
		}
	}
	if len(roots) != 1 {
		t.Fatalf("rows %q name no from, want one root", roots)
	}
	for line := range strings.Lines(recipeOf(t, roots[0])) {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "FROM" && !strings.Contains(fields[1], "@sha256:") {
			t.Errorf("[images.%s] starts FROM %s, which no digest pins", roots[0], fields[1])
		}
	}
}

// baseChain is key and every row below it down to the root, failing the test on a missing row or a cycle.
func baseChain(t *testing.T, rows map[string]imageRow, key string) []string {
	t.Helper()
	var chain []string
	for key != "" {
		row, ok := rows[key]
		if !ok || slices.Contains(chain, key) {
			t.Fatalf("image chain %q goes on to %q, which is no row or already in it", chain, key)
		}
		chain = append(chain, key)
		key = row.From
	}
	return chain
}

// recipeOf is the Containerfile text of a manifest row, failing the test without the row.
func recipeOf(t *testing.T, key string) string {
	t.Helper()
	row, ok := manifest(t)[key]
	if !ok {
		t.Fatalf("images/images.toml has no [images.%s]", key)
	}
	return string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile")))
}

// buildsFromBase reports whether the first FROM of a Containerfile is the BASE_IMAGE build argument declared before it.
func buildsFromBase(containerfile string) bool {
	declared := false
	for line := range strings.Lines(containerfile) {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 2 && fields[0] == "ARG" && fields[1] == "BASE_IMAGE":
			declared = true
		case len(fields) >= 2 && fields[0] == "FROM":
			return declared && fields[1] == "${BASE_IMAGE}"
		}
	}
	return false
}

// faroToolchain is the [dev] toolchain key of faro's own repo contract, read as Prepare reads it.
func faroToolchain(t *testing.T) string {
	t.Helper()
	dev := faroDev(t)
	return string(dev.Toolchain)
}

// faroDev is faro's own repo contract's [dev], read from a commit of a repo holding the shipped
// faro-contract.toml, as Prepare reads a repo's contract.
func faroDev(t *testing.T) contract.DevSettings {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q", "--object-format=sha1")
	put(t, filepath.Join(repo, "faro-contract.toml"), string(shipped.Read(t, "faro-contract.toml")))
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "contract")
	commit := git(t, repo, "rev-parse", "HEAD")
	declared, err := prepare.ReadRepoContract(t.Context(), 10*time.Second,
		contract.JobReposElem{RepoID: "faro", ClonePath: contract.AbsPath(repo), MainBranch: "main"}, contract.GitSHA(commit))
	if err != nil || declared == nil || declared.Dev == nil {
		t.Fatalf("faro-contract.toml: %+v, %v; want a repo contract with [dev]", declared, err)
	}
	return *declared.Dev
}

// Faro develops itself on its Go toolchain: its repo contract runs `make check` there, protects exactly the oracle
// machinery an implementing run must not change (tools and contracts; since dev.repo v9 the implementer may change
// the tests, acceptance and testdata), and gives /scratch 4096 MiB.
func TestFaroDevelopsItselfOnTheGoToolchain(t *testing.T) {
	dev := faroDev(t)
	if dev.Toolchain != "go" || !slices.Equal(dev.Check.Argv, []string{"make", "check"}) || dev.ScratchMiB != 4096 {
		t.Errorf("[dev] toolchain %q, check %q, scratch %d MiB; want go, make check, 4096", dev.Toolchain, dev.Check.Argv, dev.ScratchMiB)
	}
	if want := []contract.RelPath{"tools", "contracts"}; !slices.Equal(dev.ProtectedPaths, want) {
		t.Errorf("protected paths %q, want %q", dev.ProtectedPaths, want)
	}
}

// upstreamArtifact is one download of an image as its publisher states it (testdata/upstream.toml): the Go
// toolchain image's unless Image names another manifest key.
type upstreamArtifact struct {
	Image  string `toml:"image"`
	URL    string `toml:"url"`
	SHA256 string `toml:"sha256"`
	SHA512 string `toml:"sha512"`
	From   string `toml:"from"`
}

// The Go toolchain image downloads exactly the artifacts faro's own gate needs, Go at go.mod's version, sqlc and
// go-arch-lint at the versions scripts/check.sh requires, golangci-lint, gitleaks, a Node openspec runs on and the
// openspec package doccheck requires, and checks each against the digest its publisher states before using it;
// apt adds dbus-daemon for the private bus the cmd/faro tests start.
func TestToolchainImagePinsTheGatesTools(t *testing.T) {
	row, ok := manifest(t)[faroToolchain(t)]
	if !ok {
		t.Fatal("no manifest row for faro's toolchain")
	}
	image := parseContainerfile(string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile"))))
	gate := assignments(string(shipped.Read(t, "scripts/check.sh")), "")
	for _, c := range []struct{ arg, want string }{
		{"GO_VERSION", goModVersion(t)},
		{"SQLC_VERSION", strings.TrimPrefix(gate["sqlc_version"], "v")},
		{"GO_ARCH_LINT_VERSION", strings.TrimPrefix(gate["go_arch_lint_version"], "v")},
	} {
		if got := image.args[c.arg]; got != c.want {
			t.Errorf("ARG %s = %q, want %q", c.arg, got, c.want)
		}
	}
	byURL := publishedFor(t, "")
	for path, url := range image.downloads {
		a, known := byURL[url]
		if !known {
			t.Errorf("the image downloads %s to %s, which no publisher digest in testdata/upstream.toml covers", url, path)
			continue
		}
		delete(byURL, url)
		check, checked := image.checks[path]
		want := map[string]string{"sha256sum": a.SHA256, "sha512sum": a.SHA512}[check.tool]
		if !checked || want == "" || check.digest != want {
			t.Errorf("%s is not checked against its publisher's digest before use: %+v, want %s", url, check, a.From)
		}
	}
	for url := range byURL {
		t.Errorf("the image does not download %s", url)
	}
	if !slices.Contains(image.aptPackages, "dbus-daemon") && !slices.Contains(image.aptPackages, "dbus") {
		t.Errorf("apt installs %q, without dbus-daemon", image.aptPackages)
	}
}

// publishedFor is the publisher rows of testdata/upstream.toml for one image, by URL; "" is the Go toolchain's.
func publishedFor(t *testing.T, image string) map[string]upstreamArtifact {
	t.Helper()
	var published struct {
		Artifact []upstreamArtifact `toml:"artifact"`
	}
	_, err := toml.DecodeFile("testdata/upstream.toml", &published)
	must(t, err)
	byURL := map[string]upstreamArtifact{}
	for _, a := range published.Artifact {
		if a.Image == image {
			byURL[a.URL] = a
		}
	}
	return byURL
}

// pinnedDownloads checks every download of image key against its testdata/upstream.toml rows (sha256sum or
// sha512sum), each row downloaded, and returns the parsed recipe and raw Containerfile.
func pinnedDownloads(t *testing.T, key string) (containerfile, string) {
	t.Helper()
	recipe := recipeOf(t, key)
	image := parseContainerfile(recipe)
	byURL := publishedFor(t, key)
	if len(byURL) == 0 {
		t.Fatalf("testdata/upstream.toml has no %s row", key)
	}
	for path, url := range image.downloads {
		a, known := byURL[url]
		if !known {
			t.Errorf("the %s image downloads %s to %s, which no publisher digest in testdata/upstream.toml covers", key, url, path)
			continue
		}
		delete(byURL, url)
		check, checked := image.checks[path]
		want := map[string]string{"sha256sum": a.SHA256, "sha512sum": a.SHA512}[check.tool]
		if !checked || want == "" || check.digest != want {
			t.Errorf("%s is not checked against its publisher's digest before use: %+v, want %s", url, check, a.From)
		}
	}
	for url := range byURL {
		t.Errorf("the %s image does not download %s", key, url)
	}
	return image, recipe
}

func exactSemver(t *testing.T, arg, version string) {
	t.Helper()
	if parts := strings.Split(version, "."); len(parts) != 3 || slices.ContainsFunc(parts, func(p string) bool {
		return p == "" || strings.ContainsFunc(p, func(r rune) bool { return r < '0' || r > '9' })
	}) {
		t.Fatalf("ARG %s = %q, want an exact x.y.z version", arg, version)
	}
}

func installsBinary(recipe, name string) bool {
	for _, field := range strings.Fields(strings.ReplaceAll(recipe, "\\\n", " ")) {
		if field == "/usr/local/bin/"+name || field == "/usr/bin/"+name {
			return true
		}
	}
	return false
}

// The agent image carries agy, Google's Antigravity CLI, beside Claude Code and Codex, pinned by digest as its
// publisher's release manifest states it: the image downloads every agent row of testdata/upstream.toml, including
// agy at the version its AGY_VERSION argument names checked against its sha512, and installs the binary as agy on
// the image's PATH.
func TestAgentImagePinsAgyByDigest(t *testing.T) {
	image, recipe := pinnedDownloads(t, "agent")
	version := image.args["AGY_VERSION"]
	exactSemver(t, "AGY_VERSION", version)
	found := false
	for _, url := range image.downloads {
		if strings.Contains(url, "/"+version+"-") {
			found = true
		}
	}
	if !found {
		t.Errorf("the agent image does not download agy %s", version)
	}
	if !installsBinary(recipe, "agy") {
		t.Error("the agent image installs no agy into /usr/local/bin or /usr/bin")
	}
}

// The agent image carries OpenCode, pinned by version and publisher digest as testdata/upstream.toml's
// agent row states it, checked against its sha256 before use, and installed as opencode on the image's PATH.
func TestAgentImagePinsOpencodeByDigest(t *testing.T) {
	image, recipe := pinnedDownloads(t, "agent")
	version := image.args["OPENCODE_VERSION"]
	exactSemver(t, "OPENCODE_VERSION", version)
	found := false
	for _, url := range image.downloads {
		if strings.Contains(url, "/"+version+"/") || strings.Contains(url, "/v"+version+"/") {
			found = true
		}
	}
	if !found {
		t.Errorf("the agent image does not download opencode %s", version)
	}
	if !installsBinary(recipe, "opencode") {
		t.Error("the agent image installs no opencode into /usr/local/bin or /usr/bin")
	}
}

// The Go toolchain image carries a headless browser for scripts/ui-shots.sh, so an agent sees the UI it builds:
// Debian's own chromium and the DejaVu fonts text renders in, from apt and so pinned by the distro, never a
// download of their own (TestToolchainImagePinsTheGatesTools covers every download).
func TestToolchainImageInstallsAHeadlessBrowser(t *testing.T) {
	row, ok := manifest(t)[faroToolchain(t)]
	if !ok {
		t.Fatal("no manifest row for faro's toolchain")
	}
	image := parseContainerfile(string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile"))))
	if !slices.Contains(image.aptPackages, "chromium") {
		t.Errorf("apt installs %q, without chromium", image.aptPackages)
	}
	if !slices.ContainsFunc(image.aptPackages, func(p string) bool { return strings.HasPrefix(p, "fonts-dejavu") }) {
		t.Errorf("apt installs %q, without the DejaVu fonts", image.aptPackages)
	}
}

// goModVersion is the Go version go.mod requires.
func goModVersion(t *testing.T) string {
	t.Helper()
	for line := range strings.Lines(string(shipped.Read(t, "go.mod"))) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "go "); ok {
			return v
		}
	}
	t.Fatal("go.mod names no go version")
	return ""
}

// containerfile is what a Containerfile's RUN steps fetch and verify: its ARG defaults, each `curl ... -o <path>
// <url>` download (the URL may be an argument), each `echo "<digest>  <path>" | sha256sum -c -` (or sha512sum)
// check, each `git fetch ... <https url> <commit>` with every commit a `test "$(git rev-parse HEAD)" = "<commit>"`
// step verifies, and the apt packages.
type containerfile struct {
	args        map[string]string
	downloads   map[string]string
	checks      map[string]digestCheck
	gitFetches  []gitFetch
	verified    []string
	aptPackages []string
}

// gitFetch is one `git fetch` of a RUN step: the repository URL and the revision it names.
type gitFetch struct{ url, revision string }

type digestCheck struct{ tool, digest string }

func parseContainerfile(text string) containerfile {
	c := containerfile{args: assignments(text, "ARG "), downloads: map[string]string{}, checks: map[string]digestCheck{}}
	expand := func(s string) string {
		return os.Expand(strings.Trim(s, `"'`), func(k string) string { return c.args[k] })
	}
	for line := range strings.Lines(strings.ReplaceAll(text, "\\\n", " ")) {
		script, ok := strings.CutPrefix(strings.TrimSpace(line), "RUN ")
		if !ok {
			continue
		}
		for step := range strings.SplitSeq(script, "&&") {
			fields := strings.Fields(step)
			switch {
			case len(fields) > 0 && fields[0] == "curl":
				out, url := "", ""
				for i, f := range fields {
					if f == "-o" && i+1 < len(fields) {
						out = fields[i+1]
					}
					if strings.HasPrefix(expand(f), "https://") {
						url = f
					}
				}
				c.downloads[expand(out)] = expand(url)
			case len(fields) > 2 && fields[0] == "git" && fields[1] == "fetch":
				for i, f := range fields {
					if strings.HasPrefix(expand(f), "https://") && i+1 < len(fields) {
						c.gitFetches = append(c.gitFetches, gitFetch{url: expand(f), revision: expand(fields[i+1])})
					}
				}
			case len(fields) == 6 && fields[0] == "test" && strings.Join(fields[1:4], " ") == `"$(git rev-parse HEAD)"` &&
				fields[4] == "=":
				c.verified = append(c.verified, expand(fields[5]))
			case len(fields) > 0 && fields[0] == "echo":
				line, tool, piped := strings.Cut(strings.TrimPrefix(strings.TrimSpace(step), "echo"), "|")
				words, sum := strings.Fields(line), strings.Fields(tool)
				if piped && len(words) == 2 && len(sum) > 0 && (sum[0] == "sha256sum" || sum[0] == "sha512sum") {
					c.checks[expand(words[1])] = digestCheck{tool: sum[0], digest: expand(words[0])}
				}
			case len(fields) > 2 && fields[0] == "apt-get" && fields[1] == "install":
				for _, f := range fields[2:] {
					if !strings.HasPrefix(f, "-") {
						c.aptPackages = append(c.aptPackages, f)
					}
				}
			}
		}
	}
	return c
}

// assignments are the NAME=value lines of a file, each after prefix, last one winning.
func assignments(text, prefix string) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(text) {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix)
		if !ok {
			continue
		}
		if name, value, ok := strings.Cut(rest, "="); ok && name != "" && !strings.ContainsAny(name, " \t$") {
			out[name] = strings.Trim(value, `"'`)
		}
	}
	return out
}

// The manifest's paths stay inside images/.
func TestImageManifestDirectoriesStayUnderImages(t *testing.T) {
	for key, row := range manifest(t) {
		if !filepath.IsLocal(row.Dir) {
			t.Errorf("[images.%s] dir %q leaves images/", key, row.Dir)
			continue
		}
		if _, err := os.Stat(filepath.Join(shipped.Root(t), "images", row.Dir, "Containerfile")); err != nil {
			t.Errorf("[images.%s]: %v", key, err)
		}
	}
}
