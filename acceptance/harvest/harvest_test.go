// Package harvest_test pins how an rw-main run's tree becomes a commit: real git with no user or system config
// over a fixture clone and a run's independent checkout, scanned by the host's gitleaks.
package harvest_test

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
)

// treeEntry is one ls-tree line of a commit: mode and blob bytes by path.
type treeEntry struct{ mode, data string }

func treeOf(t *testing.T, clone, commit string) map[string]treeEntry {
	t.Helper()
	out := map[string]treeEntry{}
	for _, line := range strings.Split(git(t, clone, "ls-tree", "-r", "--full-tree", commit), "\n") {
		meta, path, _ := strings.Cut(line, "\t")
		fields := strings.Fields(meta)
		out[path] = treeEntry{mode: fields[0], data: git(t, clone, "cat-file", "blob", fields[2])}
	}
	return out
}

func TestHarvestRecordsOneCommitOnACreateOnlyOutRef(t *testing.T) {
	f := newFixture(t, nil)
	writeFiles(t, f.ws, map[string]string{
		"src/main.go": "package main\n\nfunc main() {}\n",
		"src/new.go":  "package main\n\nvar added = 1\n",
		"src/link":    "->main.go",
		"bin/run.sh":  "#!/bin/sh\nexit 0\n",
		"debug.log":   "ignored\n",
	})
	must(t, os.Chmod(filepath.Join(f.ws, "bin", "run.sh"), 0o755))
	must(t, os.Remove(filepath.Join(f.ws, "src", "old.txt")))
	refsBefore := git(t, f.clone, "for-each-ref", "--format=%(refname) %(objectname)")
	indexBefore := sha256.Sum256(read(t, filepath.Join(f.ws, ".git", "index")))
	req := f.request(t)
	rec := &recorder{inner: req.Scanner, clone: f.clone, t: t}
	req.Scanner = rec

	out, err := harvest.Harvest(livewait.Context(t), req)
	must(t, err)
	if out == nil {
		t.Fatal("a changed tree recorded no output")
	}
	commit := string(out.Commit)
	if got := ref(t, f.clone, outRef); got != commit {
		t.Fatalf("%s = %q, want the commit %s", outRef, got, commit)
	}
	if out.Ref != outRef || string(out.Tree) != git(t, f.clone, "rev-parse", commit+"^{tree}") {
		t.Errorf("output ref %q tree %s, want %s and the commit's tree", out.Ref, out.Tree, outRef)
	}
	if parents := git(t, f.clone, "log", "-1", "--format=%P", commit); parents != string(f.base) {
		t.Errorf("parents %q, want the checkout commit %s alone", parents, f.base)
	}
	stamp := strconv.FormatInt(when.Unix(), 10)
	meta := strings.Split(git(t, f.clone, "log", "-1", "--format=%an%n%ae%n%cn%n%ce%n%at%n%ct%n%ai%n%ci", commit), "\n")
	want := []string{author.Name, author.Email, author.Name, author.Email, stamp, stamp, "2026-12-04 10:30:00 +0000", "2026-12-04 10:30:00 +0000"}
	if !slices.Equal(meta, want) {
		t.Errorf("author, committer and dates %q, want %q", meta, want)
	}
	if msg := git(t, f.clone, "log", "-1", "--format=%B", commit); msg != strings.TrimSpace(message) {
		t.Errorf("message %q, want %q", msg, message)
	}

	tree := treeOf(t, f.clone, commit)
	wantTree := map[string]treeEntry{
		"src/main.go": {"100644", "package main\n\nfunc main() {}"}, "src/new.go": {"100644", "package main\n\nvar added = 1"},
		"src/link": {"120000", "main.go"}, "bin/run.sh": {"100755", "#!/bin/sh\nexit 0"},
	}
	for path, entry := range wantTree {
		if tree[path] != entry {
			t.Errorf("%s recorded as %+v, want %+v", path, tree[path], entry)
		}
	}
	for _, gone := range []string{"src/old.txt", "debug.log", ownerMarker} {
		if _, ok := tree[gone]; ok {
			t.Errorf("%s is in the recorded tree", gone)
		}
	}
	if got := git(t, f.clone, "for-each-ref", "--format=%(refname) %(objectname)", "--exclude=refs/faro/out/*"); got != refsBefore {
		t.Errorf("the clone's other refs moved:\n%s\nwas\n%s", got, refsBefore)
	}
	if sha256.Sum256(read(t, filepath.Join(f.ws, ".git", "index"))) != indexBefore {
		t.Error("the harvest wrote the workspace's own index")
	}
	// The scan reads the commit itself, in Faro's clone, before anything references it.
	wantScan := scanned{repo: f.clone, base: f.base, commit: out.Commit, message: strings.TrimSpace(message)}
	if len(rec.calls) != 1 {
		t.Fatalf("scans %+v, want one", rec.calls)
	}
	got := rec.calls[0]
	got.repo, got.message = filepath.Clean(got.repo), strings.TrimSpace(got.message)
	if got != wantScan {
		t.Errorf("scan %+v, want %+v with no out ref yet", got, wantScan)
	}

	t.Run("an existing out ref is never moved", func(t *testing.T) {
		f := newFixture(t, nil)
		writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // changed\n"})
		git(t, f.clone, "update-ref", outRef, string(f.base))
		if _, err := harvest.Harvest(livewait.Context(t), f.request(t)); err == nil {
			t.Error("a harvest over an existing out ref succeeded")
		}
		if got := ref(t, f.clone, outRef); got != string(f.base) {
			t.Errorf("%s moved to %s", outRef, got)
		}
	})

	t.Run("a directory replaced by a file", func(t *testing.T) {
		f := newFixture(t, nil)
		must(t, os.RemoveAll(filepath.Join(f.ws, "src")))
		writeFiles(t, f.ws, map[string]string{"src": "now a file\n"})
		out, err := harvest.Harvest(livewait.Context(t), f.request(t))
		must(t, err)
		if out == nil {
			t.Fatal("a directory replaced by a file recorded no output")
		}
		tree := treeOf(t, f.clone, string(out.Commit))
		if tree["src"] != (treeEntry{"100644", "now a file"}) {
			t.Errorf("src recorded as %+v, want the new file", tree["src"])
		}
		for _, gone := range []string{"src/main.go", "src/old.txt"} {
			if _, ok := tree[gone]; ok {
				t.Errorf("%s is in the recorded tree", gone)
			}
		}
	})
}

