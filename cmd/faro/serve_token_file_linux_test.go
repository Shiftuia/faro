//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/transcripts"
	"github.com/godbus/dbus/v5"
)

// Production serve composition for pilot prep (ADR 0029):
//   - a fixture repo tracking `.claude/skills -> ../.agents/skills` succeeds with zero checkout writes;
//   - Prepare owns `<run dir>/cli` (0700), materializes role skills into `<run dir>/cli/skills/<id>`,
//     mounts `<run dir>/cli` rw and `<run dir>/cli/skills` ro, and never mounts an account home or token file;
//   - `CLAUDE_CODE_OAUTH_TOKEN` reaches the container from the account's 0600 token file (beating any
//     poisoned host env var) and never leaks into argv, create args, systemd env, logs, run dir, events or API;
//   - the native transcript is collected from `<run dir>/cli/projects/<mangled workspace>/<session>.jsonl`.
//
// INV-3
func TestProductionServeSymlinkRepoAndToken(t *testing.T) {
	const (
		canaryToken     = "pilot-prep-canary-oauth-7f3c91a2"
		poisonHostToken = "poisoned-host-oauth-must-not-win"
		transcriptBody  = "{\"type\":\"assistant\",\"text\":\"per-run-cli-transcript\"}\n"
	)

	f := newServeFixture(t)
	// Make the fixture task repository mirror hostres and faro:
	// tracked `.agents/skills/...` plus a committed symlink `.claude/skills -> ../.agents/skills`.
	repoDir := f.path("repo")
	writeFixtureFile(t, filepath.Join(repoDir, ".agents", "skills", "repo-local", "SKILL.md"),
		[]byte("---\nname: repo-local\ndescription: Repo-owned skill\n---\nRepo-owned skill body.\n"))
	fixtureMust(t, os.MkdirAll(filepath.Join(repoDir, ".claude"), 0o700))
	fixtureMust(t, os.Symlink("../.agents/skills", filepath.Join(repoDir, ".claude", "skills")))
	serveGit(t, repoDir, "add", ".")
	serveGit(t, repoDir, "commit", "-qm", "track .claude/skills symlink like hostres and faro")
	f.repoCommit = serveGit(t, repoDir, "rev-parse", "HEAD")
	serveGit(t, repoDir, "push", "-q", "origin", "main")

	tokenFile := f.path("state/account.token")
	writeFixtureFile(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN="+canaryToken+"\n"))
	writeFixtureFile(t, f.path("write-transcript"), []byte(transcriptBody))

	bin := faroExecutable(t, f.root)
	installFakePodman(t, f.root)
	startFakeBroker(t, f.path("hostres.sock"))

	var (
		unitEnvMu sync.Mutex
		unitEnvs  []map[string]string
	)
	manager := &fakeUserManager{}
	baseStart := f.launchUnit(t, manager, bin)
	manager.start = func(name string, props map[string]dbus.Variant) *dbus.Error {
		unitEnvMu.Lock()
		unitEnvs = append(unitEnvs, fixtureEnvironment(props))
		unitEnvMu.Unlock()
		return baseStart(name, props)
	}
	startFixtureBus(t, f.path("bus"), manager)

	// Start the shipped daemon with a poisoned ambient CLAUDE_CODE_OAUTH_TOKEN.
	cmd := exec.CommandContext(t.Context(), bin, "serve")
	cmd.Env = append(f.environment(), "CLAUDE_CODE_OAUTH_TOKEN="+poisonHostToken)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	logFile, err := os.Create(f.path("faro.log"))
	fixtureMust(t, err)
	cmd.Stderr, cmd.Stdout = logFile, logFile
	fixtureMust(t, cmd.Start())
	fixtureMust(t, logFile.Close())
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(liveWait(t)):
			_ = cmd.Process.Kill()
			<-done
		}
	})

	client := unixClient(t, f.path("api/faro.sock"))
	eventually(t, "shipped serve listeners", func() bool {
		status, _, err := apiRequest(t.Context(), client, http.MethodGet, "/v1/health", nil)
		return err == nil && status == http.StatusOK
	})

	spec := contractExample[map[string]any](t, "task-spec.research")
	spec["idempotency_key"], spec["title"] = "pilot-prep:symlink-repo-and-token", "Pilot prep research"
	status, raw, err := apiRequest(t.Context(), client, http.MethodPost, "/v1/tasks", fixtureJSON(t, spec))
	fixtureMust(t, err)
	if status != http.StatusCreated {
		t.Fatalf("task intake: HTTP %d %s", status, raw)
	}
	var reply struct {
		TaskID contract.UUID `json:"task_id"`
	}
	fixtureMust(t, json.Unmarshal(raw, &reply))

	run := waitForFirstExecuteRun(t, client, reply.TaskID)
	if run.State != contract.StageRunStateSucceeded {
		t.Fatalf("research run on symlinked .claude/skills repo failed: state=%s failure=%v\ndaemon: %s\npayload: %s",
			run.State, run.FailureClass, readFixtureFile(t, f.path("faro.log")), readOptional(f.path("payload.log")))
	}

	hexID := strings.ReplaceAll(string(run.ID), "-", "")
	workspace := f.path("ws/" + hexID)
	runDir := f.path("runs/runs/" + hexID)
	cliDir := filepath.Join(runDir, "cli")
	skillsDir := filepath.Join(cliDir, "skills")

	// 1. Checkout is completely untouched: .claude/skills stays the repo's symlink, no role skills written.
	f.checkCheckout(t, workspace)
	linkTarget, err := os.Readlink(filepath.Join(workspace, ".claude", "skills"))
	if err != nil || linkTarget != "../.agents/skills" {
		t.Errorf("workspace .claude/skills symlink was altered: target=%q err=%v", linkTarget, err)
	}
	repoSkillEntries, err := os.ReadDir(filepath.Join(workspace, ".agents", "skills"))
	fixtureMust(t, err)
	if len(repoSkillEntries) != 1 || repoSkillEntries[0].Name() != "repo-local" {
		names := make([]string, 0, len(repoSkillEntries))
		for _, e := range repoSkillEntries {
			names = append(names, e.Name())
		}
		t.Errorf("Prepare wrote into checkout .agents/skills: entries=%v, want [repo-local]", names)
	}
	gitStatus := serveGit(t, workspace, "status", "--porcelain", "--untracked-files=all")
	for line := range strings.SplitSeq(strings.TrimSpace(gitStatus), "\n") {
		if line == "" || line == "?? .faro-owner" {
			continue
		}
		t.Errorf("Prepare modified or added checkout entry: %q", line)
	}

	// 2. Per-run CLI config dir owned by Faro (0700), role skills materialized under <run dir>/cli/skills/<id>.
	cliInfo, err := os.Lstat(cliDir)
	if err != nil {
		t.Fatalf("missing per-run CLI dir %s: %v", cliDir, err)
	}
	if cliInfo.Mode()&fs.ModeSymlink != 0 || !cliInfo.IsDir() || cliInfo.Mode().Perm() != 0o700 {
		t.Errorf("per-run CLI dir %s mode = %v, want real 0700 directory", cliDir, cliInfo.Mode())
	}
	for _, s := range testResearchSkills {
		got := string(readFixtureFile(t, filepath.Join(skillsDir, s.id, "SKILL.md")))
		if got != fixtureSkillBody(s.id, "pinned") {
			t.Errorf("skill %s body mismatch: %q", s.id, got)
		}
	}
	if got := string(readFixtureFile(t, filepath.Join(skillsDir, "codebase-inspection", "references", "details.md"))); got != "Pinned nested reference (pinned).\n" {
		t.Errorf("nested codebase-inspection reference mismatch: %q", got)
	}
	if got := string(readFixtureFile(t, filepath.Join(skillsDir, "codebase-inspection", "scripts", "helper.sh"))); got != "#!/bin/sh\necho pinned\n" {
		t.Errorf("nested codebase-inspection script mismatch: %q", got)
	}
	for _, forbidden := range []string{"self-hosted", "software-development", "airtable", "host-configuration-ownership", "github", "dima-second-brain", "hyperframes"} {
		if _, err := os.Lstat(filepath.Join(skillsDir, forbidden)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected skill entry under %s/%s: %v", skillsDir, forbidden, err)
		}
	}
	var manifest contract.RunManifest
	fixtureMust(t, json.Unmarshal(readFixtureFile(t, filepath.Join(runDir, "manifest.json")), &manifest))
	if manifest.CLIHome == nil || string(*manifest.CLIHome) != cliDir {
		t.Errorf("manifest cli_home = %v, want %q", manifest.CLIHome, cliDir)
	}

	// 3. Podman create args: workspace ro, <run dir>/cli rw, <run dir>/cli/skills ro; no model socket, no account-home,
	//    the clone's object store ro, no token_file, no <run dir>, no CLAUDE_CODE_OAUTH_TOKEN in create.
	createArgs := strings.Split(strings.TrimSpace(string(readFixtureFile(t, f.path("create-args")))), "\n")
	checkPilotPrepCreateArgs(t, createArgs, workspace, cliDir, skillsDir, f.path("repo/.git/objects"),
		tokenFile, f.path("account"), runDir, canaryToken)

	// 4. Podman exec args and in-container env: CLAUDE_CONFIG_DIR=<run dir>/cli, bare --env CLAUDE_CODE_OAUTH_TOKEN,
	//    container received token from token_file (not poisoned host env).
	execArgs := strings.Split(strings.TrimSpace(string(readFixtureFile(t, f.path("exec-args")))), "\n")
	if !hasPilotEnv(execArgs, "CLAUDE_CONFIG_DIR="+cliDir) {
		t.Errorf("podman exec missing CLAUDE_CONFIG_DIR=%s in %q", cliDir, execArgs)
	}
	if !hasPilotEnv(execArgs, "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Errorf("podman exec missing bare --env CLAUDE_CODE_OAUTH_TOKEN passthrough in %q", execArgs)
	}
	if got := string(readFixtureFile(t, f.path("model-cli-dir"))); got != cliDir {
		t.Errorf("container CLAUDE_CONFIG_DIR = %q, want %q", got, cliDir)
	}
	if got := string(readFixtureFile(t, f.path("model-oauth-token"))); got != canaryToken {
		t.Errorf("container CLAUDE_CODE_OAUTH_TOKEN = %q, want token from token_file (not poisoned host env)", got)
	}

	// 5. Transcript collected from <run dir>/cli/projects/<mangled workspace>/<session>.jsonl, kept as
	// a store object under the state dir that the record points to, with the raw bytes' sha256.
	if run.SessionID == nil || *run.SessionID == "" {
		t.Fatalf("collected run has no confirmed session_id")
	}
	wantSum := fmt.Sprintf("%x", sha256.Sum256([]byte(transcriptBody)))
	wantTranscript := string(transcripts.New(f.path("state/transcripts")).Path(contract.SHA256(wantSum)))
	if run.Transcript == nil {
		t.Fatalf("collected run has nil transcript; want %s", wantTranscript)
	}
	if string(run.Transcript.Path) != wantTranscript || string(run.Transcript.SHA256) != wantSum ||
		run.Transcript.Bytes != len(transcriptBody) || run.Transcript.OffsetStart != 0 || run.Transcript.OffsetEnd != len(transcriptBody) {
		t.Errorf("collected transcript = %+v, want path=%s sha256=%s bytes=%d [0..%d]",
			run.Transcript, wantTranscript, wantSum, len(transcriptBody), len(transcriptBody))
	}

	// 6. Token value is absent from argv, systemd unit env, daemon/payload logs, run dir, API responses, and SQLite.
	checkNoSecretLeak(t, f, client, reply.TaskID, run.ID, runDir, unitEnvs, canaryToken)
}

