//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/godbus/dbus/v5"
)

// AC-1. The same agent capacity can receive different ceilings. Inspect what
// the daemon actually sends to the user manager before any payload starts.
func TestAgentUnitMirrorsOnlyTheGrantedMemoryMaximum(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, mode string
		maxMiB     int
	}{
		{"above-four-GiB", "cgroup", 4608},
		{"different-broker-policy", "cgroup", 3370},
		{"no-limit", "slots", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newServeFixture(t)
			installFakePodman(t, f.root)
			broker := &fakeBrokerSocket{mode: tc.mode, maxMiB: tc.maxMiB}
			broker.listen(t, f.path("hostres.sock"))
			started := make(chan map[string]dbus.Variant, 1)
			manager := &fakeUserManager{}
			manager.start = func(_ string, props map[string]dbus.Variant) *dbus.Error {
				started <- props
				return nil
			}
			startFixtureBus(t, f.path("bus"), manager)
			f.start(t, faroExecutable(t, f.root))
			client := unixClient(t, f.path("api/faro.sock"))
			eventually(t, "serve listeners", func() bool {
				status, _, err := apiRequest(t.Context(), client, http.MethodGet, "/v1/health", nil)
				return err == nil && status == http.StatusOK
			})
			pilotSubmit(t, client)
			props := received(t, started, "agent unit properties", func() string { return readOptional(f.path("faro.log")) })
			if _, ok := props["MemorySwapMax"]; ok {
				t.Error("unit overrides the broker's swap policy")
			}
			limit, present := props["MemoryMax"]
			if tc.mode == "slots" {
				if present {
					t.Errorf("MemoryMax = %v for a null grant limit, want property omitted", limit)
				}
				return
			}
			if slice := props["Slice"].Value(); slice != testSlice {
				t.Errorf("Slice = %v, want %s", slice, testSlice)
			}
			if want := uint64(tc.maxMiB) << 20; limit.Value() != want {
				t.Errorf("MemoryMax = %v, want uint64 %d bytes from grant.mem_max_mib = %d", limit.Value(), want, tc.maxMiB)
			}
		})
	}
}

// The shipped serve and payload, composed with every adapter, run a research
// task's first turn in an independent checkout and per-run container to a
// typed blocked result and its decision gate. This keeps the fixture
// independent of vault delivery.
func TestServeRunsAResearchTaskToItsDecisionGate(t *testing.T) {
	t.Parallel()
	f := newServeFixture(t)
	bin := faroExecutable(t, f.root)
	installFakePodman(t, f.root)
	startFakeBroker(t, f.path("hostres.sock"))
	manager := &fakeUserManager{}
	manager.start = f.launchUnit(t, manager, bin)
	startFixtureBus(t, f.path("bus"), manager)

	f.start(t, bin)
	client := unixClient(t, f.path("api/faro.sock"))
	eventually(t, "shipped serve listeners", func() bool {
		status, _, err := apiRequest(t.Context(), client, http.MethodGet, "/v1/health", nil)
		return err == nil && status == http.StatusOK
	})
	serveGit(t, f.path("skills"), "branch", "-f", "selected", "main")
	spec := contractExample[map[string]any](t, "task-spec.research")
	spec["idempotency_key"], spec["title"] = "serve:research-to-gate", "Synthetic research"
	status, raw, err := apiRequest(t.Context(), client, http.MethodPost, "/v1/tasks", fixtureJSON(t, spec))
	fixtureMust(t, err)
	if status != http.StatusCreated {
		t.Fatalf("task intake: HTTP %d %s", status, raw)
	}
	var reply struct {
		TaskID contract.UUID `json:"task_id"`
	}
	fixtureMust(t, json.Unmarshal(raw, &reply))
	if reply.TaskID == "" {
		t.Fatal("task intake returned no id")
	}

	var run contract.StageRunRecord
	eventually(t, "first research run collection", func() bool {
		status, raw, err := apiRequest(t.Context(), client, http.MethodGet, "/v1/tasks/"+string(reply.TaskID), nil)
		if err != nil || status != http.StatusOK {
			return false
		}
		var detail contract.TaskDetail
		fixtureMust(t, json.Unmarshal(raw, &detail))
		for _, record := range detail.StageRuns {
			if record.Stage == "execute" && record.Attempt == 1 {
				run = record
				return run.State == contract.StageRunStateFailed ||
					(run.State == contract.StageRunStateSucceeded && run.Capacity != nil && run.Capacity.Settled)
			}
		}
		return false
	})
	workspace := f.path("ws/" + strings.ReplaceAll(string(run.ID), "-", ""))
	f.checkCheckout(t, workspace)
	if run.State != contract.StageRunStateSucceeded {
		report := "none"
		if run.FailureClass != nil {
			report = string(*run.FailureClass)
		}
		t.Fatalf("research run ended before a collected typed result (failure=%s)\ndaemon: %s\npayload: %s",
			report, readFixtureFile(t, f.path("faro.log")), readOptional(f.path("payload.log")))
	}
	f.checkCollectedResearch(t, run, workspace)
}