func TestHarvestOfAnUnchangedTree(t *testing.T) {
	t.Run("done", func(t *testing.T) {
		f := newFixture(t, nil)
		writeFiles(t, f.ws, map[string]string{"debug.log": "ignored\n"})
		before := objects(t, f.clone)
		out, err := harvest.Harvest(livewait.Context(t), f.request(t))
		_ = refused(t, f, out, err, contract.FailureClassHarvestRefused, "no_change")
		if after := objects(t, f.clone); after != before {
			t.Errorf("an unchanged tree left %d objects in the clone, %d before", after, before)
		}
	})
	t.Run("blocked", func(t *testing.T) {
		f := newFixture(t, nil)
		req := f.request(t)
		req.RequireChange = false
		out, err := harvest.Harvest(livewait.Context(t), req)
		if err != nil || out != nil {
			t.Fatalf("blocked over an unchanged tree = %+v, %v; want no output and no error", out, err)
		}
		if got := ref(t, f.clone, outRef); got != "" {
			t.Errorf("an unchanged blocked tree left %s at %s", outRef, got)
		}
	})
}

func TestHarvestLimitsStopBeforeAnyObjectIsWritten(t *testing.T) {
	for _, tc := range []struct {
		name   string
		files  map[string]string
		limits harvest.Limits
	}{
		{"changed paths", map[string]string{"a.txt": "a\n", "b.txt": "b\n", "c.txt": "c\n"},
			harvest.Limits{MaxChangedFiles: 2, MaxChangedBytes: 8388608, MaxFileBytes: 2097152}},
		{"one file", map[string]string{"big.bin": strings.Repeat("x", 2048)},
			harvest.Limits{MaxChangedFiles: 400, MaxChangedBytes: 8388608, MaxFileBytes: 1024}},
		{"all bytes", map[string]string{"a.txt": strings.Repeat("a", 600), "b.txt": strings.Repeat("b", 600)},
			harvest.Limits{MaxChangedFiles: 400, MaxChangedBytes: 1000, MaxFileBytes: 1024}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			writeFiles(t, f.ws, tc.files)
			req := f.request(t)
			req.Limits = tc.limits
			before := objects(t, f.clone)
			out, err := harvest.Harvest(livewait.Context(t), req)
			_ = refused(t, f, out, err, contract.FailureClassHarvestRefused, "limit")
			if after := objects(t, f.clone); after != before {
				t.Errorf("the clone holds %d objects after a limit refusal, %d before", after, before)
			}
		})
	}
}

