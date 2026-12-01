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

// The shortest production research path ends at a typed blocked result and its
// decision gate. This keeps the fixture independent of vault delivery.
func TestStep10bProductionServeResearch(t *testing.T) {
	f := newServeFixture(t)
	bin := buildRound2Faro(t, f.root)
	installRound2Podman(t, f.root)
	round2Write(t, f.path("require-bridge"), nil)
	startRound2Broker(t, f.path("hostres.sock"))
	manager := &fakeUserManager{}
	manager.start = f.launchUnit(t, manager, bin)
	startFixtureBus(t, f.path("bus"), manager)

	f.start(t, bin)
	client := round2Client(t, f.path("api/faro.sock"))
	round2Poll(t, "shipped serve listeners", func() bool {
		status, _, err := round2Request(t.Context(), client, http.MethodGet, "/v1/health", nil)
		return err == nil && status == http.StatusOK
	})
	round2Git(t, f.path("skills"), "branch", "-f", "selected", "main")
	modelClient := round2Client(t, f.path("model.sock"))
	status, _, err := round2Request(t.Context(), modelClient, http.MethodConnect, "/blocked.invalid:443", nil)
	round2Must(t, err)
	if status != http.StatusForbidden {
		t.Fatalf("production model proxy did not refuse an external host: HTTP %d", status)
	}
	spec := round2Example[map[string]any](t, "task-spec.research")
	spec["idempotency_key"], spec["title"] = "step10b:production-round2", "Synthetic research"
	status, raw, err := round2Request(t.Context(), client, http.MethodPost, "/v1/tasks", round2JSON(t, spec))
	round2Must(t, err)
	if status != http.StatusCreated {
		t.Fatalf("task intake: HTTP %d %s", status, raw)
	}
	var reply struct {
		TaskID contract.UUID `json:"task_id"`
	}
	round2Must(t, json.Unmarshal(raw, &reply))
	if reply.TaskID == "" {
		t.Fatal("task intake returned no id")
	}

	var run contract.StageRunRecord
	round2Poll(t, "first research run collection", func() bool {
		status, raw, err := round2Request(t.Context(), client, http.MethodGet, "/v1/tasks/"+string(reply.TaskID), nil)
		if err != nil || status != http.StatusOK {
			return false
		}
		var detail contract.TaskDetail
		round2Must(t, json.Unmarshal(raw, &detail))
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
			report, round2Read(t, f.path("faro.log")), readOptional(f.path("payload.log")))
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
	if got := round2Git(t, workspace, "rev-parse", "HEAD"); got != f.repoCommit {
		t.Errorf("independent checkout HEAD = %s, want %s", got, f.repoCommit)
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "objects", "info", "alternates")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("independent checkout uses source-clone alternates: %v", err)
	}
	if got := round2Git(t, f.path("repo"), "worktree", "list", "--porcelain"); strings.Contains(got, workspace) {
		t.Error("production Prepare registered the run workspace as a linked worktree")
	}
}