func (f serveFixture) checkCheckout(t *testing.T, workspace string) {
	t.Helper()
	gitDir := filepath.Join(workspace, ".git")
	meta, err := os.Lstat(gitDir)
	if err != nil || !meta.IsDir() {
		t.Errorf("production Prepare did not create independent .git metadata at %s: %v", gitDir, err)
		return
	}
	if got := serveGit(t, workspace, "rev-parse", "HEAD"); got != f.repoCommit {
		t.Errorf("independent checkout HEAD = %s, want %s", got, f.repoCommit)
	}
	alternates := readOptional(filepath.Join(gitDir, "objects", "info", "alternates"))
	if got := strings.TrimSpace(alternates); got != f.path("repo/.git/objects") {
		t.Errorf("checkout borrows %q, want the clone's object store", got)
	}
	if got := serveGit(t, f.path("repo"), "worktree", "list", "--porcelain"); strings.Contains(got, workspace) {
		t.Error("production Prepare registered the run workspace as a linked worktree")
	}
}

func (f serveFixture) checkCollectedResearch(t *testing.T, run contract.StageRunRecord, workspace string) {
	t.Helper()
	if run.ResultSchema == nil || *run.ResultSchema != "faro/result.research.v2" ||
		run.Result == nil || (*run.Result)["status"] != "blocked" || (*run.Result)["title"] != "hostres reclaim after restart" ||
		run.RoutingKey == nil || string(*run.RoutingKey) != "blocked" {
		t.Errorf("committed result does not preserve the model's typed research result: %+v", run)
	}
	if run.AgentSkillsCommit == nil || string(*run.AgentSkillsCommit) != f.pin {
		t.Errorf("run did not record pinned agent-skills commit %s", f.pin)
	}
	turns := strings.Fields(string(readFixtureFile(t, f.path("model-turns"))))
	if len(turns) != 1 || len(run.Invocations) != 1 || run.SessionID == nil || *run.SessionID != turns[0] {
		t.Errorf("expected one collected synthetic container invocation, got turns=%v invocations=%+v", turns, run.Invocations)
	}
	prompt := readFixtureFile(t, f.path("model-prompt"))
	text := string(prompt)
	stageAt := strings.Index(text, "# Stage execute")
	charterAt := strings.Index(text, testCharterText)
	roleAt := strings.Index(text, testRoleText)
	taskAt := strings.Index(text, "# Task ")
	if stageAt != 0 || charterAt <= stageAt || roleAt <= charterAt || taskAt < roleAt+len(testRoleText) || !strings.Contains(text, "Work type research, version 8") ||
		!strings.Contains(text[taskAt:], "Synthetic research") || !strings.Contains(text, "AC-1:") || strings.Contains(text, "Instructions from newer HEAD") {
		t.Errorf("container received a prompt without ordered pinned role, research stage, and task evidence: %q", text)
	} else if strings.TrimSpace(text[roleAt+len(testRoleText):taskAt]) == "" {
		t.Error("container prompt has no stage instructions between the pinned role and task")
	}
	if run.PromptSHA256 == nil || string(*run.PromptSHA256) != fmt.Sprintf("%x", sha256.Sum256(prompt)) {
		t.Error("collected prompt digest does not match the prompt delivered to the model")
	}
	runDir := f.path("runs/runs/" + strings.ReplaceAll(string(run.ID), "-", ""))
	skillsRoot := filepath.Join(runDir, "cli", "skills")
	for _, s := range testResearchSkills {
		skillDir := filepath.Join(skillsRoot, s.id)
		if got := string(readFixtureFile(t, filepath.Join(skillDir, "SKILL.md"))); got != fixtureSkillBody(s.id, "pinned") {
			t.Errorf("skill %s was copied from outside the pinned tree: %q", s.id, got)
		}
	}
	inspDir := filepath.Join(skillsRoot, "codebase-inspection")
	if got := string(readFixtureFile(t, filepath.Join(inspDir, "references", "details.md"))); got != "Pinned nested reference (pinned).\n" {
		t.Errorf("nested skill reference changed or was omitted: %q", got)
	}
	if got := string(readFixtureFile(t, filepath.Join(inspDir, "scripts", "helper.sh"))); got != "#!/bin/sh\necho pinned\n" {
		t.Errorf("nested skill script changed or was omitted: %q", got)
	}
	for _, forbidden := range []string{"self-hosted", "software-development", "airtable", "host-configuration-ownership", "github", "dima-second-brain", "hyperframes"} {
		if _, err := os.Lstat(filepath.Join(skillsRoot, forbidden)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Prepare created unexpected skill path %s: %v", forbidden, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(workspace, ".claude")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Prepare wrote .claude into the checkout workspace: %v", err)
	}
	calls := strings.Fields(string(readFixtureFile(t, f.path("podman-calls"))))
	for _, verb := range []string{"ps", "create", "start", "inspect", "exec", "rm"} {
		if !slices.Contains(calls, verb) {
			t.Errorf("production runtime never called podman %s", verb)
		}
	}
	if _, err := os.Stat(f.path("running")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("collection completed with the fake container still running: %v", err)
	}
}