func TestHarvestRefusesGitlinks(t *testing.T) {
	nested := func(t *testing.T, dir string) {
		writeFiles(t, dir, map[string]string{"lib.go": "package lib\n"})
		git(t, dir, "init", "-q")
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "nested")
	}
	for _, tc := range []struct {
		name, path string
		extra      map[string]string
		edit       func(t *testing.T, ws string)
	}{
		{"a nested repository", "vendor/sub", nil, func(t *testing.T, ws string) {
			nested(t, filepath.Join(ws, "vendor", "sub"))
		}},
		// The checkout leaves a tracked gitlink an empty directory; filling it moves the gitlink.
		{"a tracked gitlink moved", "vendor/lib", map[string]string{"vendor/lib": "=>" + strings.Repeat("1", 40)},
			func(t *testing.T, ws string) { nested(t, filepath.Join(ws, "vendor", "lib")) }},
		{"a tracked file replaced by a nested repository", "src/old.txt", nil, func(t *testing.T, ws string) {
			must(t, os.Remove(filepath.Join(ws, "src", "old.txt")))
			nested(t, filepath.Join(ws, "src", "old.txt"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.extra)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			tc.edit(t, f.ws)
			out, err := harvest.Harvest(livewait.Context(t), f.request(t))
			r := refused(t, f, out, err, contract.FailureClassHarvestRefused, "gitlink")
			if strings.TrimSuffix(r.Path, "/") != tc.path {
				t.Errorf("refusal names %q, want %q", r.Path, tc.path)
			}
		})
	}
}

func TestHarvestRefusesAChangedProtectedPath(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		edit       func(t *testing.T, ws string)
	}{
		{"under a protected prefix", "docs/guide.md", func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"docs/guide.md": "rewritten\n"})
		}},
		{"a nested component match", "pkg/x/testdata/case.txt", func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"pkg/x/testdata/case.txt": "edited\n"})
		}},
		// Recording the rename deletes the protected guide at its old path.
		{"a renamed parent", "docs/guide.md", func(t *testing.T, ws string) {
			must(t, os.Rename(filepath.Join(ws, "docs"), filepath.Join(ws, "manual")))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			tc.edit(t, f.ws)
			out, err := harvest.Harvest(livewait.Context(t), f.request(t))
			r := refused(t, f, out, err, contract.FailureClassPermissionViolation, "protected")
			if r.Path != tc.path {
				t.Errorf("refusal names %q, want %q", r.Path, tc.path)
			}
		})
	}

	// An entry spelled with a slash is anchored at the root: a namesake deeper in the tree is ordinary work.
	t.Run("a nested namesake of an anchored entry", func(t *testing.T) {
		f := newFixture(t, map[string]string{"pkg/docs/guide.md": "nested\n"})
		writeFiles(t, f.ws, map[string]string{"pkg/docs/guide.md": "nested, edited\n"})
		out, err := harvest.Harvest(livewait.Context(t), f.request(t))
		if err != nil || out == nil {
			t.Fatalf("harvest of pkg/docs/guide.md under the entry docs/ = %+v, %v; want it recorded", out, err)
		}
	})
}

func TestHarvestNamesChangedSensitivePaths(t *testing.T) {
	f := newFixture(t, nil)
	writeFiles(t, f.ws, map[string]string{
		".github/workflows/ci.yml": "on: [push, pull_request]\n",
		"tools/.envrc":             "export FIXTURE=1\n",
		"src/main.go":              "package main // changed\n",
	})
	out, err := harvest.Harvest(livewait.Context(t), f.request(t))
	must(t, err)
	if out == nil {
		t.Fatal("a tree changing sensitive paths recorded no output")
	}
	commit := string(out.Commit)
	equalText(t, "out ref", ref(t, f.clone, outRef), commit)
	want := strings.TrimSpace(message + "Faro-Sensitive: .github/workflows/ci.yml\nFaro-Sensitive: tools/.envrc\n")
	equalText(t, "message", git(t, f.clone, "log", "-1", "--format=%B", commit), want)
	tree := treeOf(t, f.clone, commit)
	for path, data := range map[string]string{
		".github/workflows/ci.yml": "on: [push, pull_request]", "tools/.envrc": "export FIXTURE=1", "src/main.go": "package main // changed",
	} {
		equalText(t, path, tree[path].data, data)
	}
}

// privateKey is a key-shaped fake in gitleaks' own fixture style: a PEM block with a 64-character body line, no
// real key.
func privateKey() (string, string) {
	body := strings.Repeat("MIIEpAIBAAKCAQEA1c7fakeFAKEfake0123456789abcdefABCDEF", 2)[:64]
	return "-----BEGIN RSA PRIVATE KEY-----\n" + body + "\n" + body + "\n-----END RSA PRIVATE KEY-----", body
}

