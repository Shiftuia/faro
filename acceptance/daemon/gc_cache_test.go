package daemon_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/maintenance"
)

// GC of toolchain package caches: each [images.<key>] row declaring caches owns <cache_root>/<key>; GC empties one
// whose regular files exceed maintenance.toolchain_cache_max_mib, without following a link, and only while no
// stage run is starting, running or stopping.

const (
	goRow   = "localhost/faro-toolchain-go@sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	nodeRow = "localhost/faro-toolchain-node@sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
)

// cacheFixture configures cache_root under f.dir, a go row caching GOMODCACHE and GOCACHE, a node row caching
// NPM_CONFIG_CACHE and a 1 MiB bound, and returns the cache root.
func cacheFixture(t *testing.T, f *fixture) string {
	t.Helper()
	writableOnCleanup(t, f.dir)
	root := filepath.Join(f.dir, "cache")
	f.cfg["server"].(document)["cache_root"] = root
	images := f.cfg["images"].(document)
	images["go"] = document{"ref": goRow, "caches": []any{
		document{"env": "GOMODCACHE", "dir": "gomod"}, document{"env": "GOCACHE", "dir": "gobuild"},
	}}
	images["node"] = document{"ref": nodeRow, "caches": []any{document{"env": "NPM_CONFIG_CACHE", "dir": "npm"}}}
	f.cfg["maintenance"].(document)["toolchain_cache_max_mib"] = int64(1)
	f.writeConfig(t)
	return root
}

// outsideTree is a file and a read-only directory holding one file, outside every cache, for a cache to link to.
type outsideTree struct{ file, dir string }

func newOutsideTree(t *testing.T, f *fixture) outsideTree {
	t.Helper()
	o := outsideTree{file: filepath.Join(f.dir, "outside.txt"), dir: filepath.Join(f.dir, "outside-dir")}
	put(t, o.file, []byte("not Faro's\n"))
	must(t, os.Mkdir(o.dir, 0o700))
	put(t, filepath.Join(o.dir, "kept.txt"), []byte("not Faro's either\n"))
	must(t, os.Chmod(o.dir, 0o555))
	return o
}

// requireUntouched requires o's file, its directory's file and the directory's 0555 mode to be as made.
func (o outsideTree) requireUntouched(t *testing.T) {
	t.Helper()
	if got := stateOf(t, o.file); got.data != "not Faro's\n" {
		t.Errorf("the linked file changed to %+v", got)
	}
	if got := stateOf(t, filepath.Join(o.dir, "kept.txt")); got.data != "not Faro's either\n" {
		t.Errorf("the linked directory's file changed to %+v", got)
	}
	if mode := stateOf(t, o.dir).mode; mode.Perm() != 0o555 {
		t.Errorf("gc changed the mode of a linked directory outside the cache to %v", mode)
	}
}

// moduleCache writes a Go-module-cache-like tree of size bytes under dir, read-only as Go leaves it (0555
// directories, 0444 files), holding a link to outside's file and one to its directory.
func moduleCache(t *testing.T, dir string, size int, outside outsideTree) {
	t.Helper()
	download := filepath.Join(dir, "cache", "download", "example.com", "m", "@v")
	module := filepath.Join(dir, "example.com", "m@v1.0.0")
	for _, d := range []string{download, module} {
		must(t, os.MkdirAll(d, 0o700))
	}
	put(t, filepath.Join(download, "v1.0.0.zip"), []byte(strings.Repeat("z", size/2)))
	put(t, filepath.Join(module, "m.go"), []byte(strings.Repeat("m", size-size/2)))
	must(t, os.Symlink(outside.file, filepath.Join(module, "outside")))
	must(t, os.Symlink(outside.dir, filepath.Join(module, "outside-dir")))
	must(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		if d.IsDir() {
			return nil
		}
		return os.Chmod(path, 0o444)
	}))
	for _, d := range []string{download, filepath.Dir(download), module} {
		for p := d; p != dir; p = filepath.Dir(p) {
			must(t, os.Chmod(p, 0o555))
		}
	}
}

