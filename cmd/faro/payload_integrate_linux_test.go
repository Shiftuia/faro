//go:build linux

package main

// An integrate run executed by the unit payload itself (task 3157): `faro worker exec` reads no config, so the
// remote the landing fetches and pushes comes in the run's job and the credential helper in the unit environment
// (ADR 0031). Live 2026-12-07: every integrate failed in under a second, 'repo faro has no declared remote', with no
// reason on the run, because only the daemon's worker knew the remote and the tests drove that worker.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

// An integrate run runs no container and no check (task 48775): it lands a tree a check passed, and one whose main
// moved ends unchecked with the merged commit.

// landingHelper is the configured credential helper the unit environment carries.
const landingHelper = "/fixture/bin/git-credential-fixture"

// passingSandbox is the payload's placement-verified container runtime: an integrate run never calls it, and no
// agent turn ever runs.
type passingSandbox struct{ ran [][]string }

func (s *passingSandbox) RunCommand(_ context.Context, spec worker.CommandSpec) (worker.CommandResult, error) {
	s.ran = append(s.ran, slices.Clone(spec.Job.Dev.CheckArgv))
	code := int64(0)
	return worker.CommandResult{ExitCode: &code}, nil
}

func (s *passingSandbox) Run(context.Context, worker.Invocation) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, errors.New("an integrate run starts no agent turn")
}
func (s *passingSandbox) Close(context.Context, contract.Job) error { return nil }
func (s *passingSandbox) Sweep(context.Context, func(context.Context, contract.UUID) (bool, error)) error {
	return nil
}

// landingRepos is a bare origin whose main the owner moved on from another machine (base, then laptop), the owner's
// live checkout of origin still at base, and Faro's clone holding the task's commit on base (task) and the same change
// on the owner's push (checked), the tree a check passed once main had moved.
type landingRepos struct {
	origin, clone, live         string
	base, laptop, task, checked string
}

func newLandingRepos(t *testing.T, root string) landingRepos {
	t.Helper()
	r := landingRepos{origin: filepath.Join(root, "origin.git"), clone: filepath.Join(root, "clone"), live: filepath.Join(root, "live")}
	fixtureGit(t, root, "init", "-q", "--bare", "-b", "main", r.origin)
	fixtureGit(t, root, "init", "-q", "-b", "main", r.clone)
	r.base = fixtureCommit(t, r.clone, "README.md", "readme\n", "base")
	fixtureGit(t, r.clone, "push", "-q", r.origin, "main")
	fixtureGit(t, root, "clone", "-q", r.origin, r.live)
	r.laptop = fixtureCommit(t, r.clone, "laptop.txt", "pushed from the laptop\n", "the owner's push")
	fixtureGit(t, r.clone, "push", "-q", r.origin, "main")
	fixtureGit(t, r.clone, "checkout", "-q", "--detach", r.base)
	r.task = fixtureCommit(t, r.clone, "src/change.txt", "the task's change\n", "the task")
	fixtureGit(t, r.clone, "checkout", "-q", "--detach", r.laptop)
	r.checked = fixtureCommit(t, r.clone, "src/change.txt", "the task's change\n", "the task on the owner's push")
	return r
}

func fixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func fixtureCommit(t *testing.T, dir, name, body, message string) string {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-q", "-m", message)
	return fixtureGit(t, dir, "rev-parse", "HEAD")
}

