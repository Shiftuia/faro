package step10b_test

// Fixtures the step10b suites share: a production-shaped agent-skills repo, the shipped start job with its paths
// under a test directory, and the worker ports the suites fake.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/worker"
)

type prodSkill struct {
	id     string
	source string
	target string
}

// prodResearchSkills mirrors the real agent-skills roles/research/role.yaml
// skill list and nested registry target.
var prodResearchSkills = []prodSkill{
	{"codebase-inspection", "cli/software-development/codebase-inspection", "software-development/codebase-inspection"},
}

// prodUnselectedRepoSkills are additional repo-sourced skills in the real
// agent-skills registry that roles/research does not select.
var prodUnselectedRepoSkills = []prodSkill{
	{"host-configuration-ownership", "shared/self-hosted/host-configuration-ownership", "self-hosted/host-configuration-ownership"},
	{"github", "cli/software-development/github", "software-development/github"},
	{"dima-second-brain", "shared/note-taking/dima-second-brain", "note-taking/dima-second-brain"},
	{"hyperframes", "vendor/hyperframes", "hyperframes"},
}

func kfix7Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func kfix7Write(t *testing.T, path string, body []byte) {
	t.Helper()
	kfix7Must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	kfix7Must(t, os.WriteFile(path, body, 0o600))
}

func kfix7Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "user.name=fixture",
		"-c", "user.email=fixture@example.invalid",
		"-c", "commit.gpgsign=false",
	}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func kfix7SkillBody(id, tag string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: Skill %s\n---\nBody for %s (%s).\n", id, id, id, tag)
}

func buildProdSkillsRepo(t *testing.T) (repo, pin string, role roles.Role) {
	t.Helper()
	repo = filepath.Join(t.TempDir(), "agent-skills")
	kfix7Must(t, os.MkdirAll(repo, 0o700))
	kfix7Git(t, repo, "init", "-b", "main", "--object-format=sha1")

	var roleYAML strings.Builder
	roleYAML.WriteString("version: \"1\"\nid: research\nstatus: active\ndescription: \"Read-only research role for Faro research tasks: answers a scoped question about code, docs or systems inside the container, every claim cited, nothing installed or edited.\"\ninstructions:\n  - ../shared/charter.md\n  - instructions.md\nskills:\n")
	var regYAML strings.Builder
	regYAML.WriteString("version: \"1\"\nskills:\n")
	regYAML.WriteString("  airtable:\n    source: bundled:randy/productivity/airtable\n    target: productivity/airtable\n")
	regYAML.WriteString("  local-only:\n    source: abs:/opt/unselected\n    target: ops/local-only\n")
	for _, s := range prodResearchSkills {
		fmt.Fprintf(&roleYAML, "  - %s\n", s.id)
		fmt.Fprintf(&regYAML, "  %s:\n    source: repo:%s\n    target: %s\n", s.id, s.source, s.target)
		kfix7Write(t, filepath.Join(repo, s.source, "SKILL.md"), []byte(kfix7SkillBody(s.id, "pinned")))
		if s.id == "codebase-inspection" {
			kfix7Write(t, filepath.Join(repo, s.source, "references", "issues.md"), []byte("Pinned codebase-inspection reference.\n"))
			kfix7Write(t, filepath.Join(repo, s.source, "scripts", "helper.sh"), []byte("#!/bin/sh\necho pinned\n"))
		}
	}
	for _, s := range prodUnselectedRepoSkills {
		fmt.Fprintf(&regYAML, "  %s:\n    source: repo:%s\n    target: %s\n", s.id, s.source, s.target)
		kfix7Write(t, filepath.Join(repo, s.source, "SKILL.md"), []byte(kfix7SkillBody(s.id, "pinned")))
	}
	kfix7Write(t, filepath.Join(repo, "roles", "shared", "charter.md"), []byte("Pinned shared charter.\n"))
	kfix7Write(t, filepath.Join(repo, "roles", "research", "instructions.md"), []byte("Pinned research instructions.\n"))
	kfix7Write(t, filepath.Join(repo, "roles", "research", "role.yaml"), []byte(roleYAML.String()))
	kfix7Write(t, filepath.Join(repo, "skills.yaml"), []byte(regYAML.String()))

	kfix7Git(t, repo, "add", ".")
	kfix7Git(t, repo, "commit", "-qm", "pinned skills")
	pin = kfix7Git(t, repo, "rev-parse", "HEAD")
	kfix7Git(t, repo, "branch", "selected", pin)

	// Advance HEAD and dirty the checkout to prove reads come only from pin.
	kfix7Write(t, filepath.Join(repo, "skills.yaml"), []byte("version: \"1\"\nskills: {}\n"))
	kfix7Git(t, repo, "commit", "-qam", "clear registry on main")
	kfix7Write(t, filepath.Join(repo, "cli", "software-development", "codebase-inspection", "SKILL.md"), []byte("Dirty checkout.\n"))

	cfg := contract.Config{
		Timeouts:    contract.ConfigTimeouts{GitS: 10},
		AgentSkills: contract.ConfigAgentSkills{Path: contract.AbsPath(repo), Ref: "selected"},
		Roles: map[string]contract.RoleBridge{
			"research": {
				PermissionCeiling: []contract.Permission{contract.PermissionRo},
				WorkTypes:         []contract.Key{"research"},
			},
		},
	}
	set, err := roles.Load(t.Context(), cfg, "selected")
	kfix7Must(t, err)
	if set.Commit != pin {
		t.Fatalf("loaded commit = %s, want %s", set.Commit, pin)
	}
	role, err = set.For("research", "research")
	kfix7Must(t, err)
	return repo, pin, role
}

