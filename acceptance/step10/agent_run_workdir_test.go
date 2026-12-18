package step10_test

// agent-run-workdir: an agent.run v3 task naming a client's working folder through the write API, the writer, the
// dispatcher and the container worker on the fake Podman. The folder is the one host path the container gets
// read-write, bound at its own path and the turn's directory; what the turn leaves there stays however the run ends.

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// leftFile is the file the fixture turn leaves in its working directory (turn-leaves).
const leftFile = "composition.html"

// clientFolder makes a client root and an episode folder under it beside the fixture's own roots, both canonical.
func clientFolder(t *testing.T, f runFixture) (root, workdir string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(filepath.Dir(string(f.job.Paths.TempRoot)))
	must(t, err)
	root = filepath.Join(base, "clients", "studio")
	workdir = filepath.Join(root, "episode-7")
	must(t, os.MkdirAll(workdir, 0o700))
	return root, workdir
}

// rwMounts are the bind mount sources of args the container may write.
func rwMounts(args []string) []string {
	var out []string
	for src, ro := range bindMounts(args) {
		if !ro {
			out = append(out, src)
		}
	}
	slices.Sort(out)
	return out
}

// AC-2, AC-3: the workdir is bound read-write at its own path, beside the workspace that stays read-only, and is the
// only writable host path the run adds; the turn runs in it with rw's and web's tools pre-approved; the prompt names
// it and every input by its absolute path under the workspace; the file the turn leaves there is still there once
// the run succeeded.
func TestAgentRunWorkdirIsTheTurnsWritableDirectory(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		plain := preparedRun(t)
		without := runAgentRun(t, plain, agentRun{output: validAgentRunOutput()})
		if r := onlyRun(t, without.detail); r.State != contract.StageRunStateSucceeded {
			t.Fatalf("run without a workdir %v, want succeeded", ended(without.detail.StageRuns))
		}

		f := preparedRun(t)
		root, workdir := clientFolder(t, f)
		f.fake.put(t, "turn-leaves", leftFile)
		files := agentRunFiles()
		out := runAgentRun(t, f, agentRun{files: files, output: validAgentRunOutput(), workdir: workdir, root: root})
		if r := onlyRun(t, out.detail); r.State != contract.StageRunStateSucceeded {
			t.Fatalf("run %v, want succeeded", ended(out.detail.StageRuns))
		}
		job := out.published
		if job.WorkspaceKind != contract.WorkspaceKindWorkdir || job.Paths.Workdir == nil || string(job.Paths.Workdir.Path) != workdir {
			t.Fatalf("job workspace %s, workdir %+v; want workdir %s", job.WorkspaceKind, job.Paths.Workdir, workdir)
		}

		args := created(t, f)
		mounts := bindMounts(args)
		if ro, ok := mounts[workdir]; !ok || ro {
			t.Errorf("workdir %s mounted %t (read-only %t), want read-write: %q", workdir, ok, ro, args)
		}
		if !slices.ContainsFunc(values(args, "--volume"), func(v string) bool { return strings.HasPrefix(v, workdir+":"+workdir+":") }) {
			t.Errorf("no --volume binds %s at its own path: %q", workdir, args)
		}
		if ro, ok := mounts[string(job.Paths.Workspace)]; !ok || !ro {
			t.Errorf("workspace %s mounted %t (read-only %t), want read-only", job.Paths.Workspace, ok, ro)
		}
		if got, base := rwMounts(args), rwMounts(created(t, plain)); len(got) != len(base)+1 || !slices.Contains(got, workdir) {
			t.Errorf("the workdir run mounts %q writable and the run without one %q; want the workdir alone added", got, base)
		}

		turns := turnCalls(t, f)
		if len(turns) == 0 {
			t.Fatal("no agent turn ran")
		}
		for _, call := range turns {
			if got := option(call, "--workdir"); got != workdir {
				t.Errorf("turn runs in %q, want the workdir %s", got, workdir)
			}
			for _, tool := range []string{"Bash", "Edit", "Write", "WebSearch", "WebFetch"} {
				if !slices.Contains(toolArgs(call, "--allowedTools"), tool) {
					t.Errorf("turn pre-approves no %s: %q", tool, call)
				}
			}
		}

		prompt := string(read(t, filepath.Join(string(job.Paths.RunDir), "prompt.md")))
		if !strings.Contains(prompt, workdir) {
			t.Errorf("the prompt names no working folder %s:\n%s", workdir, prompt)
		}
		for _, in := range files {
			if path := filepath.Join(string(job.Paths.Workspace), "inputs", in.name); !strings.Contains(prompt, path) {
				t.Errorf("the prompt names no %s:\n%s", path, prompt)
			}
		}
		if got := string(read(t, filepath.Join(workdir, leftFile))); got != turnLeft {
			t.Errorf("the workdir holds %q after the run, want what the turn left", got)
		}
	})
}

// AC-2: what the turn leaves in the workdir stays when the run fails too: an output breaking the client's schema ends
// it failed(invalid_output) and the file is still there.
func TestAgentRunWorkdirKeepsTheTurnsFilesWhenTheRunFails(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		root, workdir := clientFolder(t, f)
		f.fake.put(t, "turn-leaves", leftFile)
		out := runAgentRun(t, f, agentRun{output: map[string]any{"title": "Harbour at dusk"}, workdir: workdir, root: root})
		r := onlyRun(t, out.detail)
		if r.State != contract.StageRunStateFailed || r.FailureClass == nil || *r.FailureClass != contract.FailureClassInvalidOutput {
			t.Fatalf("run %v, want failed(invalid_output)", ended(out.detail.StageRuns))
		}
		if got := string(read(t, filepath.Join(workdir, leftFile))); got != turnLeft {
			t.Errorf("the workdir holds %q after the failed run, want what the turn left", got)
		}
	})
}

// AC-2: Prepare checks the workdir again before any container: a folder swapped for a symlink after intake ends the
// run failed(spawn_error), creates no container and leaves the symlink's target untouched.
func TestAgentRunWorkdirSwappedForASymlinkAfterIntakeIsASpawnError(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f := preparedRun(t)
		root, workdir := clientFolder(t, f)
		target := filepath.Join(filepath.Dir(root), "elsewhere")
		must(t, os.MkdirAll(target, 0o700))
		f.fake.put(t, "turn-leaves", leftFile)
		out := runAgentRun(t, f, agentRun{output: validAgentRunOutput(), workdir: workdir, root: root,
			afterIntake: func(t *testing.T, _ contract.Config, _ contract.UUID) {
				must(t, os.Remove(workdir))
				must(t, os.Symlink(target, workdir))
			}})
		if len(out.detail.StageRuns) == 0 {
			t.Fatal("the task has no run")
		}
		r := out.detail.StageRuns[0]
		if r.State != contract.StageRunStateFailed || r.FailureClass == nil || *r.FailureClass != contract.FailureClassSpawnError {
			t.Fatalf("runs %v, want the first failed(spawn_error)", ended(out.detail.StageRuns))
		}
		if args := created(t, f); args != nil {
			t.Errorf("a run whose workdir became a symlink created a container: %q", args)
		}
		entries, err := os.ReadDir(target)
		must(t, err)
		if len(entries) != 0 {
			t.Errorf("the symlink's target holds %v, want it untouched", entries)
		}
	})
}