func checkPilotPrepCreateArgs(
	t *testing.T,
	args []string,
	workspace, cliDir, skillsDir, store, tokenFile, accountDir, runDir, canaryToken string,
) {
	t.Helper()
	for _, arg := range args {
		if strings.Contains(arg, canaryToken) || strings.Contains(arg, "CLAUDE_CODE_OAUTH_TOKEN") {
			t.Errorf("podman create exposed OAuth token or variable name: %q", arg)
		}
	}
	type mountInfo struct {
		src, dst string
		ro       bool
	}
	var mounts []mountInfo
	for i := 0; i < len(args); i++ {
		var val string
		switch {
		case (args[i] == "--volume" || args[i] == "-v") && i+1 < len(args):
			val = args[i+1]
			i++
		case strings.HasPrefix(args[i], "--volume="):
			val = strings.TrimPrefix(args[i], "--volume=")
		case strings.HasPrefix(args[i], "-v="):
			val = strings.TrimPrefix(args[i], "-v=")
		default:
			continue
		}
		parts := strings.Split(val, ":")
		if len(parts) < 2 {
			t.Errorf("malformed volume spec %q", val)
			continue
		}
		ro := len(parts) >= 3 && slices.Contains(strings.Split(parts[2], ","), "ro")
		mounts = append(mounts, mountInfo{src: parts[0], dst: parts[1], ro: ro})
	}
	wantMounts := map[string]bool{
		workspace: true,
		cliDir:    false,
		skillsDir: true,
		store:     true,
	}
	seen := map[string]bool{}
	for _, m := range mounts {
		if m.src == tokenFile || m.src == accountDir || m.src == runDir {
			t.Errorf("forbidden mount source %q in podman create args", m.src)
			continue
		}
		wantRO, ok := wantMounts[m.src]
		if !ok {
			t.Errorf("unexpected mount source %q (dst=%q ro=%t) in podman create args", m.src, m.dst, m.ro)
			continue
		}
		if m.dst != m.src {
			t.Errorf("mount %q mapped to mismatched destination %q", m.src, m.dst)
		}
		if m.ro != wantRO {
			t.Errorf("mount %q ro=%t, want ro=%t", m.src, m.ro, wantRO)
		}
		seen[m.src] = true
	}
	for src := range wantMounts {
		if !seen[src] {
			t.Errorf("required mount %q missing from podman create args: %q", src, args)
		}
	}
}