// regularFiles counts the regular files under dir, 0 when it is gone.
func regularFiles(t *testing.T, dir string) int {
	n, _ := regularFileStats(t, dir)
	return n
}

// regularFileStats counts the regular files under dir and sums their bytes, never following a link; 0 and 0 when
// dir is gone.
func regularFileStats(t *testing.T, dir string) (files int, bytes int) {
	t.Helper()
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			files, bytes = files+1, bytes+int(info.Size())
		}
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return files, bytes
}

func cachesTrimmed(gc contract.MaintenanceResultGC) int {
	if gc.CachesTrimmed == nil {
		return 0
	}
	return *gc.CachesTrimmed
}

// TestGCEmptiesAToolchainCacheOverItsBound: with no run live, `faro maintenance gc` empties the go cache, whose two
// caches (gomod and gobuild, 0.75 MiB each, read-only, linking to a file and a read-only directory outside) are
// each under the 1 MiB bound but together over it, and counts it once with its bytes; the node cache under the
// bound, a directory no row names and both link targets, the directory's mode included, stay; a second gc trims
// nothing.
func TestGCEmptiesAToolchainCacheOverItsBound(t *testing.T) {
	f := newFixture(t)
	root := cacheFixture(t, f)
	outside := newOutsideTree(t, f)
	moduleCache(t, filepath.Join(root, "go", "gomod"), 3<<18, outside)
	moduleCache(t, filepath.Join(root, "go", "gobuild"), 3<<18, outside)
	moduleCache(t, filepath.Join(root, "node"), 1<<19, outside)
	moduleCache(t, filepath.Join(root, "python"), 5<<19, outside)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	if !ok || cachesTrimmed(gc) != 1 || gc.BytesFreed < 3<<19 || removalsFailed(gc) != 0 {
		t.Errorf("gc ok=%v result %+v (caches_trimmed %d), want the go cache trimmed with its 1.5 MiB freed and nothing failed",
			ok, gc, cachesTrimmed(gc))
	}
	if n := regularFiles(t, filepath.Join(root, "go")); n != 0 {
		t.Errorf("the go cache over its bound keeps %d files", n)
	}
	for _, kept := range []string{"node", "python"} {
		if n := regularFiles(t, filepath.Join(root, kept)); n != 2 {
			t.Errorf("the %s cache keeps %d of its 2 files", kept, n)
		}
	}
	outside.requireUntouched(t)
	if ok, gc := gcOutcome(t, f); !ok || cachesTrimmed(gc) != 0 {
		t.Errorf("second gc ok=%v result %+v, want nothing trimmed", ok, gc)
	}
}

// TestGCCountsOnlyWhatItRemoved: a run left the over-bound go cache directory itself unwritable (0555), with a file
// directly in it. GC never changes the mode of a directory it keeps, so that file stays; the gc fails with the
// failure counted, counts no cache trimmed, and frees exactly the bytes of the files that are gone, never a file it
// measured and could not remove.
func TestGCCountsOnlyWhatItRemoved(t *testing.T) {
	f := newFixture(t)
	root := cacheFixture(t, f)
	dir := filepath.Join(root, "go")
	moduleCache(t, dir, 5<<19, newOutsideTree(t, f))
	stray := filepath.Join(dir, "stray.zip")
	put(t, stray, []byte(strings.Repeat("s", 1<<19)))
	must(t, os.Chmod(dir, 0o555))
	_, before := regularFileStats(t, dir)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, gc := gcOutcome(t, f)
	_, after := regularFileStats(t, dir)
	if ok || removalsFailed(gc) == 0 || cachesTrimmed(gc) != 0 || gc.BytesFreed != before-after {
		t.Errorf("gc ok=%v result %+v (caches_trimmed %d, removals_failed %d); want a failed gc, no cache trimmed and "+
			"bytes_freed %d, the bytes actually gone", ok, gc, cachesTrimmed(gc), removalsFailed(gc), before-after)
	}
	if got := stateOf(t, stray); got.data != strings.Repeat("s", 1<<19) {
		t.Errorf("the file in the unwritable cache directory is now %d bytes", len(got.data))
	}
	if mode := stateOf(t, dir).mode; mode.Perm() != 0o555 {
		t.Errorf("gc changed the mode of the cache directory it keeps to %v", mode)
	}
}