func (f serveFixture) launchUnit(t *testing.T, manager *fakeUserManager, executable string) func(string, map[string]dbus.Variant) *dbus.Error {
	t.Helper()
	client := unixClient(t, f.path("hostres.sock"))
	return func(name string, props map[string]dbus.Variant) *dbus.Error {
		spec, err := fixtureCommand(props)
		if err != nil {
			return dbus.MakeFailedError(err)
		}
		args := spec.Argv
		if len(args) != 7 || filepath.Base(args[0]) != "hostres" ||
			!slices.Equal(args[1:6], []string{"exec", "--", executable, "worker", "exec"}) {
			return dbus.MakeFailedError(fmt.Errorf("production start bypassed hostres exec or the shipped worker: %q", args))
		}
		env := fixtureEnvironment(props)
		if env["HOSTRES_SLICE"] != testSlice || props["Slice"].Value() != testSlice ||
			env["HOSTRES_LEASE"] != testHostresLease || env["FARO_MODEL_PROXY_SOCKET"] != "" {
			return dbus.MakeFailedError(errors.New("production start did not forward the grant and isolation settings"))
		}
		raw, err := os.ReadFile(filepath.Join(args[6], "job.json"))
		if err != nil {
			return dbus.MakeFailedError(err)
		}
		var job contract.Job
		if err := json.Unmarshal(raw, &job); err != nil {
			return dbus.MakeFailedError(err)
		}
		if name != "faro-R"+strings.ReplaceAll(string(job.StageRunID), "-", "")+".service" {
			return dbus.MakeFailedError(fmt.Errorf("unit name %q does not match job %s", name, job.StageRunID))
		}
		if err := confirmFakeGrant(t.Context(), client); err != nil {
			return dbus.MakeFailedError(err)
		}
		cgroup := "/user.slice/user-1000.slice/user@1000.service/res.slice/res-work.slice/" + testSlice + "/" + name
		if err := fixtureCgroup(f.root, cgroup); err != nil {
			return dbus.MakeFailedError(err)
		}
		cmd := exec.CommandContext(t.Context(), args[3], args[4:]...)
		cmd.Env = []string{"PATH=" + f.path("bin")}
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		log, err := os.Create(f.path("payload.log"))
		if err != nil {
			return dbus.MakeFailedError(err)
		}
		cmd.Stdout, cmd.Stderr = log, log
		err = cmd.Start()
		_ = log.Close()
		if err != nil {
			return dbus.MakeFailedError(err)
		}
		manager.mu.Lock()
		manager.state, manager.pid, manager.payload = "active", uint32(cmd.Process.Pid), cmd.Process
		manager.mu.Unlock()
		go func() {
			err := cmd.Wait()
			manager.mu.Lock()
			defer manager.mu.Unlock()
			manager.state, manager.status, manager.result, manager.pid, manager.payload = "inactive", 0, "success", 0, nil
			if err != nil {
				manager.state, manager.status, manager.result = "failed", int32(cmd.ProcessState.ExitCode()), "exit-code"
			}
		}()
		return nil
	}
}

func fixtureCgroup(dir, membership string) error {
	for _, leaf := range []string{"self", "4242"} {
		parent := filepath.Join(dir, "proc", leaf)
		if err := os.MkdirAll(parent, 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(parent, "cgroup"), []byte("0::"+membership+"\n"), 0600); err != nil {
			return err
		}
	}
	return nil
}

func readOptional(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}