func (f serveFixture) checkCollectedResearch(t *testing.T, run contract.StageRunRecord, workspace string) {
	t.Helper()
	if run.ResultSchema == nil || *run.ResultSchema != contract.OutputContractFaroResultResearchV1 ||
		run.Result == nil || (*run.Result)["status"] != "blocked" || (*run.Result)["title"] != "hostres reclaim after restart" ||
		run.RoutingKey == nil || string(*run.RoutingKey) != "blocked" {
		t.Errorf("committed result does not preserve the model's typed research result: %+v", run)
	}
	if run.AgentSkillsCommit == nil || string(*run.AgentSkillsCommit) != f.pin {
		t.Errorf("run did not record pinned agent-skills commit %s", f.pin)
	}
	turns := strings.Fields(string(round2Read(t, f.path("model-turns"))))
	if len(turns) != 1 || len(run.Invocations) != 1 || run.SessionID == nil || *run.SessionID != turns[0] {
		t.Errorf("expected one collected synthetic container invocation, got turns=%v invocations=%+v", turns, run.Invocations)
	}
	prompt := round2Read(t, f.path("model-prompt"))
	text := string(prompt)
	stageAt := strings.Index(text, "# Stage execute")
	charterAt := strings.Index(text, testCharterText)
	roleAt := strings.Index(text, testRoleText)
	taskAt := strings.Index(text, "# Task ")
	if stageAt != 0 || charterAt <= stageAt || roleAt <= charterAt || taskAt < roleAt+len(testRoleText) || !strings.Contains(text, "Work type research, version 2") ||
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
		if got := string(round2Read(t, filepath.Join(skillDir, "SKILL.md"))); got != fixtureSkillBody(s.id, "pinned") {
			t.Errorf("skill %s was copied from outside the pinned tree: %q", s.id, got)
		}
	}
	inspDir := filepath.Join(skillsRoot, "codebase-inspection")
	if got := string(round2Read(t, filepath.Join(inspDir, "references", "details.md"))); got != "Pinned nested reference (pinned).\n" {
		t.Errorf("nested skill reference changed or was omitted: %q", got)
	}
	if got := string(round2Read(t, filepath.Join(inspDir, "scripts", "helper.sh"))); got != "#!/bin/sh\necho pinned\n" {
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
	calls := strings.Fields(string(round2Read(t, f.path("podman-calls"))))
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
	client := round2Client(t, f.path("hostres.sock"))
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
			env["HOSTRES_LEASE"] != testHostresLease || env[agentImageEnv] != testImage || env[modelProxySocketEnv] != f.path("model.sock") {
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
		cgroup := "/user.slice/user-1000.slice/user@1000.service/res.slice/res-faro.slice/" + testSlice + "/" + name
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
		manager.state, manager.pid = "active", uint32(cmd.Process.Pid)
		manager.mu.Unlock()
		go func() {
			err := cmd.Wait()
			manager.mu.Lock()
			defer manager.mu.Unlock()
			manager.state, manager.status, manager.result, manager.pid = "inactive", 0, "success", 0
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

func TestStep10bPayloadRejectsWrongLeasePlacement(t *testing.T) {
	dir := round2ShortDir(t)
	bin := buildRound2Faro(t, dir)
	_, socket := round2Runtime(t, dir)
	job := round2Job(t, dir)
	job.Spec.Agent.Permissions = []contract.Permission{}
	runDir := string(job.Paths.RunDir)
	round2Write(t, filepath.Join(runDir, "job.json"), round2JSON(t, job))
	round2Write(t, filepath.Join(runDir, "prompt.md"), []byte("Synthetic prompt.\n"))
	round2Write(t, filepath.Join(runDir, "lease.json"), round2JSON(t, map[string]any{
		"session_id": testHostresSession, "request_id": testDeployment, "lease_id": testHostresLease,
		"seq": 1, "slice": testSlice,
	}))
	unit := "faro-R" + strings.ReplaceAll(string(job.StageRunID), "-", "") + ".service"
	for _, tc := range []struct {
		name, cgroup, envSlice string
		escapedPID             bool
	}{
		{"other-unit", "/user.slice/" + testSlice + "/faro-R0193a5d000017000800000000000fa23.service", testSlice, false},
		{"other-slice", "/user.slice/foreign.slice/" + unit, testSlice, false},
		{"environment-claims-other-slice", "/user.slice/foreign.slice/" + unit, "foreign.slice", false},
		{"nested-in-other-slice", "/user.slice/" + testSlice + "/foreign.slice/" + unit, testSlice, false},
		{"container-pid-outside", "/user.slice/" + testSlice + "/" + unit, testSlice, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, file := range []string{"podman-calls", "exec.json", "exit.json", "result.json", "inv-1.stdout", "inv-1.stderr"} {
				path := filepath.Join(runDir, file)
				if file == "podman-calls" {
					path = filepath.Join(dir, file)
				}
				round2Must(t, os.RemoveAll(path))
			}
			round2Must(t, fixtureCgroup(dir, tc.cgroup))
			if tc.escapedPID {
				round2Write(t, filepath.Join(dir, "proc", "4242", "cgroup"), []byte("0::/user.slice/foreign.slice/"+unit+"\n"))
			}
			cmd := exec.CommandContext(t.Context(), bin, "worker", "exec", runDir)
			cmd.Env = []string{"PATH=" + filepath.Join(dir, "bin"), agentImageEnv + "=" + testImage,
				modelProxySocketEnv + "=" + socket, daemonInstanceEnv + "=" + testInstance, deploymentIDEnv + "=" + testDeployment,
				"HOSTRES_LEASE=" + testHostresLease, "HOSTRES_SLICE=" + tc.envSlice,
			}
			raw, err := cmd.CombinedOutput()
			calls := strings.Fields(readOptional(filepath.Join(dir, "podman-calls")))
			if tc.escapedPID {
				if err == nil || !strings.Contains(string(raw), "placement") || !slices.Contains(calls, "inspect") || slices.Contains(calls, "exec") {
					t.Errorf("payload must verify the container PID before the turn: error=%v output=%s calls=%v", err, raw, calls)
				}
			} else if err == nil || !strings.Contains(string(raw), "placement") || len(calls) != 0 {
				t.Errorf("payload must refuse %s before invoking Podman: error=%v output=%s calls=%v", tc.cgroup, err, raw, calls)
			}
		})
	}
}