// integrateRunDir is the run directory Prepare leaves an integrate run of r landing commit, diffed from base: its job
// (as JSON, edited by edit when given), its claimed workspace, and the unit environment's git settings. It returns
// the run dir.
func integrateRunDir(t *testing.T, root string, r landingRepos, commit, base string, edit func(job map[string]any)) string {
	t.Helper()
	runDir, workspace := filepath.Join(root, "run"), filepath.Join(root, "ws")
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	live, diffBase, task := contract.AbsPath(r.live), contract.GitSHA(base), contract.GitSHA(commit)
	mainPin, fencing := contract.GitSHA(r.laptop), contract.Seq(7)
	job := contract.Job{
		Schema: "faro.job.v1", StageRunID: "01a22ee6-b000-7000-8000-000000003157", TaskID: "01a22ee6-b000-7000-8000-000000000001",
		Stage: "integrate", Kind: contract.StageKindIntegrate, Attempt: 1, FencingToken: &fencing,
		Paths: contract.JobPaths{RunDir: contract.AbsPath(runDir), Workspace: contract.AbsPath(workspace),
			TempRoot: contract.AbsPath(filepath.Join(root, "tmp"))},
		Repos: []contract.JobReposElem{{RepoID: "faro", Kind: contract.RepoKindPrimary, ClonePath: contract.AbsPath(r.clone),
			MainBranch: "main", LivePath: &live, Checkout: &contract.JobReposElemCheckout{
				Commit: task, FromRun: "01a22ee6-b000-7000-8000-000000000002", DiffBase: &diffBase}}},
		WorkspaceKind: contract.WorkspaceKindRwMain,
		Capacity:      contract.JobCapacity{Key: "light", CPUTokens: 1, MemMiB: 1024},
		Timeouts:      contract.JobTimeouts{WallS: 3600, StallS: 900, ExitGraceS: 30, StopGraceS: 60, ResumeMinS: 60},
		Spec: contract.JobSpec{Type: contract.JobSpecTypeIntegrate, Integrate: &contract.IntegrateSpec{
			Remote: r.origin,
			Members: []contract.IntegrateMemberSpec{{
				StageRunID: "01a22ee6-b000-7000-8000-000000003157", TaskID: "01a22ee6-b000-7000-8000-000000000001", TaskSeq: 3157,
				Commit: task, CheckedCommit: task, CheckedBy: "01a22ee6-b000-7000-8000-000000000002", DiffBase: diffBase,
				Message: "Add a change\n\nfaro task #3157",
			}},
		}},
		Dev: &contract.DevSpec{Images: map[string]string{}, Protected: []contract.RelPath{}, ReadOnly: []contract.RelPath{},
			CheckArgv: []string{}, Base: &mainPin, Harvest: contract.HarvestSpec{
				MaxChangedFiles: 100, MaxChangedBytes: 1 << 20, MaxFileBytes: 1 << 20, MinFreeMiB: 1,
				Author: contract.GitIdentity{Name: "Faro", Email: "faro@example.invalid"}}},
	}
	if err := prepare.ClaimWorkspace(job); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(doc)
	} else if _, err := decode.Decode("faro/job.v1", raw); err != nil {
		t.Fatalf("the fixture job is no valid faro/job.v1: %v", err)
	}
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "job.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(gitCredentialHelperEnv, landingHelper)
	t.Setenv(gitSEnv, "60")
	t.Setenv(gitFetchSEnv, "60")
	t.Setenv(gitleaksEnv, "")
	return runDir
}

