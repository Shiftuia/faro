package worker

import (
	"context"
	"encoding/json"
	"errors"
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
)

// archivingSandbox stands in for the check container over workspace: `openspec archive <id> -y` moves the change
// into the changes archive folder and applies its spec, as the real command does; any other argv is a repo check
// that refuses that folder, as doccheck's R6 does.
type archivingSandbox struct {
	workspace   string
	ran         []string
	failArchive bool
}

func (s *archivingSandbox) RunCommand(_ context.Context, spec CommandSpec) (CommandResult, error) {
	argv := spec.Job.Dev.CheckArgv
	s.ran = append(s.ran, strings.Join(argv, " "))
	changes := filepath.Join(s.workspace, "openspec", "changes")
	archive := filepath.Join(changes, "archive")
	code := int64(0)
	if argv[0] == "openspec" {
		if s.failArchive {
			code = 1
			_, err := fmt.Fprintln(spec.Output, "archive refused")
			return CommandResult{ExitCode: &code}, err
		}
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

// A check run archives the change its commit adds over main's pin before its command, records the archived tree (no
// archive folder) as its output and its result's commit, and runs the command on that tree.
func TestACheckThatArchivesAChangeChecksAndRecordsTheTreeThatLands(t *testing.T) {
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
	change := map[string]string{
		"openspec/changes/demo/proposal.md":           "## Why\n",
		"openspec/changes/demo/tasks.md":              "- [x] Update widgets\n",
		"openspec/changes/demo/specs/widgets/spec.md": "New\n",
	}
	git("init", "-q", "-b", "main")
	writeTree(t, clone, base)
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	pin := git("rev-parse", "HEAD")
	writeTree(t, clone, change)
	git("add", "-A")
	git("commit", "-q", "-m", "change")
	task := contract.GitSHA(git("rev-parse", "HEAD"))
	writeTree(t, workspace, base)
	writeTree(t, workspace, change)
	archives, err := New(Dependencies{GitTimeout: time.Minute}).changesToArchive(ctx, contract.JobReposElem{ClonePath: contract.AbsPath(clone)},
		contract.GitSHA(pin), task)
	if err != nil || !slices.Equal(archives, []contract.Key{"demo"}) {
		t.Fatalf("changes to archive %q, %v; want [demo]", archives, err)
	}
	writeTree(t, runDir, map[string]string{archiveFile: `["demo"]`})

	sandbox := &archivingSandbox{workspace: workspace}
	w := New(Dependencies{Sandbox: sandbox, GitTimeout: time.Minute, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }})
	outputBytes, timeoutS := 4096, 600
	repo := contract.JobReposElem{RepoID: "faro", ClonePath: contract.AbsPath(clone), MainBranch: "main",
		Checkout: &contract.JobReposElemCheckout{Commit: task}}
	job := contract.Job{StageRunID: "00000000-0000-4000-8000-000000000001", Kind: contract.StageKindCheck,
		Paths: contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace)},
		Spec:  contract.JobSpec{Check: &contract.CheckSpec{Image: "toolchain", OutputBytes: &outputBytes, TimeoutS: &timeoutS}},
		Dev:   &contract.DevSpec{CheckArgv: []string{"make", "check"}, Harvest: contract.HarvestSpec{Author: who}},
		Repos: []contract.JobReposElem{repo}}

	if err := w.execCheck(ctx, job); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sandbox.ran, []string{"openspec archive demo -y", "make check"}) {
		t.Fatalf("ran %q, want demo archived, then the check", sandbox.ran)
	}
	raw, err := os.ReadFile(filepath.Join(runDir, resultFile))
	if err != nil {
		t.Fatal(err)
	}
	var stored contract.EventPayloadStageRunEndedResult
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.RoutingKey != contract.StageOutcomePassed || stored.Output == nil {
		t.Fatalf("stored %+v, want a passed check recording the archived commit", stored)
	}
	archived := stored.Output.Commit
	if stored.Body["commit"] != string(archived) || stored.Output.Base != task || archived == task {
		t.Fatalf("result commit %v, output %+v, want the archived commit on %s", stored.Body["commit"], stored.Output, task)
	}
	landed := strings.Fields(git("ls-tree", "-r", "--name-only", string(archived)))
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
		t.Fatalf("recorded %q and checked %q, want both %q", landed, checked, want)
	}
	if got := git("rev-parse", outRefOf(job.StageRunID)); got != string(archived) {
		t.Fatalf("out ref %s, want the archived commit %s", got, archived)
	}
}

