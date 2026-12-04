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
	"syscall"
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
	before := objects(t, f.clone)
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
	if msg := git(t, f.clone, "log", "-1", "--format=%B", commit); msg != strings.TrimSpace(req.Message) {
		t.Errorf("message %q, want %q", msg, req.Message)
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
	scannedEverything(t, rec, before, req.Message)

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

// scannedEverything requires one scan, before any object was written, of each added or changed file's bytes and
// link target, every changed path and the message.
func scannedEverything(t *testing.T, rec *recorder, before int, message string) {
	t.Helper()
	if len(rec.objectsAtScans) == 0 || slices.Max(rec.objectsAtScans) != before {
		t.Errorf("object counts at the scans %v, want every scan before any write (%d)", rec.objectsAtScans, before)
	}
	seen := map[harvest.ItemKind]map[string]string{}
	for _, item := range rec.items {
		if seen[item.Kind] == nil {
			seen[item.Kind] = map[string]string{}
		}
		seen[item.Kind][item.Path] += string(item.Data)
	}
	for path, data := range map[string]string{
		"src/main.go": "package main\n\nfunc main() {}\n", "src/new.go": "package main\n\nvar added = 1\n", "bin/run.sh": "#!/bin/sh\nexit 0\n",
	} {
		if seen[harvest.ItemContent][path] != data {
			t.Errorf("content scanned for %s = %q, want %q", path, seen[harvest.ItemContent][path], data)
		}
	}
	if seen[harvest.ItemLinkTarget]["src/link"] != "main.go" {
		t.Errorf("link targets scanned %q, want src/link's main.go", seen[harvest.ItemLinkTarget])
	}
	paths := strings.Split(seen[harvest.ItemPath][""], "\n")
	for _, path := range []string{"src/main.go", "src/new.go", "src/link", "bin/run.sh"} {
		if !slices.Contains(paths, path) {
			t.Errorf("changed paths scanned %q lack %s", paths, path)
		}
	}
	for _, never := range []string{"debug.log", ownerMarker} {
		if slices.Contains(paths, never) {
			t.Errorf("%s's path was scanned as a change", never)
		}
	}
	if seen[harvest.ItemMessage][""] != message {
		t.Errorf("message scanned %q, want %q", seen[harvest.ItemMessage][""], message)
	}
}

func TestHarvestOfAnUnchangedTree(t *testing.T) {
	t.Run("done", func(t *testing.T) {
		f := newFixture(t, nil)
		writeFiles(t, f.ws, map[string]string{"debug.log": "ignored\n"})
		before := objects(t, f.clone)
		_, err := harvest.Harvest(livewait.Context(t), f.request(t))
		_ = refusedWithNothingWritten(t, f, before, err, contract.FailureClassHarvestRefused, "no_change")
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

func TestHarvestRefusesAChangedProtectedPath(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		extra      map[string]string
		edit       func(t *testing.T, ws string)
	}{
		{"under a protected prefix", "docs/guide.md", nil, func(t *testing.T, ws string) {
			must(t, os.WriteFile(filepath.Join(ws, "docs", "guide.md"), []byte("rewritten\n"), 0o644))
		}},
		{"a new floor path", ".github/workflows/deploy.yml", nil, func(t *testing.T, ws string) {
			must(t, os.WriteFile(filepath.Join(ws, ".github", "workflows", "deploy.yml"), []byte("on: push\n"), 0o644))
		}},
		{"a nested component match", "pkg/x/testdata/case.txt", nil, func(t *testing.T, ws string) {
			must(t, os.WriteFile(filepath.Join(ws, "pkg", "x", "testdata", "case.txt"), []byte("edited\n"), 0o644))
		}},
		{"a renamed parent", "docs/guide.md", nil, func(t *testing.T, ws string) {
			must(t, os.Rename(filepath.Join(ws, "docs"), filepath.Join(ws, "manual")))
		}},
		// Through the link git still reads pkg/x/testdata/case.txt unchanged, yet recording the tree drops it.
		{"a parent replaced by a link", "pkg/x/testdata/case.txt", map[string]string{"pkg/y/testdata/case.txt": "case\n"},
			func(t *testing.T, ws string) {
				must(t, os.RemoveAll(filepath.Join(ws, "pkg", "x")))
				must(t, os.Symlink("y", filepath.Join(ws, "pkg", "x")))
			}},
		// The agent also ignores the link: git's listing of untracked paths then never names pkg/x, yet staging the
		// tree still drops every path the index tracked below it.
		{"a parent replaced by an ignored link", "pkg/x/testdata/case.txt", map[string]string{"pkg/y/testdata/case.txt": "case\n"},
			func(t *testing.T, ws string) {
				must(t, os.RemoveAll(filepath.Join(ws, "pkg", "x")))
				must(t, os.Symlink("y", filepath.Join(ws, "pkg", "x")))
				writeFiles(t, ws, map[string]string{".gitignore": "*.log\npkg/x\n"})
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.extra)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			tc.edit(t, f.ws)
			before := objects(t, f.clone)
			_, err := harvest.Harvest(livewait.Context(t), f.request(t))
			r := refusedWithNothingWritten(t, f, before, err, contract.FailureClassPermissionViolation, "protected")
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

func TestHarvestRefusesNestedRepositoriesGitDirsEscapingLinksAndSpecialFiles(t *testing.T) {
	nested := func(t *testing.T, dir string) {
		writeFiles(t, dir, map[string]string{"lib.go": "package lib\n"})
		git(t, dir, "init", "-q")
		git(t, dir, "add", "-A")
		git(t, dir, "commit", "-qm", "nested")
	}
	for _, tc := range []struct {
		name, reason, path string
		extra              map[string]string
		edit               func(t *testing.T, ws string)
	}{
		{"nested repository", "gitlink", "vendor/sub", nil, func(t *testing.T, ws string) {
			nested(t, filepath.Join(ws, "vendor", "sub"))
		}},
		// The checkout leaves a tracked gitlink an empty directory; filling it moves the gitlink.
		{"a tracked gitlink moved", "gitlink", "vendor/lib", map[string]string{"vendor/lib": "=>" + strings.Repeat("1", 40)},
			func(t *testing.T, ws string) { nested(t, filepath.Join(ws, "vendor", "lib")) }},
		// A tracked regular file replaced by a checkout of its own: staging would record a gitlink there.
		{"a tracked file replaced by a nested repository", "gitlink", "src/old.txt", nil, func(t *testing.T, ws string) {
			must(t, os.Remove(filepath.Join(ws, "src", "old.txt")))
			nested(t, filepath.Join(ws, "src", "old.txt"))
		}},
		{"a tracked file replaced by an ignored nested repository", "gitlink", "src/old.txt", nil, func(t *testing.T, ws string) {
			must(t, os.Remove(filepath.Join(ws, "src", "old.txt")))
			nested(t, filepath.Join(ws, "src", "old.txt"))
			writeFiles(t, ws, map[string]string{".gitignore": "*.log\nold.txt\n"})
		}},
		{"git dir below the root", "git_dir", "sub/.GIT/config", nil, func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"sub/.GIT/config": "[core]\n\tfsmonitor = /bin/true\n"})
		}},
		{"absolute link", "link", "etc", nil, func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"etc": "->/etc/hostname"})
		}},
		{"link out of the tree", "link", "src/up", nil, func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"src/up": "->../../outside"})
		}},
		{"named pipe at a tracked path", "mode", "src/old.txt", nil, func(t *testing.T, ws string) {
			path := filepath.Join(ws, "src", "old.txt")
			must(t, os.Remove(path))
			must(t, syscall.Mkfifo(path, 0o644))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, tc.extra)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			tc.edit(t, f.ws)
			before := objects(t, f.clone)
			_, err := harvest.Harvest(livewait.Context(t), f.request(t))
			r := refusedWithNothingWritten(t, f, before, err, contract.FailureClassHarvestRefused, tc.reason)
			if strings.TrimSuffix(r.Path, "/") != tc.path {
				t.Errorf("refusal names %q, want %q", r.Path, tc.path)
			}
		})
	}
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
			_, err := harvest.Harvest(livewait.Context(t), req)
			_ = refusedWithNothingWritten(t, f, before, err, contract.FailureClassHarvestRefused, "limit")
		})
	}
}

