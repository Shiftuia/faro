package worker

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/worker/prepare"
)

// archivingSandbox stands in for the integrate container over workspace: `openspec archive <id> -y` moves the change
// into the changes archive folder and applies its spec, as the real command does; any other argv is a repo check
// that refuses that folder, as doccheck's R6 does.
type archivingSandbox struct {
	workspace string
	ran       []string
}

func (s *archivingSandbox) RunCommand(_ context.Context, spec CommandSpec) (CommandResult, error) {
	argv := spec.Job.Dev.CheckArgv
	s.ran = append(s.ran, strings.Join(argv, " "))
	changes := filepath.Join(s.workspace, "openspec", "changes")
	archive := filepath.Join(changes, "archive")
	code := int64(0)
	if argv[0] == "openspec" {
		if err := os.MkdirAll(archive, 0o755); err != nil {
			return CommandResult{}, err
		}
		if err := os.Rename(filepath.Join(changes, argv[2]), filepath.Join(archive, "2026-12-07-"+argv[2])); err != nil {
			return CommandResult{}, err
		}
		err := os.WriteFile(filepath.Join(s.workspace, "openspec", "specs", "widgets", "spec.md"), []byte("New\n"), 0o644)
		return CommandResult{ExitCode: &code}, err
	}
	if _, err := os.Stat(archive); err == nil {
		_, _ = fmt.Fprintln(spec.Output, "error R6 openspec/changes/archive: forbidden")
		code = 1
	}
	return CommandResult{ExitCode: &code}, nil
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnIntegrateThatArchivesAChangeChecksTheTreeThatLands(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	clone, workspace, runDir := filepath.Join(root, "clone"), filepath.Join(root, "ws"), filepath.Join(root, "run")
	for _, dir := range []string{clone, workspace, runDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	who := contract.GitIdentity{Name: "Faro", Email: "faro@example.invalid"}
	git := func(args ...string) string {
		t.Helper()
		out, err := gitx.Run(ctx, gitx.Options{Timeout: time.Minute, Env: []string{
			"GIT_AUTHOR_NAME=" + who.Name, "GIT_AUTHOR_EMAIL=" + who.Email,
			"GIT_COMMITTER_NAME=" + who.Name, "GIT_COMMITTER_EMAIL=" + who.Email,
		}}, clone, append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		if err != nil {
			t.Fatalf("git %q: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	base := map[string]string{"README.md": "readme\n", "openspec/specs/widgets/spec.md": "Old\n"}
	change := map[string]string{"openspec/changes/demo/proposal.md": "## Why\n", "openspec/changes/demo/specs/widgets/spec.md": "New\n"}
	git("init", "-q", "-b", "main")
	writeTree(t, clone, base)
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	head := contract.GitSHA(git("rev-parse", "HEAD"))
	writeTree(t, clone, change)
	git("add", "-A")
	git("commit", "-q", "-m", "change")
	merged := contract.GitSHA(git("rev-parse", "HEAD"))

	sandbox := &archivingSandbox{workspace: workspace}
	w := New(Dependencies{Sandbox: sandbox, GitTimeout: time.Minute, Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		Checkout: func(context.Context, contract.Job, prepare.Pins) error {
			writeTree(t, workspace, base)
			writeTree(t, workspace, change)
			return nil
		}})
	outputBytes := 4096
	repo := contract.JobReposElem{RepoID: "faro", ClonePath: contract.AbsPath(clone), MainBranch: "main"}
	job := contract.Job{StageRunID: "00000000-0000-4000-8000-000000000001",
		Paths: contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace)},
		Spec: contract.JobSpec{Integrate: &contract.IntegrateSpec{Message: "land",
			Check: contract.CheckSpec{Image: "toolchain", OutputBytes: &outputBytes}}},
		Dev:   &contract.DevSpec{CheckArgv: []string{"make", "check"}, Harvest: contract.HarvestSpec{Author: who}},
		Repos: []contract.JobReposElem{repo}}
	run := &integration{w: w, job: job, repo: repo, clone: clone, archives: []contract.Key{"demo"}}

	commit, verdict, archived, err := run.prepareTree(ctx, merged, head)
	if err != nil {
		t.Fatal(err)
	}
	if verdict == nil || verdict.ExitCode == nil || *verdict.ExitCode != 0 {
		t.Fatalf("check verdict %+v, want exit 0 on the archived tree", verdict)
	}
	if !slices.Equal(archived, []contract.Key{"demo"}) || !slices.Equal(sandbox.ran, []string{"openspec archive demo -y", "make check"}) {
		t.Fatalf("archived %q and ran %q, want demo archived, then the check", archived, sandbox.ran)
	}
	landed := strings.Fields(git("ls-tree", "-r", "--name-only", string(commit)))
	var checked []string
	err = filepath.WalkDir(workspace, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(workspace, path)
			checked = append(checked, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"README.md", "openspec/specs/widgets/spec.md"}
	if !slices.Equal(landed, want) || !slices.Equal(checked, want) {
		t.Fatalf("landed %q and checked %q, want both %q", landed, checked, want)
	}
}

func TestAnIntegrateContainerStartsOnAnEmptyDiskScratch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "scratch")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeTree(t, dir, map[string]string{"home/leftover": "x"})
	abs := contract.AbsPath(dir)
	job := contract.Job{Dev: &contract.DevSpec{Launch: &contract.DevLaunch{ScratchDir: &abs}}}
	if err := freshScratch(job); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("scratch entries %v, err %v; want an empty directory", entries, err)
	}
	if err := freshScratch(contract.Job{}); err != nil {
		t.Fatalf("a job without a disk scratch: %v", err)
	}
}

func TestARetryOnAnAlreadyLandedCommitStillReportsTheChangesItArchived(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	clone, live, workspace, runDir := filepath.Join(root, "clone"), filepath.Join(root, "live.git"),
		filepath.Join(root, "ws"), filepath.Join(root, "run")
	for _, dir := range []string{clone, workspace, runDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	who := contract.GitIdentity{Name: "Faro", Email: "faro@example.invalid"}
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := gitx.Run(ctx, gitx.Options{Timeout: time.Minute, Env: []string{
			"GIT_AUTHOR_NAME=" + who.Name, "GIT_AUTHOR_EMAIL=" + who.Email,
			"GIT_COMMITTER_NAME=" + who.Name, "GIT_COMMITTER_EMAIL=" + who.Email,
		}}, dir, append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		if err != nil {
			t.Fatalf("git %q: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	git(root, "init", "-q", "--bare", "-b", "main", live)
	git(clone, "init", "-q", "-b", "main")
	writeTree(t, clone, map[string]string{"README.md": "readme\n"})
	git(clone, "add", "-A")
	git(clone, "commit", "-q", "-m", "base")
	base := git(clone, "rev-parse", "HEAD")
	writeTree(t, clone, map[string]string{"openspec/changes/demo/proposal.md": "## Why\n"})
	git(clone, "add", "-A")
	git(clone, "commit", "-q", "-m", "change")
	task := contract.GitSHA(git(clone, "rev-parse", "HEAD"))
	// The landing a crashed run pushed: the archived tree on base, with the task's message.
	git(clone, "checkout", "-q", "--detach", base)
	git(clone, "commit", "-q", "--allow-empty", "-m", "land")
	landed := contract.GitSHA(git(clone, "rev-parse", "HEAD"))

	sandbox := &archivingSandbox{workspace: workspace}
	w := New(Dependencies{Sandbox: sandbox, GitTimeout: time.Minute, Now: time.Now,
		Checkout: func(context.Context, contract.Job, prepare.Pins) error { return nil }})
	outputBytes := 4096
	repo := contract.JobReposElem{RepoID: "faro", ClonePath: contract.AbsPath(clone), MainBranch: "main",
		Checkout: &contract.JobReposElemCheckout{Commit: task}}
	job := contract.Job{StageRunID: "00000000-0000-4000-8000-000000000001",
		Paths: contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace)},
		Spec: contract.JobSpec{Integrate: &contract.IntegrateSpec{Message: "land",
			Check: contract.CheckSpec{Image: "toolchain", OutputBytes: &outputBytes}}},
		Dev:   &contract.DevSpec{CheckArgv: []string{"make", "check"}, Harvest: contract.HarvestSpec{Author: who}},
		Repos: []contract.JobReposElem{repo}}
	run := &integration{w: w, job: job, repo: repo, clone: clone, live: live}

	result, err := run.finishLanded(ctx, contract.IntegrateResult{Archived: []contract.Key{}}, landed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Archived, []contract.Key{"demo"}) {
		t.Fatalf("archived %q, want [demo]: the landing's change is reported on a retry too", result.Archived)
	}
}