func loadStartCommand(t *testing.T, root, taskRepo, pin string) contract.CommandRecord {
	t.Helper()
	cmd := shipped.Instance[contract.CommandRecord](t, "command.start-job")
	var payload contract.CommandPayloadStartJob
	pb, err := json.Marshal(cmd.Payload)
	kfix7Must(t, err)
	kfix7Must(t, json.Unmarshal(pb, &payload))
	job := payload.Job
	job.Paths.RunDir = contract.AbsPath(filepath.Join(root, "runs", "0193a1b2c3d47e5f8a9b000000000002"))
	job.Paths.Workspace = contract.AbsPath(filepath.Join(root, "ws", "0193a1b2c3d47e5f8a9b000000000002"))
	job.Paths.TempRoot = contract.AbsPath(filepath.Join(root, "tmp"))
	job.Repos = []contract.JobReposElem{{
		RepoID:     "faro",
		Kind:       contract.RepoKindPrimary,
		ClonePath:  contract.AbsPath(taskRepo),
		MainBranch: "main",
	}}
	job.Spec.Agent.TokenFile = contract.AbsPath(filepath.Join(root, "account.token"))
	job.Spec.Agent.AgentSkillsCommit = contract.GitSHA(pin)
	job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeNew
	job.Spec.Agent.Session.PreviousTotalCostUSD = nil
	kfix7Must(t, os.MkdirAll(filepath.Join(root, "runs"), 0o700))
	kfix7Must(t, os.MkdirAll(filepath.Join(root, "ws"), 0o700))
	kfix7Must(t, os.MkdirAll(filepath.Join(root, "tmp"), 0o700))
	kfix7Write(t, string(job.Spec.Agent.TokenFile), []byte("CLAUDE_CODE_OAUTH_TOKEN=kfix7-fixture-token\n"))

	payload.Job = job
	var m map[string]any
	pb, err = json.Marshal(payload)
	kfix7Must(t, err)
	kfix7Must(t, json.Unmarshal(pb, &m))
	cmd.Payload = m
	return cmd
}

type kfix7WorkerState struct {
	mu     sync.Mutex
	job    contract.Job
	record contract.StageRunRecord
	run    broker.Run
	ended  *contract.EventPayloadStageRunEnded
}

func newKfix7WorkerState(job contract.Job) *kfix7WorkerState {
	capHeld := broker.Observation{Status: contract.BrokerStatusHeld}
	return &kfix7WorkerState{
		job: job,
		record: contract.StageRunRecord{
			ID:      job.StageRunID,
			TaskID:  job.TaskID,
			Stage:   job.Stage,
			Kind:    job.Kind,
			Attempt: job.Attempt,
			State:   contract.StageRunStateStarting,
		},
		run: broker.Run{
			Job:      &job,
			State:    contract.StageRunStateStarting,
			Capacity: &capHeld,
		},
	}
}

func (s *kfix7WorkerState) BrokerRun(context.Context, contract.UUID) (broker.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.run, nil
}

func (s *kfix7WorkerState) StageRun(context.Context, contract.UUID) (contract.StageRunRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.record, nil
}

func (s *kfix7WorkerState) Submit(_ context.Context, report contract.EventRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apply(report)
	return nil
}

func (s *kfix7WorkerState) SubmitCompletion(_ context.Context, started, ended contract.EventRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apply(started)
	s.apply(ended)
	return nil
}