// privateKey is a key-shaped fake in gitleaks' own fixture style: a PEM block with a 64-character body line, no
// real key. oneLine joins it without line breaks, as a path component can hold it.
func privateKey(oneLine bool) (string, string) {
	body := strings.Repeat("MIIEpAIBAAKCAQEA1c7fakeFAKEfake0123456789abcdefABCDEF", 2)[:64]
	sep := "\n"
	if oneLine {
		sep = ""
	}
	return "-----BEGIN RSA PRIVATE KEY-----" + sep + body + sep + body + sep + "-----END RSA PRIVATE KEY-----", body
}

func TestHarvestRefusesASecretInContentPathOrMessage(t *testing.T) {
	block, body := privateKey(false)
	line, _ := privateKey(true)
	for _, tc := range []struct {
		name string
		kind harvest.ItemKind
		path string
		edit func(t *testing.T, f fixture, req *harvest.Request)
	}{
		{"content", harvest.ItemContent, "notes/key.pem", func(t *testing.T, f fixture, _ *harvest.Request) {
			writeFiles(t, f.ws, map[string]string{"notes/key.pem": block + "\n"})
		}},
		{"path", harvest.ItemPath, "", func(t *testing.T, f fixture, _ *harvest.Request) {
			writeFiles(t, f.ws, map[string]string{"notes/" + line: "harmless\n"})
		}},
		{"message", harvest.ItemMessage, "", func(_ *testing.T, _ fixture, req *harvest.Request) {
			req.Message = "Fixture change\n\n" + block + "\n"
		}},
		// Either finding may come first; neither may name the path, which holds the key.
		{"content under a path holding a key", "", "", func(t *testing.T, f fixture, _ *harvest.Request) {
			writeFiles(t, f.ws, map[string]string{"notes/" + line: block + "\n"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			req := f.request(t)
			tc.edit(t, f, &req)
			before := objects(t, f.clone)
			_, err := harvest.Harvest(livewait.Context(t), req)
			r := refusedWithNothingWritten(t, f, before, err, contract.FailureClassSecretInOutput, "private-key")
			if tc.kind != "" && (r.Item != tc.kind || r.Path != tc.path) {
				t.Errorf("finding in %s at %q, want %s at %q", r.Item, r.Path, tc.kind, tc.path)
			}
			if strings.Contains(err.Error(), body) || strings.Contains(r.Path, body) {
				t.Error("the refusal repeats the key")
			}
			noFileHolds(t, f.run, body)
		})
	}
}

// A path is the agent's own choice, and the worker records a refusal's path in the run's end report: a refusal that
// names a path holding a key would publish the key the scan exists to stop. Whatever check stops such a tree, by its
// own class or as secret_in_output once the paths are scanned first, its refusal never repeats the key.
func TestHarvestRefusalNeverRepeatsAKeyInAPath(t *testing.T) {
	line, body := privateKey(true)
	for _, tc := range []struct {
		name   string
		class  contract.FailureClass
		reason string
		edit   func(t *testing.T, ws string)
	}{
		{"an oversized file", contract.FailureClassHarvestRefused, "limit", func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"notes/" + line: strings.Repeat("x", 4096)})
		}},
		{"a new file under a protected directory", contract.FailureClassPermissionViolation, "protected", func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"docs/" + line: "harmless\n"})
		}},
		{"a link out of the tree", contract.FailureClassHarvestRefused, "link", func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"notes/" + line: "->/etc/hostname"})
		}},
		{"a git dir below the root", contract.FailureClassHarvestRefused, "git_dir", func(t *testing.T, ws string) {
			writeFiles(t, ws, map[string]string{"sub/.GIT/" + line: "harmless\n"})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, nil)
			writeFiles(t, f.ws, map[string]string{"src/main.go": "package main // allowed\n"})
			tc.edit(t, f.ws)
			req := f.request(t)
			req.Limits.MaxFileBytes = 1024
			before := objects(t, f.clone)
			_, err := harvest.Harvest(livewait.Context(t), req)
			r := refusal(t, err)
			own := r.Class == tc.class && r.Reason == tc.reason
			if !own && r.Class != contract.FailureClassSecretInOutput {
				t.Errorf("refusal %s(%s), want %s(%s) or secret_in_output", r.Class, r.Reason, tc.class, tc.reason)
			}
			if strings.Contains(err.Error(), body) || strings.Contains(r.Path, body) || strings.Contains(r.Reason, body) {
				t.Errorf("the refusal repeats the key held in the path: %q", r.Path)
			}
			if after := objects(t, f.clone); after != before {
				t.Errorf("the clone holds %d objects after a refusal, %d before", after, before)
			}
			if got := ref(t, f.clone, outRef); got != "" {
				t.Errorf("a refused harvest left %s at %s", outRef, got)
			}
			noFileHolds(t, f.run, body)
		})
	}
}

