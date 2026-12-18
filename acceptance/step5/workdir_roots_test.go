package step5_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// studioClient is one client row in TOML; a workdir_roots row names it as studio.
const studioClient = `
[[clients]]
name = "studio"
token_sha256 = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
actor = {kind = "external", id = "studio"}
may = ["read", "submit"]
`

// workdirRoot is a workdir_roots row in TOML.
func workdirRoot(client, root string) string {
	return "\n[[workdir_roots]]\nclient = \"" + client + "\"\nroot = \"" + root + "\"\n"
}

// withStudio is the fixture config with the studio client and rows, and its server roots moved under base, so a
// workdir root can be placed beside, inside or around them.
func withStudio(t *testing.T, base string, rows ...string) string {
	t.Helper()
	src := replace(t, toml(t, t.TempDir()), "clients = []\n", "")
	for _, dir := range []string{"state", "run", "work", "temp"} {
		src = replace(t, src, `"/faro/`+dir+`"`, `"`+filepath.Join(base, dir)+`"`)
	}
	return src + studioClient + strings.Join(rows, "")
}

// AC-3: config's workdir_roots row gives a client a root its agent.run tasks may name a workdir under: an existing,
// canonical directory of a configured client loads; an unknown client, a relative, missing, symlinked or file root,
// and a root equal to, inside or containing one of Faro's own roots are refused naming workdir_roots. No row loads
// as none.
func TestConfigWorkdirRootsAreAClientsExistingCanonicalDirs(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	root := filepath.Join(base, "studio-projects")
	for _, dir := range []string{root, filepath.Join(base, "state"), filepath.Join(base, "run", "clients")} {
		check(t, os.MkdirAll(dir, 0o700))
	}
	file := filepath.Join(base, "projects.txt")
	writeFile(t, file, "not a folder\n")
	link := filepath.Join(base, "projects-link")
	check(t, os.Symlink(root, link))

	cfg, err := load(t, withStudio(t, base, workdirRoot("studio", root)))
	check(t, err)
	if len(cfg.WorkdirRoots) != 1 || cfg.WorkdirRoots[0] != (contract.ConfigWorkdirRootsElem{Client: "studio", Root: contract.AbsPath(root)}) {
		t.Fatalf("workdir_roots loaded as %+v, want the studio row", cfg.WorkdirRoots)
	}
	cfg, err = load(t, withStudio(t, base))
	check(t, err)
	equal(t, len(cfg.WorkdirRoots), 0)

	for name, row := range map[string]string{
		"an unknown client":           workdirRoot("ghost", root),
		"a relative root":             workdirRoot("studio", "studio-projects"),
		"a missing root":              workdirRoot("studio", filepath.Join(base, "missing")),
		"a file":                      workdirRoot("studio", file),
		"a root through a symlink":    workdirRoot("studio", link),
		"the state dir":               workdirRoot("studio", filepath.Join(base, "state")),
		"inside the run root":         workdirRoot("studio", filepath.Join(base, "run", "clients")),
		"containing Faro's own roots": workdirRoot("studio", base),
	} {
		_, err := load(t, withStudio(t, base, row))
		if err == nil || !strings.Contains(err.Error(), "workdir_roots") {
			t.Errorf("%s: load = %v, want a refusal naming workdir_roots", name, err)
		}
	}
}
