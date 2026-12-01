//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/contract"
)

const (
	testCredential  = "round-2-local-fixture"
	testRoleText    = "Read the role instructions from the pinned commit."
	testSkillText   = "---\nname: fixture-skill\ndescription: Fixture instructions\n---\nRead the pinned skill.\n"
	testSkillTarget = ".claude/skills/fixture-skill"
	testDeployment  = "0193a5d0-0001-7000-8000-00000000fa22"
	testInstance    = "0193a5d0-0001-7000-8000-00000000fa23"
)

func round2Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func round2ShortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "faro-r2-")
	round2Must(t, err)
	t.Cleanup(func() { round2Must(t, os.RemoveAll(dir)) })
	return dir
}

func round2Read(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	round2Must(t, err)
	return data
}

func round2Write(t *testing.T, path string, body []byte) {
	t.Helper()
	round2Must(t, os.MkdirAll(filepath.Dir(path), 0700))
	round2Must(t, os.WriteFile(path, body, 0600))
}

func round2JSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	round2Must(t, err)
	return data
}

func round2Example[T any](t *testing.T, name string) T {
	t.Helper()
	var box struct{ Instance T }
	round2Must(t, json.Unmarshal(round2Read(t, "../../contracts/examples/"+name+".json"), &box))
	return box.Instance
}

func round2Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type serveFixture struct {
	root, configPath, pin, repoCommit string
}

func newServeFixture(t *testing.T) serveFixture {
	t.Helper()
	f := serveFixture{root: round2ShortDir(t)}
	f.configPath = f.path("faro.toml")
	for _, dir := range []string{"bin", "repo", "skills", "types", "state", "account", "data"} {
		round2Must(t, os.Mkdir(f.path(dir), 0700))
	}
	git, err := exec.LookPath("git")
	round2Must(t, err)
	round2Must(t, os.Symlink(git, f.path("bin/git")))
	f.prepareGit(t)
	f.writeConfig(t)
	round2Write(t, f.path("types/research.json"), round2Read(t, "../../config/work-types/research.json"))
	return f
}

func (f serveFixture) path(name string) string { return filepath.Join(f.root, name) }

func (f *serveFixture) prepareGit(t *testing.T) {
	t.Helper()
	repo, skills := f.path("repo"), f.path("skills")
	for _, dir := range []string{repo, skills} {
		round2Git(t, dir, "init", "-b", "main", "--object-format=sha1")
	}
	round2Write(t, f.path("repo/fixture.txt"), []byte("Independent checkout evidence.\n"))
	round2Git(t, repo, "add", ".")
	round2Git(t, repo, "commit", "-qm", "fixture input")
	f.repoCommit = round2Git(t, repo, "rev-parse", "HEAD")
	round2Git(t, repo, "clone", "--bare", "--no-hardlinks", ".", f.path("remote"))
	round2Git(t, repo, "remote", "add", "origin", f.path("remote"))

	manifest := "version: '1'\nid: dev\nstatus: active\ndescription: Synthetic role\ninstructions: [instructions.md]\nskills: [fixture-skill]\n"
	round2Write(t, f.path("skills/roles/dev/role.yaml"), []byte(manifest))
	round2Write(t, f.path("skills/roles/dev/instructions.md"), []byte(testRoleText+"\n"))
	round2Write(t, f.path("skills/skills.yaml"), []byte("version: '1'\nskills:\n  fixture-skill:\n    source: repo:trees/selected\n    target: fixture-skill\n  unused:\n    source: repo:trees/unused\n    target: unused\n"))
	round2Write(t, f.path("skills/trees/selected/SKILL.md"), []byte(testSkillText))
	round2Write(t, f.path("skills/trees/selected/references/details.md"), []byte("Pinned nested reference.\n"))
	round2Write(t, f.path("skills/trees/unused/SKILL.md"), []byte("Unselected skill.\n"))
	round2Git(t, skills, "add", ".")
	round2Git(t, skills, "commit", "-qm", "pinned role and registry")
	f.pin = round2Git(t, skills, "rev-parse", "HEAD")
	round2Git(t, skills, "branch", "selected", f.pin)
	round2Write(t, f.path("skills/roles/dev/instructions.md"), []byte("Instructions from newer HEAD.\n"))
	round2Write(t, f.path("skills/skills.yaml"), []byte("version: '1'\nskills: {}\n"))
	round2Git(t, skills, "commit", "-qam", "change role and registry at HEAD")
	round2Write(t, f.path("skills/trees/selected/SKILL.md"), []byte("Dirty skill from working tree.\n"))
}