func hasPilotEnv(args []string, want string) bool {
	for i := 0; i < len(args); i++ {
		if (args[i] == "--env" || args[i] == "-e") && i+1 < len(args) && args[i+1] == want {
			return true
		}
		if args[i] == "--env="+want || args[i] == "-e="+want {
			return true
		}
	}
	return false
}

func checkNoSecretLeak(
	t *testing.T,
	f serveFixture,
	client *http.Client,
	taskID, runID contract.UUID,
	runDir string,
	unitEnvs []map[string]string,
	secret string,
) {
	t.Helper()
	assertAbsent := func(where string, data []byte) {
		t.Helper()
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("OAuth token value leaked into %s", where)
		}
	}
	assertAbsent("podman argv log", readFixtureFile(t, f.path("podman-argv")))
	assertAbsent("daemon log", readFixtureFile(t, f.path("faro.log")))
	assertAbsent("payload log", []byte(readOptional(f.path("payload.log"))))

	for i, env := range unitEnvs {
		for k, v := range env {
			if strings.Contains(k, secret) || strings.Contains(v, secret) || k == "CLAUDE_CODE_OAUTH_TOKEN" {
				t.Errorf("systemd StartTransientUnit[%d] env leaked OAuth credential under %q", i, k)
			}
		}
	}

	fixtureMust(t, filepath.WalkDir(runDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(runDir, path)
		assertAbsent("run dir file "+rel, readFixtureFile(t, path))
		return nil
	}))

	for _, endpoint := range []string{
		"/v1/tasks/" + string(taskID),
		"/v1/stage-runs/" + string(runID),
		"/v1/events",
	} {
		status, body, err := apiRequest(t.Context(), client, http.MethodGet, endpoint, nil)
		fixtureMust(t, err)
		if status != http.StatusOK {
			t.Errorf("GET %s returned HTTP %d", endpoint, status)
		}
		assertAbsent("HTTP "+endpoint, body)
	}

	db, err := store.OpenReader(t.Context(), f.path("data/faro.db"))
	fixtureMust(t, err)
	defer func() { _ = db.Close() }()
	for _, query := range []struct{ name, sql string }{
		{"events", "SELECT payload_json FROM events"},
		{"outbox", "SELECT payload_json FROM outbox"},
		{"stage_runs", "SELECT COALESCE(result_json,'') || ' ' || COALESCE(transcript_path,'') FROM stage_runs"},
	} {
		rows, err := db.QueryContext(t.Context(), query.sql)
		fixtureMust(t, err)
		for rows.Next() {
			var cell string
			fixtureMust(t, rows.Scan(&cell))
			assertAbsent("sqlite "+query.name, []byte(cell))
		}
		fixtureMust(t, rows.Err())
		fixtureMust(t, rows.Close())
	}
}

