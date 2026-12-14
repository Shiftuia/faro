package harvest_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/harvest"
	"github.com/Shiftuia/faro/internal/fakebin"
)

// run is the stage run every fixture harvests for; its out ref is refs/faro/out/<its 32 hex>.
const run = contract.UUID("0193a1b2-c3d4-7e5f-8a9b-0000000000e4")

var outRef = "refs/faro/out/" + strings.ReplaceAll(string(run), "-", "")

// when is the worker clock's reading at the harvest.
var when = time.Date(2026, 12, 4, 10, 30, 0, 0, time.UTC)

var author = contract.GitIdentity{Name: "Faro Harvest", Email: "faro@example.invalid"}

// message is the commit message the worker hands the harvest: it always ends in its own trailer block.
const message = "Fixture change\n\nChanged the fixture.\n\nFaro-Run: " + string(run) + "\n"

// protected is a repo contract's own entries: a component and a prefix anchored at the root.
var protected = []contract.RelPath{"testdata", "docs/"}

// sensitive is Faro's sensitive entries, then the Claude CLI's.
var sensitive = []contract.RelPath{".github/", ".gitattributes", ".gitmodules", ".envrc", ".vscode/", ".devcontainer/",
	".claude/", ".mcp.json"}

// baseFiles is the checkout commit's tree; a value starting "->" is a link to the rest.
var baseFiles = map[string]string{
	"README.md":                "readme\n",
	".gitignore":               "*.log\n",
	"src/main.go":              "package main\n",
	"src/old.txt":              "old\n",
	"docs/guide.md":            "guide\n",
	"pkg/x/testdata/case.txt":  "case\n",
	".github/workflows/ci.yml": "on: push\n",
}

// fixture is Faro's clone of a repo, a run's independent checkout of its HEAD and the run's scratch path.
type fixture struct {
	clone, ws, run, scratch string
	base                    contract.GitSHA
}

// ownerMarker is the file Prepare leaves at the root of every workspace it claims, naming the run: Faro's, never
// the agent's work.
const ownerMarker = ".faro-owner"

// newFixture commits baseFiles and extra (a value starting "=>" is a gitlink to the rest, a commit id) to the
// clone, then checks it out as the run's workspace, claimed by the run as Prepare claims it.
func newFixture(t *testing.T, extra map[string]string) fixture {
	t.Helper()
	root := t.TempDir()
	f := fixture{clone: filepath.Join(root, "clone"), ws: filepath.Join(root, "ws"), run: filepath.Join(root, "run")}
	f.scratch = filepath.Join(f.run, "harvest")
	must(t, os.Mkdir(f.run, 0o700))
	git(t, root, "init", "-q", "-b", "main", "--object-format=sha1", "clone")
	files, gitlinks := map[string]string{}, map[string]string{}
	for name, content := range baseFiles {
		files[name] = content
	}
	for name, content := range extra {
		if commit, ok := strings.CutPrefix(content, "=>"); ok {
			gitlinks[name] = commit
			continue
		}
		files[name] = content
	}
	writeFiles(t, f.clone, files)
	git(t, f.clone, "add", "-A")
	for name, commit := range gitlinks {
		git(t, f.clone, "update-index", "--add", "--cacheinfo", "160000,"+commit+","+name)
	}
	git(t, f.clone, "commit", "-qm", "base")
	f.base = contract.GitSHA(git(t, f.clone, "rev-parse", "HEAD"))
	git(t, root, "clone", "-q", "--no-hardlinks", f.clone, "ws")
	git(t, f.ws, "checkout", "-q", "--detach", string(f.base))
	must(t, os.WriteFile(filepath.Join(f.ws, ownerMarker), []byte(run), 0o600))
	return f
}

// request harvests f as a done result whose tree must change, scanned by the host's gitleaks; current main is the
// fixture's base, as the clone's main holds it.
func (f fixture) request(t *testing.T) harvest.Request {
	t.Helper()
	return harvest.Request{
		Clone: f.clone, Workspace: f.ws, Scratch: f.scratch, Base: f.base, Main: f.base, Run: run,
		Protected: protected, Sensitive: sensitive,
		Limits: harvest.Limits{MaxChangedFiles: 400, MaxChangedBytes: 8388608, MaxFileBytes: 2097152},
		Author: author, When: when, Message: message, TreePolicy: contract.TreePolicyChanged,
		Scanner: gitleaks.New(gitleaksPath(t)), GitTimeout: livewait.Bound(t),
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		must(t, os.MkdirAll(filepath.Dir(path), 0o755))
		_ = os.Remove(path)
		if target, link := strings.CutPrefix(content, "->"); link {
			must(t, os.Symlink(target, path))
			continue
		}
		must(t, os.WriteFile(path, []byte(content), 0o644))
	}
}