func (s *kfix7WorkerState) apply(report contract.EventRecord) {
	if report.Kind == contract.EventKindStageRunStarted {
		ts := report.Ts
		s.record.StartedAt = &ts
		s.record.State = contract.StageRunStateRunning
		s.run.State = contract.StageRunStateRunning
		return
	}
	if report.Kind != contract.EventKindStageRunEnded {
		return
	}
	raw, err := json.Marshal(report.Payload)
	if err != nil {
		return
	}
	var end contract.EventPayloadStageRunEnded
	if err := json.Unmarshal(raw, &end); err != nil {
		return
	}
	s.ended = &end
	switch end.State {
	case contract.TerminalStageRunStateSucceeded:
		s.record.State = contract.StageRunStateSucceeded
	case contract.TerminalStageRunStateStopped:
		s.record.State = contract.StageRunStateStopped
	case contract.TerminalStageRunStateFailed:
		s.record.State = contract.StageRunStateFailed
	}
	s.run.State = s.record.State
}

func (s *kfix7WorkerState) EndedRuns(context.Context) ([]contract.UUID, error) { return nil, nil }

// OpenGateOn answers that a gate is open on every run, so no run here ever has its workspace removed.
func (s *kfix7WorkerState) OpenGateOn(context.Context, contract.UUID) (bool, error) { return true, nil }
func (s *kfix7WorkerState) RaiseAlert(context.Context, contract.AlertKind, string) error {
	return nil
}
func (s *kfix7WorkerState) ClearAlert(context.Context, contract.AlertKind, string) error {
	return nil
}

type absentSystemd struct{}

func (absentSystemd) StartTransientUnit(context.Context, worker.UnitSpec) error { return nil }
func (absentSystemd) ListJobs(context.Context) ([]worker.UnitJob, error)        { return nil, nil }
func (absentSystemd) GetUnit(context.Context, string) (worker.Unit, error) {
	return worker.Unit{State: worker.UnitAbsent}, nil
}
func (absentSystemd) CancelJob(context.Context, int) error   { return nil }
func (absentSystemd) StopUnit(context.Context, string) error { return nil }

type noopLauncher struct{}

func (noopLauncher) Launch(_ context.Context, _ broker.Run, payload []string) (broker.Launch, error) {
	return broker.Launch{Argv: payload}, nil
}

func stripNullsAndInts(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, item := range x {
			if item == nil {
				delete(x, k)
			} else {
				x[k] = stripNullsAndInts(item)
			}
		}
	case []any:
		for i, item := range x {
			x[i] = stripNullsAndInts(item)
		}
	case float64:
		return int64(x)
	}
	return v
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	kfix7Must(t, err)
	return b
}

func kfix7AgentJob(t *testing.T, dir string) contract.Job {
	t.Helper()
	job := shipped.Instance[struct {
		Payload contract.CommandPayloadStartJob
	}](t, "command.start-job").Payload.Job
	job.Paths.RunDir = contract.AbsPath(filepath.Join(dir, "run"))
	job.Paths.Workspace = contract.AbsPath(filepath.Join(dir, "workspace"))
	job.Paths.TempRoot = contract.AbsPath(filepath.Join(dir, "tmp"))
	job.Spec.Agent.TokenFile = contract.AbsPath(filepath.Join(dir, "account.token"))
	job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeNew
	job.Spec.Agent.Session.PreviousTotalCostUSD = nil
	kfix7Must(t, os.MkdirAll(filepath.Join(string(job.Paths.RunDir), "cli", "skills"), 0o700))
	kfix7Must(t, os.MkdirAll(string(job.Paths.Workspace), 0o700))
	kfix7Must(t, os.MkdirAll(string(job.Paths.TempRoot), 0o700))
	kfix7Write(t, string(job.Spec.Agent.TokenFile), []byte("CLAUDE_CODE_OAUTH_TOKEN=kfix7-fixture-token\n"))
	return job
}

type fakeProcess struct{}

func (fakeProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{Pid: 42, PidStartTime: 1, BootID: "boot-fixture"}, nil
}

func (fakeProcess) Run(context.Context, worker.Invocation) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, errors.New("unexpected host Process.Run")
}

// kfix7Runners is the payload's runner registry; the fake runtimes here never
// start the runner's process.
func kfix7Runners() map[contract.CLI]worker.Runner {
	return map[contract.CLI]worker.Runner{contract.CLISubscription: claudecli.New()}
}