func (f serveFixture) writeConfig(t *testing.T) {
	t.Helper()
	c := round2Example[map[string]any](t, "config.example")
	c["server"] = map[string]any{
		"data_dir": f.path("data"), "state_dir": f.path("state"), "lock_file": f.path("state/lock"),
		"unix_socket": f.path("api/faro.sock"), "run_root": f.path("runs"), "workspace_root": f.path("ws"),
		"temp_root": f.path("temp"),
	}
	host := c["hostres"].(map[string]any)
	host["endpoint"] = (&url.URL{Scheme: "unix", Path: f.path("hostres.sock")}).String()
	host["tenant_token_file"], host["sessions_file"] = f.path("state/broker-credential"), f.path("state/sessions.json")
	round2Write(t, f.path("state/broker-credential"), []byte(testHostresToken+"\n"))
	c["agent_skills"] = map[string]any{"path": f.path("skills"), "ref": "selected"}
	c["work_types_dir"] = f.path("types")
	repos := c["repos"].([]any)
	repos[0].(map[string]any)["path"] = f.path("repo")
	repos[0].(map[string]any)["remote"] = f.path("remote")
	c["repos"] = repos[:1]
	c["routing"].(map[string]any)["accounts"].([]any)[0].(map[string]any)["credential_home"] = f.path("account")
	c["clients"].([]any)[0].(map[string]any)["token_sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(testCredential)))
	delete(c["notify"].(map[string]any), "discord")
	c["maintenance"].(map[string]any)["backup_dir"] = f.path("backup")
	var out bytes.Buffer
	round2Must(t, toml.NewEncoder(&out).Encode(round2TOML(c)))
	round2Write(t, f.configPath, out.Bytes())
}

func round2TOML(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if item == nil {
				delete(v, key)
			} else {
				v[key] = round2TOML(item)
			}
		}
	case []any:
		for i, item := range v {
			v[i] = round2TOML(item)
		}
	case float64:
		return int64(v)
	}
	return value
}

// Overlay just the procfs root. The daemon, worker payload, lease comparison,
// podman adapter and all code that parses the kernel's evidence are shipped code.
func buildRound2Faro(t *testing.T, dir string) string {
	t.Helper()
	file, err := filepath.Abs("container_linux.go")
	round2Must(t, err)
	source := string(round2Read(t, file))
	const proc = `os.DirFS("/proc")`
	if strings.Count(source, proc) != 1 {
		t.Fatal("expected one kernel procfs root in the payload; adapt the fixture if the production kernel boundary moved")
	}
	overlaySource := filepath.Join(dir, "container_linux.go")
	round2Write(t, overlaySource, []byte(strings.Replace(source, proc, "os.DirFS("+fmt.Sprintf("%q", filepath.Join(dir, "proc"))+")", 1)))
	overlay := filepath.Join(dir, "overlay.json")
	round2Write(t, overlay, round2JSON(t, map[string]any{"Replace": map[string]string{file: overlaySource}}))
	bin := filepath.Join(dir, "faro")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-overlay", overlay, "-o", bin, ".")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build shipped faro with fixture procfs: %v\n%s", err, out)
	}
	return bin
}

func round2Client(t *testing.T, socket string) *http.Client {
	t.Helper()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 2 * time.Second}
}

func round2Request(ctx context.Context, client *http.Client, method, endpoint string, payload []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://fixture"+endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+testCredential)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

func (f serveFixture) start(t *testing.T, executable string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), executable, "serve")
	cmd.Env = f.environment()
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	log, err := os.Create(f.path("faro.log"))
	round2Must(t, err)
	cmd.Stderr, cmd.Stdout = log, log
	err = cmd.Start()
	round2Must(t, log.Close())
	round2Must(t, err)
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
}

func (f serveFixture) environment() []string {
	return []string{
		"PATH=" + f.path("bin"), "FARO_CONFIG=" + f.configPath,
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + f.path("bus"),
		agentImageEnv + "=" + testImage, modelProxySocketEnv + "=" + f.path("model.sock"),
	}
}

func round2Poll(t *testing.T, name string, probe func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for !probe() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", name)
		case <-ticker.C:
		}
	}
}

func round2Job(t *testing.T, dir string) contract.Job {
	t.Helper()
	type startCommand struct{ Payload struct{ Job contract.Job } }
	job := round2Example[startCommand](t, "command.start-job").Payload.Job
	job.Paths.RunDir = contract.AbsPath(filepath.Join(dir, "run"))
	job.Paths.Workspace = contract.AbsPath(filepath.Join(dir, "workspace"))
	job.Paths.TempRoot = contract.AbsPath(filepath.Join(dir, "tmp"))
	job.Spec.Agent.AccountHome = contract.AbsPath(filepath.Join(dir, "account"))
	job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeNew
	job.Spec.Agent.Session.PreviousTotalCostUSD = nil
	return job
}