// gitleaksPath is the scanner the suite runs: FARO_TEST_GITLEAKS, else gitleaks on PATH, else ~/bin/gitleaks, as
// the owner's hooks find it. The suite never skips a scan, so without one it fails.
func gitleaksPath(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("FARO_TEST_GITLEAKS"); path != "" {
		return path
	}
	if path, err := exec.LookPath("gitleaks"); err == nil {
		return path
	}
	if home, err := os.UserHomeDir(); err == nil {
		if info, err := os.Stat(filepath.Join(home, "bin", "gitleaks")); err == nil && info.Mode()&0o111 != 0 {
			return filepath.Join(home, "bin", "gitleaks")
		}
	}
	t.Fatal("no gitleaks: put it on PATH or in ~/bin, or set FARO_TEST_GITLEAKS")
	return ""
}

// git runs the test's own git with no user or system config and no hooks.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "core.hooksPath=" + os.DevNull, "-c", "commit.gpgSign=false"}, args...)
	cmd := exec.CommandContext(livewait.Context(t), "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// objects is the clone's object count, loose and packed.
func objects(t *testing.T, clone string) int {
	t.Helper()
	total := 0
	for _, line := range strings.Split(git(t, clone, "count-objects", "-v"), "\n") {
		key, value, _ := strings.Cut(line, ": ")
		if key == "count" || key == "in-pack" {
			n, err := strconv.Atoi(value)
			must(t, err)
			total += n
		}
	}
	return total
}

// ref is the object ref names in clone, or "" when it does not exist.
func ref(t *testing.T, clone, name string) string {
	t.Helper()
	return git(t, clone, "for-each-ref", "--format=%(objectname)", name)
}

// refused requires err to be a refusal of class and reason, with no output and no out ref in the clone.
func refused(t *testing.T, f fixture, out *harvest.Output, err error, class contract.FailureClass, reason string) *harvest.Refusal {
	t.Helper()
	var r *harvest.Refusal
	if !errors.As(err, &r) {
		t.Fatalf("harvest = %+v, %v; want a refusal %s(%s)", out, err, class, reason)
	}
	if r.Class != class || r.Reason != reason {
		t.Errorf("refusal %s(%s) at %q, want %s(%s)", r.Class, r.Reason, r.Path, class, reason)
	}
	if out != nil {
		t.Errorf("a refused harvest returned output %+v", out)
	}
	if got := ref(t, f.clone, outRef); got != "" {
		t.Errorf("a refused harvest left %s at %s", outRef, got)
	}
	return r
}

// scanned is one call a recorder saw, with whether the out ref existed at that moment.
type scanned struct {
	repo         string
	base, commit contract.GitSHA
	message      string
	refAtScan    string
}

// recorder passes every scan to its scanner, keeping what it was asked and the out ref at the scan.
type recorder struct {
	inner harvest.SecretScanner
	clone string
	t     *testing.T
	calls []scanned
}

func (r *recorder) Scan(ctx context.Context, repo string, base, commit contract.GitSHA, msg string) ([]contract.SecretFinding, error) {
	r.calls = append(r.calls, scanned{repo: repo, base: base, commit: commit, message: msg, refAtScan: ref(r.t, r.clone, outRef)})
	return r.inner.Scan(ctx, repo, base, commit, msg)
}

// failing is a SecretScanner whose every scan fails.
type failing struct{}

func (failing) Scan(context.Context, string, contract.GitSHA, contract.GitSHA, string) ([]contract.SecretFinding, error) {
	return nil, errors.New("scanner unavailable")
}

// fakeGitleaks is an executable standing in for gitleaks that exits with code, the token FOUND standing for the
// code given after --exit-code. Its `git` scan writes report, when not empty, to the path given after --report-path
// (or -r), standard output for "-"; its `stdin` scan reads its input, reports no finding and exits 0.
func fakeGitleaks(t *testing.T, code, report string) string {
	t.Helper()
	dir := t.TempDir()
	reportFile := filepath.Join(dir, "report.json")
	must(t, os.WriteFile(reportFile, []byte(report), 0o600))
	path := filepath.Join(dir, "gitleaks")
	script := "#!/bin/sh\nsub=$1\nwhile [ $# -gt 0 ]; do\n\tcase \"$1\" in\n\t--exit-code) found=$2 ;;\n" +
		"\t--exit-code=*) found=${1#--exit-code=} ;;\n\t--report-path|-r) out=$2 ;;\n" +
		"\t--report-path=*) out=${1#--report-path=} ;;\n\tesac\n\tshift\ndone\n" +
		"cat >/dev/null\n" +
		"if [ \"$sub\" != git ]; then\n\tif [ \"$out\" = - ]; then echo '[]'; elif [ -n \"$out\" ]; then echo '[]' >\"$out\"; fi\n\texit 0\nfi\n" +
		"if [ -s " + reportFile + " ]; then\n\tif [ \"$out\" = - ]; then cat " + reportFile + "; elif [ -n \"$out\" ]; then cat " +
		reportFile + " >\"$out\"; fi\nfi\n" +
		"exit " + strings.ReplaceAll(code, "FOUND", "$found") + "\n"
	must(t, fakebin.Write(path, []byte(script), 0o755))
	return path
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	must(t, err)
	return raw
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