// The note naming a change left open ends the verdict's log tail, after a failed archive too, and is no output of the
// command: check.log, output_bytes and truncated count the command's bytes alone.
func TestAChangeLeftOpenIsNamedInTheVerdictNotInTheCommandsOutput(t *testing.T) {
	for name, tc := range map[string]struct {
		ids, ran []string
		output   string
	}{
		"a passed check":   {ids: []string{"proposed"}, ran: []string{"make check"}},
		"a failed archive": {ids: []string{"demo", "proposed"}, ran: []string{"openspec archive demo -y"}, output: "archive refused\n"},
	} {
		t.Run(name, func(t *testing.T) {
			workspace, runDir := t.TempDir(), t.TempDir()
			writeTree(t, workspace, map[string]string{
				"openspec/changes/demo/tasks.md":     "- [x] Update widgets\n",
				"openspec/changes/proposed/tasks.md": "- [ ] Add controls\n",
			})
			list, err := json.Marshal(tc.ids)
			if err != nil {
				t.Fatal(err)
			}
			writeTree(t, runDir, map[string]string{archiveFile: string(list)})
			sandbox := &archivingSandbox{workspace: workspace, failArchive: true}
			clone := t.TempDir()
			fixtureGit := func(args ...string) string {
				t.Helper()
				out, err := runGit(t.Context(), time.Minute, clone, args...)
				if err != nil {
					t.Fatal(err)
				}
				return strings.TrimSpace(string(out))
			}
			fixtureGit("init", "-q")
			fixtureGit("-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "checked")
			// Room for the command's own bytes and no more, so a counted note would report a truncated output.
			outputBytes, timeoutS := len(tc.output), 600
			job := contract.Job{StageRunID: "00000000-0000-4000-8000-000000000001", Kind: contract.StageKindCheck,
				Paths: contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace)},
				Spec:  contract.JobSpec{Check: &contract.CheckSpec{Image: "toolchain", OutputBytes: &outputBytes, TimeoutS: &timeoutS}},
				Dev:   &contract.DevSpec{CheckArgv: []string{"make", "check"}},
				Repos: []contract.JobReposElem{{RepoID: "faro", ClonePath: contract.AbsPath(clone),
					Checkout: &contract.JobReposElemCheckout{Commit: contract.GitSHA(fixtureGit("rev-parse", "HEAD"))}}}}

			if err := New(Dependencies{Sandbox: sandbox}).execCheck(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(sandbox.ran, tc.ran) {
				t.Fatalf("ran %q, want %q", sandbox.ran, tc.ran)
			}
			raw, err := os.ReadFile(filepath.Join(runDir, resultFile))
			if err != nil {
				t.Fatal(err)
			}
			var stored contract.EventPayloadStageRunEndedResult
			if err := json.Unmarshal(raw, &stored); err != nil {
				t.Fatal(err)
			}
			tail, _ := stored.Body["log_tail"].(string)
			if !strings.HasPrefix(tail, tc.output) || !strings.Contains(tail[len(tc.output):], "proposed left open") ||
				!strings.Contains(tail, "unchecked") {
				t.Errorf("log_tail %q, want the command's output %q then proposed named as left open", tail, tc.output)
			}
			if stored.TreeSHA == nil || string(*stored.TreeSHA) != fixtureGit("rev-parse", "HEAD^{tree}") {
				t.Errorf("tree_sha %v, want the tree of the checked commit", stored.TreeSHA)
			}
			if stored.Body["output_bytes"] != float64(len(tc.output)) || stored.Body["truncated"] != false {
				t.Errorf("output_bytes %v, truncated %v; want %d bytes, not truncated",
					stored.Body["output_bytes"], stored.Body["truncated"], len(tc.output))
			}
			log, err := os.ReadFile(filepath.Join(runDir, checkLogFile))
			if err != nil || string(log) != tc.output {
				t.Errorf("check.log %q, %v; want the command's output %q", log, err, tc.output)
			}
		})
	}
}

func TestACommandContainerStartsOnAnEmptyDiskScratch(t *testing.T) {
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

// A retry on a landing main already holds finishes it when that landing's tree is the checked one, and refuses it
// (a transient failure) when it is another tree: nothing lands that no check passed.
func TestARetryOnAnAlreadyLandedCommitReusesTheCheckOnlyForTheCheckedTree(t *testing.T) {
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
	commit := func(files map[string]string, message string) contract.GitSHA {
		writeTree(t, clone, files)
		git(clone, "add", "-A")
		git(clone, "commit", "-q", "-m", message)
		return contract.GitSHA(git(clone, "rev-parse", "HEAD"))
	}
	git(root, "init", "-q", "--bare", "-b", "main", live)
	git(clone, "init", "-q", "-b", "main")
	base := commit(map[string]string{"README.md": "readme\n"}, "base")
	checked := commit(map[string]string{"notes.txt": "the change\n"}, "change")
	// The landing a crashed run pushed: the checked tree on base with the task's message; and one of another tree.
	git(clone, "checkout", "-q", "--detach", string(base))
	landed := commit(map[string]string{"notes.txt": "the change\n"}, "land")
	git(clone, "checkout", "-q", "--detach", string(base))
	different := commit(map[string]string{"notes.txt": "another change\n"}, "land")

	w := New(Dependencies{GitTimeout: time.Minute, Now: time.Now})
	repo := contract.JobReposElem{RepoID: "faro", ClonePath: contract.AbsPath(clone), MainBranch: "main"}
	member := contract.IntegrateMemberSpec{StageRunID: "00000000-0000-4000-8000-000000000001", Commit: checked,
		CheckedCommit: checked, CheckedBy: "00000000-0000-4000-8000-000000000002", Message: "land"}
	job := contract.Job{StageRunID: member.StageRunID,
		Paths: contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace)},
		Spec:  contract.JobSpec{Integrate: &contract.IntegrateSpec{Members: []contract.IntegrateMemberSpec{member}}},
		Dev:   &contract.DevSpec{Harvest: contract.HarvestSpec{Author: who}}, Repos: []contract.JobReposElem{repo}}
	run := &integration{w: w, job: job, repo: repo, clone: clone, remote: live, live: live, mainRef: "refs/faro/live/test"}

	git(clone, "push", "-q", "--force", live, string(landed)+":refs/heads/main")
	result, _, err := run.attempt(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != contract.IntegrateStatusLanded || result.CheckedBy == nil || *result.CheckedBy != member.CheckedBy ||
		result.Commit == nil || *result.Commit != landed || result.Main != base {
		t.Fatalf("result %+v, want landed reusing the check run its job names", result)
	}
	git(clone, "push", "-q", "--force", live, string(different)+":refs/heads/main")
	var step *integrateFailure
	if _, _, err := run.attempt(ctx, 1); !errors.As(err, &step) || step.class != contract.FailureClassTransient {
		t.Fatalf("a landing of another tree: %v, want a transient failure", err)
	}
}