func TestHarvestRefusesASecretInContentOrMessage(t *testing.T) {
	block, body := privateKey()
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, f fixture, req *harvest.Request)
	}{
		{"content", func(t *testing.T, f fixture, _ *harvest.Request) {
			writeFiles(t, f.ws, map[string]string{"notes/key.pem": block + "\n"})
		}},
		// gitleaks git reads patches only: the message needs its own scan.
		{"message", func(_ *testing.T, _ fixture, req *harvest.Request) {
			req.Message = "Fixture change\n\n" + block + "\n\nFaro-Run: " + string(run) + "\n"
		}},
		{"the adapter's leak code", func(t *testing.T, _ fixture, req *harvest.Request) {
			req.Scanner = gitleaks.New(fakeGitleaks(t, "FOUND"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			req := f.request(t)
			tc.edit(t, f, &req)
			out, err := harvest.Harvest(livewait.Context(t), req)
			r := refused(t, f, out, err, contract.FailureClassSecretInOutput, "secret")
			if strings.Contains(err.Error(), body) || strings.Contains(r.Path, body) {
				t.Error("the refusal repeats the key")
			}
		})
	}
}

func TestHarvestFailsLoudlyWithoutAWorkingScanner(t *testing.T) {
	for _, tc := range []struct {
		name    string
		scanner harvest.SecretScanner
		// scratch, when set, replaces the request's scratch path.
		scratch func(f fixture) string
	}{
		{"no scanner", nil, nil},
		{"missing executable", gitleaks.New(filepath.Join(t.TempDir(), "absent", "gitleaks")), nil},
		{"unexpected exit", gitleaks.New(fakeGitleaks(t, "3")), nil},
		// Faro names its own leak code, so gitleaks' default one means something else answered.
		{"gitleaks' default leak code", gitleaks.New(fakeGitleaks(t, "1")), nil},
		{"a failing port", failing{}, nil},
		// Faro never creates a missing run directory: the scratch path's parent must already be there.
		{"scratch outside an existing run directory", nil, func(f fixture) string {
			return filepath.Join(f.run, "absent", "harvest")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			req := f.request(t)
			if tc.scratch != nil {
				req.Scratch = tc.scratch(f)
			} else {
				req.Scanner = tc.scanner
			}
			out, err := harvest.Harvest(livewait.Context(t), req)
			var r *harvest.Refusal
			if err == nil || out != nil || errors.As(err, &r) {
				t.Fatalf("harvest = %+v, %v; want an error that is no refusal", out, err)
			}
			if got := ref(t, f.clone, outRef); got != "" {
				t.Errorf("a failed scan left %s at %s", outRef, got)
			}
			if tc.scratch != nil {
				if _, err := os.Lstat(filepath.Dir(req.Scratch)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("the harvest made the missing run directory %s (%v)", filepath.Dir(req.Scratch), err)
				}
			}
		})
	}
}

func TestHarvestRunsNothingTheWorkspaceGitConfigNames(t *testing.T) {
	f := newFixture(t, map[string]string{".gitattributes": "* filter=marker\n"})
	markers := t.TempDir()
	script := func(name string) string {
		path := filepath.Join(markers, name+".sh")
		must(t, os.WriteFile(path, []byte("#!/bin/sh\ntouch "+filepath.Join(markers, name)+"\ncat\n"), 0o755))
		return path
	}
	config, err := os.OpenFile(filepath.Join(f.ws, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	must(t, err)
	_, err = config.WriteString("[core]\n\tfsmonitor = " + script("fsmonitor") + "\n\tuntrackedCache = true\n" +
		"[filter \"marker\"]\n\tclean = " + script("clean") + "\n\tsmudge = " + script("smudge") + "\n\trequired = true\n")
	must(t, err)
	must(t, config.Close())
	writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // changed\n", "src/new.go": "package main\n"})

	out, err := harvest.Harvest(livewait.Context(t), f.request(t))
	must(t, err)
	if out == nil {
		t.Fatal("the change was not recorded")
	}
	if got := treeOf(t, f.clone, string(out.Commit))["src/main.go"].data; got != "package main // changed" {
		t.Errorf("src/main.go recorded as %q, want the work tree's bytes", got)
	}
	entries, err := os.ReadDir(markers)
	must(t, err)
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sh") {
			t.Errorf("marker %s exists: the harvest ran a command the workspace's git config names", e.Name())
		}
	}
}

func equalText(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s = %q, want %q", what, got, want)
	}
}