// TestMaintenanceChangesNoModeByPath: a cache is shared with runs GC may overlap, so an entry GC inspected can be a
// link by the time it acts. maintenance therefore changes a mode or an owner only through a descriptor it opened
// without following a link (a *os.File's Chmod, unix.Fchmod), never through a call that resolves a path again.
func TestMaintenanceChangesNoModeByPath(t *testing.T) {
	banned := map[string][]string{
		"os":                    {"Chmod", "Chown", "Lchown"},
		"syscall":               {"Chmod", "Chown", "Lchown", "Fchmodat", "Fchownat"},
		"golang.org/x/sys/unix": {"Chmod", "Chown", "Lchown", "Fchmodat", "Fchownat"},
	}
	dir := filepath.Join("..", "..", "maintenance")
	entries, err := os.ReadDir(dir)
	must(t, err)
	fset := token.NewFileSet()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		must(t, err)
		local := map[string][]string{} // the name a file imports a banned package as, and its banned functions
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			must(t, err)
			if names, ok := banned[path]; ok {
				name := filepath.Base(path)
				if imp.Name != nil {
					name = imp.Name.Name
				}
				local[name] = names
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && slices.Contains(local[pkg.Name], sel.Sel.Name) {
				t.Errorf("%s: %s.%s changes a mode or owner by path", fset.Position(sel.Pos()), pkg.Name, sel.Sel.Name)
			}
			return true
		})
	}
}

// TestGCLeavesCachesWhileARunIsLive: GC run in process over the daemon's database leaves an over-bound cache
// untouched while a stage run is running, and empties it once that run has ended.
func TestGCLeavesCachesWhileARunIsLive(t *testing.T) {
	f := newFixture(t)
	root := cacheFixture(t, f)
	moduleCache(t, filepath.Join(root, "go"), 5<<19, newOutsideTree(t, f))
	db, cfg := f.seedDB(t)
	task := seedTask(t, db, cfg, f.pin)
	live := &gcRun{id: "0193a1b2-0000-7000-8000-000000000b61", created: "0193a1b2-0000-7000-8000-000000000c61",
		attempt: 1, endedDaysAgo: 0}
	f.seedGCRun(t, db, task, live)
	execSQL(t, db, "UPDATE stage_runs SET state = 'running', ended_at = NULL, failure_class = NULL WHERE id = ?", live.id)

	gc := func() contract.MaintenanceResultGC {
		result, err := maintenance.New(db, cfg, time.Now, nil).Run(t.Context(), contract.CommandPayloadRunMaintenance{
			Kind: contract.MaintenanceKindGC, Trigger: contract.CommandPayloadRunMaintenanceTriggerOperator})
		must(t, err)
		if result.GC == nil {
			t.Fatal("gc returned no gc result")
		}
		return *result.GC
	}
	if got := gc(); cachesTrimmed(got) != 0 || regularFiles(t, filepath.Join(root, "go")) != 2 {
		t.Errorf("gc with a running run: result %+v, cache files %d; want the cache untouched", got,
			regularFiles(t, filepath.Join(root, "go")))
	}
	execSQL(t, db, "UPDATE stage_runs SET state = 'failed', ended_at = ?, failure_class = 'transient' WHERE id = ?",
		fixtureTime, live.id)
	if got := gc(); cachesTrimmed(got) != 1 || regularFiles(t, filepath.Join(root, "go")) != 0 {
		t.Errorf("gc once the run ended: result %+v, cache files %d; want the cache emptied", got,
			regularFiles(t, filepath.Join(root, "go")))
	}
}