// loggedGit puts a git on PATH that records every call's arguments, one line each, and returns the log's path.
func loggedGit(t *testing.T, root string) string {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	bin, log := filepath.Join(root, "bin"), filepath.Join(root, "git.log")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\nexec '" + gitBin + "' \"$@\"\n"
	if err := fakebin.Write(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// execPayload runs the run directory's job on the worker the unit payload builds from its environment and sandbox.
func execPayload(t *testing.T, runDir string, sandbox *passingSandbox) error {
	t.Helper()
	deps, err := payloadDependencies(sandbox)
	if err != nil {
		t.Fatalf("the payload built no dependencies: %v", err)
	}
	return worker.New(deps).Exec(t.Context(), runDir)
}

// The payload, given only its run directory and unit environment, lands the checked tree on origin's main as one commit
// on the owner's push, moves the live checkout's main to it, and pushes to origin with the configured credential
// helper; the run names the check it reuses and starts no container.
func TestThePayloadLandsAnIntegrateRunOnTheJobsRemote(t *testing.T) {
	root := t.TempDir()
	r := newLandingRepos(t, root)
	runDir := integrateRunDir(t, root, r, r.checked, r.laptop, nil)
	log := loggedGit(t, root)
	sandbox := &passingSandbox{}
	if err := execPayload(t, runDir, sandbox); err != nil {
		t.Fatalf("the payload failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(runDir, "result.json"))
	if err != nil {
		exit, _ := os.ReadFile(filepath.Join(runDir, "exit.json"))
		t.Fatalf("the payload wrote no result (%v); exit.json: %s", err, exit)
	}
	var stored contract.EventPayloadStageRunEndedResult
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.RoutingKey != contract.StageOutcome(contract.IntegrateStatusLanded) {
		t.Fatalf("the run ended %s (%v), want landed", stored.RoutingKey, stored.Body)
	}
	if by := stored.Body["checked_by"]; by != "01a22ee6-b000-7000-8000-000000000002" {
		t.Errorf("the landing's checked_by %v, want the check run its job named", by)
	}
	landed := fixtureGit(t, root, "--git-dir="+r.origin, "rev-parse", "refs/heads/main")
	if parent := fixtureGit(t, root, "--git-dir="+r.origin, "rev-parse", landed+"^"); parent != r.laptop {
		t.Errorf("origin's main %s has parent %s, want one commit on the owner's push %s", landed, parent, r.laptop)
	}
	if got := fixtureGit(t, root, "--git-dir="+r.origin, "diff", "--name-only", r.laptop, landed); got != "src/change.txt" {
		t.Errorf("the landing changes %q, want the task's src/change.txt", got)
	}
	if live := fixtureGit(t, r.live, "rev-parse", "refs/heads/main"); live != landed {
		t.Errorf("the live checkout's main is %s, want the landing %s", live, landed)
	}
	if _, err := os.Stat(filepath.Join(r.live, "src", "change.txt")); err != nil {
		t.Errorf("the live work tree lacks the task's file: %v", err)
	}
	if len(sandbox.ran) != 0 {
		t.Errorf("the sandbox ran %q, want no container for an integrate run", sandbox.ran)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	pushed := false
	for line := range strings.Lines(string(calls)) {
		if strings.Contains(line, " push ") && strings.Contains(line, r.origin) {
			pushed = true
			if !strings.Contains(line, "credential.helper="+landingHelper) {
				t.Errorf("the push to origin carries no configured credential helper: %s", line)
			}
		}
	}
	if !pushed {
		t.Errorf("no git push to origin among the payload's git calls:\n%s", calls)
	}
}

// Main moved after the check passed: the squashed tree is not the checked one, so nothing is pushed anywhere and the run
// ends unchecked with the merged commit, one commit on the owner's push, recorded as its output.
func TestThePayloadEndsUncheckedWhenMainMovedAfterTheCheck(t *testing.T) {
	root := t.TempDir()
	r := newLandingRepos(t, root)
	runDir := integrateRunDir(t, root, r, r.task, r.base, nil)
	sandbox := &passingSandbox{}
	if err := execPayload(t, runDir, sandbox); err != nil {
		t.Fatalf("the payload failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(runDir, "result.json"))
	if err != nil {
		exit, _ := os.ReadFile(filepath.Join(runDir, "exit.json"))
		t.Fatalf("the payload wrote no result (%v); exit.json: %s", err, exit)
	}
	var stored contract.EventPayloadStageRunEndedResult
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.RoutingKey != contract.StageOutcome(contract.IntegrateStatusUnchecked) || stored.Output == nil {
		t.Fatalf("the run ended %s with output %+v (%v), want unchecked recording the merged commit", stored.RoutingKey, stored.Output, stored.Body)
	}
	merged := string(stored.Output.Commit)
	if parent := fixtureGit(t, r.clone, "rev-parse", merged+"^"); parent != r.laptop || string(stored.Output.Base) != r.laptop {
		t.Errorf("merged commit %s has parent %s and output base %s, want the owner's push %s", merged, parent, stored.Output.Base, r.laptop)
	}
	if got := fixtureGit(t, root, "--git-dir="+r.origin, "rev-parse", "refs/heads/main"); got != r.laptop {
		t.Errorf("origin's main moved to %s, want it still at %s", got, r.laptop)
	}
	if got := fixtureGit(t, r.live, "rev-parse", "refs/heads/main"); got != r.base {
		t.Errorf("the live checkout's main moved to %s, want it still at %s", got, r.base)
	}
	if len(sandbox.ran) != 0 {
		t.Errorf("the sandbox ran %q, want no container for an integrate run", sandbox.ran)
	}
}

// A job that names no remote is refused before any git call, and the refusal is the run's recorded end: a
// protocol_error naming where the job breaks its contract, nothing landed anywhere.
func TestAPayloadWithoutTheRemoteFailsWithItsReasonRecorded(t *testing.T) {
	root := t.TempDir()
	r := newLandingRepos(t, root)
	runDir := integrateRunDir(t, root, r, r.checked, r.laptop, func(job map[string]any) {
		delete(job["spec"].(map[string]any)["integrate"].(map[string]any), "remote")
	})
	log := loggedGit(t, root)
	_ = execPayload(t, runDir, &passingSandbox{})
	raw, err := os.ReadFile(filepath.Join(runDir, "exit.json"))
	if err != nil {
		t.Fatalf("the refused run recorded no end: %v", err)
	}
	var exit struct {
		Failure *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	}
	if err := json.Unmarshal(raw, &exit); err != nil {
		t.Fatal(err)
	}
	if exit.Failure == nil || exit.Failure.Class != contract.FailureClassProtocolError {
		t.Fatalf("the run's end %s, want a protocol_error failure", raw)
	}
	want := contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{Path: "/spec/integrate", Keyword: "required"}
	if !slices.Contains(exit.Failure.ValidatorErrors, want) {
		t.Errorf("the failure's validator errors %+v, want %+v among them", exit.Failure.ValidatorErrors, want)
	}
	if calls, _ := os.ReadFile(log); len(calls) != 0 {
		t.Errorf("the refused run called git:\n%s", calls)
	}
	if got := fixtureGit(t, root, "--git-dir="+r.origin, "rev-parse", "refs/heads/main"); got != r.laptop {
		t.Errorf("origin's main moved to %s, want it still at %s", got, r.laptop)
	}
	if got := fixtureGit(t, r.live, "rev-parse", "refs/heads/main"); got != r.base {
		t.Errorf("the live checkout's main moved to %s, want it still at %s", got, r.base)
	}
}
