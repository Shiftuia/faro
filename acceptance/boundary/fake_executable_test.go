package boundary_test

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/Shiftuia/faro/internal/fakebin"
)

// fakebinDir is the shared helper's package, the one place test code may open an executable for writing.
const fakebinDir = "internal/fakebin"

// AC-1: a fake executable written while other goroutines of the same process fork and exec runs at once: no
// forked child holds a write descriptor to it, so its exec never fails with "text file busy" (golang/go#22315).
// A plain os.WriteFile, or a temp file renamed into place (the rename keeps the inode a child may still hold
// open for writing), fails this within a few dozen writes.
func TestFakeExecutableWrittenDuringConcurrentForksNeverFailsWithTextFileBusy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fork and exec")
	}
	dir := t.TempDir()
	stop := make(chan struct{})
	var forkers sync.WaitGroup
	for range 4 {
		forkers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = exec.Command("/bin/sh", "-c", ":").Run()
			}
		})
	}
	defer forkers.Wait()
	defer close(stop)

	for i := range 150 {
		name := "fake-" + strconv.Itoa(i)
		path := filepath.Join(dir, name)
		if err := fakebin.Write(path, []byte("#!/bin/sh\nprintf '%s' "+name+"\n"), 0o700); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		out, err := exec.Command(path).Output()
		if errors.Is(err, syscall.ETXTBSY) {
			t.Fatalf("exec of %s, written while other goroutines forked, failed: %v", name, err)
		}
		if err != nil {
			t.Fatalf("exec %s: %v", name, err)
		}
		if string(out) != name {
			t.Fatalf("%s printed %q, want %q", name, out, name)
		}
	}
}

// AC-1: the helper leaves exactly the bytes and permission bits asked for at the path, whatever the process umask,
// replaces a fake already there (a test re-plants one between turns), and leaves nothing else in its directory.
func TestFakeExecutableHasItsContentAndModeAndReplacesAnEarlierFake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	dir := t.TempDir()
	for _, perm := range []fs.FileMode{0o700, 0o755} {
		path := filepath.Join(dir, "fake")
		for _, body := range []string{"#!/bin/sh\nexit 3\n", "#!/bin/sh\nexit 0\n"} {
			if err := fakebin.Write(path, []byte(body), perm); err != nil {
				t.Fatalf("write %v: %v", perm, err)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != body {
				t.Errorf("the fake holds %q, want %q", raw, body)
			}
			info, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if !info.Mode().IsRegular() || info.Mode().Perm() != perm {
				t.Errorf("the fake is %v, want a regular file %v", info.Mode(), perm)
			}
		}
		if err := exec.Command(path).Run(); err != nil {
			t.Errorf("the replaced %v fake: %v, want the later body's exit 0", perm, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "fake" {
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Errorf("the directory holds %v, want only the fake", names)
		}
	}
}

// AC-1: every writer of a fake executable goes through the one shared helper. No test code (a _test.go file,
// anything under acceptance/, or a test-support package whose directory ends in "test") opens a file for writing
// with an execute bit in its mode but the helper itself.
func TestEveryFakeExecutableIsWrittenThroughTheSharedHelper(t *testing.T) {
	var findings []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(repoRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(repoRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if entry.IsDir() {
			name := entry.Name()
			if rel != "." && (name == "testdata" || name == "node_modules" || strings.HasPrefix(name, ".") ||
				strings.HasPrefix(name, "_") || rel == fakebinDir) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(rel) != ".go" || !isTestCode(rel) {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, site := range executableWrites(file) {
			findings = append(findings, fset.Position(site).String())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(findings)
	for _, f := range findings {
		t.Errorf("%s writes an executable itself; write it with fakebin.Write", f)
	}
}

// isTestCode reports whether the repository-relative Go file rel is test code.
func isTestCode(rel string) bool {
	if strings.HasSuffix(rel, "_test.go") || strings.HasPrefix(rel, "acceptance/") {
		return true
	}
	return strings.HasSuffix(filepath.Base(filepath.Dir(rel)), "test")
}

// executableWrites returns the calls in file to os.WriteFile or os.OpenFile whose mode is a constant with an
// execute bit, os being whatever name the file imports it as.
func executableWrites(file *ast.File) []token.Pos {
	osName := ""
	for _, imp := range file.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "os" {
			osName = "os"
			if imp.Name != nil {
				osName = imp.Name.Name
			}
		}
	}
	if osName == "" {
		return nil
	}
	var sites []token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 3 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != osName || (sel.Sel.Name != "WriteFile" && sel.Sel.Name != "OpenFile") {
			return true
		}
		if mode, ok := constantMode(call.Args[2]); ok && mode&0o111 != 0 {
			sites = append(sites, call.Pos())
		}
		return true
	})
	return sites
}

// constantMode is the value of an integer literal mode, bare or converted (fs.FileMode(0o700)).
func constantMode(expr ast.Expr) (uint64, bool) {
	if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 {
		expr = call.Args[0]
	}
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.INT {
		return 0, false
	}
	v, err := strconv.ParseUint(lit.Value, 0, 32)
	return v, err == nil
}