// Shipped `faro serve` refuses a bad token file of any account, a disabled one
// included, through the runner's own check before binding sockets or touching
// the database, as schema_invalid naming the account and never echoing secret bytes.
// INV-3
func TestServeRefusesBadTokenFile(t *testing.T) {
	const leakCanary = "serve-bad-token-canary-9a4e21b0"
	cases := []struct {
		name    string
		account int
		setup   func(t *testing.T, f serveFixture, tokenFile string)
	}{
		{
			name: "missing",
			setup: func(t *testing.T, _ serveFixture, tokenFile string) {
				fixtureMust(t, os.Remove(tokenFile))
			},
		},
		{
			name: "mode-0644",
			setup: func(t *testing.T, _ serveFixture, tokenFile string) {
				fixtureMust(t, os.Chmod(tokenFile, 0o644))
			},
		},
		{
			name: "symlink",
			setup: func(t *testing.T, f serveFixture, tokenFile string) {
				target := f.path("state/real.token")
				writeFixtureFile(t, target, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\n"))
				fixtureMust(t, os.Remove(tokenFile))
				fixtureMust(t, os.Symlink(target, tokenFile))
			},
		},
		{
			name: "empty",
			setup: func(t *testing.T, _ serveFixture, tokenFile string) {
				writeFixtureFile(t, tokenFile, nil)
			},
		},
		{
			name: "two-lines",
			setup: func(t *testing.T, _ serveFixture, tokenFile string) {
				writeFixtureFile(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN="+leakCanary+"\nCLAUDE_CODE_OAUTH_TOKEN=second\n"))
			},
		},
		{
			name: "disabled-account-missing", account: 1,
			setup: func(t *testing.T, f serveFixture, _ string) {
				f.changePilotConfig(t, func(cfg map[string]any) {
					routing := cfg["routing"].(map[string]any)
					routing["accounts"] = append(routing["accounts"].([]map[string]any), map[string]any{
						"id": "retired", "cli": "subscription", "token_file": f.path("state/retired.token"),
						"max_concurrent": 1, "enabled": false,
					})
				})
			},
		},
	}

	dir := shortTempDir(t)
	bin := faroExecutable(t, dir)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newServeFixture(t)
			tokenFile := f.path("state/account.token")
			tc.setup(t, f, tokenFile)

			cmd := exec.CommandContext(liveContext(t), bin, "serve")
			cmd.Env = f.environment()
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("faro serve accepted bad token file (%s)", tc.name)
			}
			field := fmt.Sprintf("routing.accounts[%d].token_file", tc.account)
			if !strings.Contains(string(out), "schema_invalid") || !strings.Contains(string(out), field) {
				t.Errorf("error output is not schema_invalid naming %s: %s", field, out)
			}
			if strings.Contains(string(out), leakCanary) {
				t.Errorf("error output leaked token value: %s", out)
			}
			if _, statErr := os.Stat(f.path("data/faro.db")); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("faro serve created database despite bad token file: %v", statErr)
			}
			if _, statErr := os.Stat(f.path("api/faro.sock")); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("faro serve bound socket despite bad token file: %v", statErr)
			}
		})
	}
}