func TestHarvestFailsLoudlyWithoutAWorkingScanner(t *testing.T) {
	finding := func(rule, file string) string {
		return `[{"RuleID": "` + rule + `", "File": "` + file + `", "Match": "REDACTED", "Secret": "REDACTED"}]`
	}
	for _, tc := range []struct {
		name    string
		scanner harvest.SecretScanner
		// scratch, when set, replaces the request's scratch path.
		scratch func(f fixture) string
	}{
		{"no scanner", nil, nil},
		{"missing executable", gitleaks.New(filepath.Join(t.TempDir(), "absent", "gitleaks")), nil},
		{"unexpected exit", gitleaks.New(fakeGitleaks(t, "[]", "3")), nil},
		{"clean exit without a report", gitleaks.New(fakeGitleaks(t, "", "0")), nil},
		// Only a present, empty findings array is clean: JSON null names no findings array at all.
		{"clean exit with a null report", gitleaks.New(fakeGitleaks(t, "null", "0")), nil},
		{"clean exit with a finding", gitleaks.New(fakeGitleaks(t, finding("private-key", "SCAN/0"), "0")), nil},
		{"findings exit with an empty report", gitleaks.New(fakeGitleaks(t, "[]", "FOUND")), nil},
		{"findings exit with an unreadable report", gitleaks.New(fakeGitleaks(t, "[{", "FOUND")), nil},
		{"a finding naming no scanned item", gitleaks.New(fakeGitleaks(t, finding("private-key", "SCAN/99"), "FOUND")), nil},
		{"a finding without a rule", gitleaks.New(fakeGitleaks(t, finding("", "SCAN/0"), "FOUND")), nil},
		// A finding names an item only by the exact numbered file the scan wrote for it.
		{"a finding outside the scan directory", gitleaks.New(fakeGitleaks(t, finding("private-key", "/elsewhere/0"), "FOUND")), nil},
		{"a finding beside the scan directory", gitleaks.New(fakeGitleaks(t, finding("private-key", "SCAN/../0"), "FOUND")), nil},
		{"a finding under a scanned item", gitleaks.New(fakeGitleaks(t, finding("private-key", "SCAN/sub/0"), "FOUND")), nil},
		{"a finding naming a file the scan never wrote", gitleaks.New(fakeGitleaks(t, finding("private-key", "SCAN/00"), "FOUND")), nil},
		{"a port answer naming no item", answering{{Rule: "private-key", Item: 99}}, nil},
		{"a port answer naming a negative item", answering{{Rule: "private-key", Item: -1}}, nil},
		{"a port answer without a rule", answering{{Rule: "", Item: 0}}, nil},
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
			before := objects(t, f.clone)
			out, err := harvest.Harvest(livewait.Context(t), req)
			var r *harvest.Refusal
			if err == nil || out != nil || errors.As(err, &r) {
				t.Fatalf("harvest = %+v, %v; want an error that is no refusal", out, err)
			}
			if after := objects(t, f.clone); after != before {
				t.Errorf("the clone holds %d objects after a failed scan, %d before", after, before)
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

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	must(t, err)
	return raw
}
