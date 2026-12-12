//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/contract"
)

const (
	testCredential  = "round-2-local-fixture"
	testOAuthToken  = "round-2-synthetic-oauth-token"
	testCharterText = "Shared charter from the pinned commit."
	testRoleText    = "Read the role instructions from the pinned commit."
	testDeployment  = "0193a5d0-0001-7000-8000-00000000fa22"
	testInstance    = "0193a5d0-0001-7000-8000-00000000fa23"
)

type fixtureSkill struct {
	id     string
	source string
	target string
}

// testResearchSkills mirrors the real agent-skills research role skill list and
// nested registry target so the composition gate catches registry format mismatches.
var testResearchSkills = []fixtureSkill{
	{"codebase-inspection", "cli/software-development/codebase-inspection", "software-development/codebase-inspection"},
}

// testUnselectedRepoSkills are additional repo-sourced skills present in the
// real agent-skills registry that the research role does not select.
var testUnselectedRepoSkills = []fixtureSkill{
	{"host-configuration-ownership", "shared/self-hosted/host-configuration-ownership", "self-hosted/host-configuration-ownership"},
	{"github", "cli/software-development/github", "software-development/github"},
	{"dima-second-brain", "shared/note-taking/dima-second-brain", "note-taking/dima-second-brain"},
	{"hyperframes", "vendor/hyperframes", "hyperframes"},
}

func fixtureSkillBody(id, tag string) string {
	return fmt.Sprintf("---\nname: %s\ndescription: Fixture skill (%s)\n---\nRead the %s skill %s.\n", id, tag, tag, id)
}

func round2Must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func round2ShortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "faro-r2-")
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

// round2ResearchDone is a research result that fits faro/result.research.v2 and routes done.
func round2ResearchDone(t *testing.T) map[string]any {
	t.Helper()
	var body map[string]any
	round2Must(t, json.Unmarshal([]byte(`{
		"status": "done",
		"title": "hostres reclaim after restart",
		"summary": "Reclaim runs in two phases. Leases survive a daemon restart.",
		"document_md": "# Reclaim\n\n1. Phase A ...",
		"sources": [{"kind": "repo_path", "ref": "docs/adr/0001-hostres-architecture.md", "note": "§8"}],
		"findings": [{"finding": "No grant before phase B commits.", "evidence": "§8", "confidence": "high"}],
		"open_questions": [],
		"question": null
	}`), &body))
	return body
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
	// The private bus stands in for systemd and never runs the broker executable.
	pilotExecutable(t, f.path("bin/hostres"), "#!/bin/sh\nexit 97\n")
	f.prepareGit(t)
	f.writeConfig(t)
	round2Write(t, f.path("types/research.json"), round2Read(t, "../../config/work-types/research.json"))
	round2Must(t, os.MkdirAll(f.path("types/schemas"), 0o700))
	round2Write(t, f.path("types/schemas/result.research.v2.json"),
		round2Read(t, "../../config/work-types/schemas/result.research.v2.json"))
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

	writeProductionSkillsTree(t, skills, testCharterText, testRoleText, "pinned")
	round2Git(t, skills, "add", ".")
	round2Git(t, skills, "commit", "-qm", "pinned role and registry")
	f.pin = round2Git(t, skills, "rev-parse", "HEAD")
	round2Git(t, skills, "branch", "selected", f.pin)
	round2Write(t, f.path("skills/roles/research/instructions.md"), []byte("Instructions from newer HEAD.\n"))
	round2Write(t, f.path("skills/skills.yaml"), []byte("version: '1'\nskills: {}\n"))
	round2Git(t, skills, "commit", "-qam", "change role and registry at HEAD")
	round2Write(t, f.path("skills/cli/software-development/codebase-inspection/SKILL.md"), []byte("Dirty skill from working tree.\n"))
}

func writeProductionSkillsTree(t *testing.T, skillsDir, charterText, roleText, tag string) {
	t.Helper()
	var roleYAML strings.Builder
	roleYAML.WriteString("version: \"1\"\nid: research\nstatus: active\ndescription: \"Read-only research role for Faro research tasks: answers a scoped question about code, docs or systems inside the container, every claim cited, nothing installed or edited.\"\ninstructions:\n  - ../shared/charter.md\n  - instructions.md\nskills:\n")
	var registryYAML strings.Builder
	registryYAML.WriteString("version: \"1\"\nskills:\n")
	registryYAML.WriteString("  airtable:\n    source: bundled:randy/productivity/airtable\n    target: productivity/airtable\n")
	for _, s := range testResearchSkills {
		fmt.Fprintf(&roleYAML, "  - %s\n", s.id)
		fmt.Fprintf(&registryYAML, "  %s:\n    source: repo:%s\n    target: %s\n", s.id, s.source, s.target)
		round2Write(t, filepath.Join(skillsDir, s.source, "SKILL.md"), []byte(fixtureSkillBody(s.id, tag)))
		if s.id == "codebase-inspection" {
			round2Write(t, filepath.Join(skillsDir, s.source, "references", "details.md"), []byte("Pinned nested reference ("+tag+").\n"))
			round2Write(t, filepath.Join(skillsDir, s.source, "scripts", "helper.sh"), []byte("#!/bin/sh\necho "+tag+"\n"))
		}
	}
	for _, s := range testUnselectedRepoSkills {
		fmt.Fprintf(&registryYAML, "  %s:\n    source: repo:%s\n    target: %s\n", s.id, s.source, s.target)
		round2Write(t, filepath.Join(skillsDir, s.source, "SKILL.md"), []byte("Unselected skill "+s.id+".\n"))
	}
	round2Write(t, filepath.Join(skillsDir, "roles", "shared", "charter.md"), []byte(charterText+"\n"))
	round2Write(t, filepath.Join(skillsDir, "roles", "research", "role.yaml"), []byte(roleYAML.String()))
	round2Write(t, filepath.Join(skillsDir, "roles", "research", "instructions.md"), []byte(roleText+"\n"))
	round2Write(t, filepath.Join(skillsDir, "skills.yaml"), []byte(registryYAML.String()))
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
	// research v3's deliver stage needs a configured second-brain repo too,
	// or serve refuses its deliver_repo at startup; its remote goes unused
	// here since no test in this fixture exercises delivery. Its path stays
	// inside the fixture: serve reconciles worker pins in every configured
	// clone, and the example's path is the host's real clone.
	repos := c["repos"].([]any)
	repos[0].(map[string]any)["path"] = f.path("repo")
	repos[0].(map[string]any)["remote"] = f.path("remote")
	repos[1].(map[string]any)["path"] = f.path("second-brain")
	c["repos"] = repos[:2]
	tokenFile := f.path("state/account.token")
	round2Write(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN="+testOAuthToken+"\n"))
	c["routing"].(map[string]any)["accounts"].([]any)[0].(map[string]any)["token_file"] = tokenFile
	c["clients"].([]any)[0].(map[string]any)["token_sha256"] = fmt.Sprintf("%x", sha256.Sum256([]byte(testCredential)))
	delete(c["notify"].(map[string]any), "discord")
	delete(c["notify"].(map[string]any), "target")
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

// round2Alias is the name a copy of this test executable runs as: TestMain then runs the shipped main with the
// procfs root beside it, so every fixture gets its own daemon process and payload without a build or link per case.
const round2Alias = "faro"

func TestMain(m *testing.M) {
	if self, err := os.Executable(); err == nil && filepath.Base(self) == round2Alias {
		procRoot = filepath.Join(filepath.Dir(self), "proc")
		main()
		os.Exit(0)
	}
	code := m.Run()
	if shared.dir != "" {
		_ = os.RemoveAll(shared.dir)
	}
	os.Exit(code)
}

// shared is the one copy of this test executable every fixture links to, so a case costs a hard link and not a build.
var shared struct {
	once sync.Once
	dir  string
	err  error
}

// buildRound2Faro puts the shipped binary at dir/faro with dir/proc as its procfs: the daemon, worker payload,
// lease comparison, podman adapter and all code that parses the kernel's evidence are shipped code, reached
// through TestMain in this test executable under another name. A hard link keeps the name the executable runs as
// distinct per fixture; a copy stands in when TMPDIR spans filesystems.
func buildRound2Faro(t *testing.T, dir string) string {
	t.Helper()
	shared.once.Do(func() {
		self, err := os.Executable()
		if err != nil {
			shared.err = err
			return
		}
		src, err := os.Open(self)
		if err != nil {
			shared.err = err
			return
		}
		defer func() { _ = src.Close() }()
		if shared.dir, shared.err = os.MkdirTemp("", "faro-r2-bin-"); shared.err != nil {
			return
		}
		dst, err := os.OpenFile(filepath.Join(shared.dir, round2Alias), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
		if err != nil {
			shared.err = err
			return
		}
		_, err = io.Copy(dst, src)
		shared.err = errors.Join(err, dst.Close())
	})
	round2Must(t, shared.err)
	bin := filepath.Join(dir, round2Alias)
	if err := os.Link(filepath.Join(shared.dir, round2Alias), bin); err != nil {
		src, err := os.Open(filepath.Join(shared.dir, round2Alias))
		round2Must(t, err)
		defer func() { _ = src.Close() }()
		dst, err := os.OpenFile(bin, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
		round2Must(t, err)
		_, err = io.Copy(dst, src)
		round2Must(t, errors.Join(err, dst.Close()))
	}
	return bin
}

func round2Client(t *testing.T, socket string) *http.Client {
	t.Helper()
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: liveWait(t)}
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

func (f serveFixture) start(t *testing.T, executable string) func() {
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
	stop := func() {
		select {
		case <-done:
			return
		default:
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		// A kill only frees a daemon that ignores SIGTERM; killing a slow
		// graceful stop would leave its run dirs half torn down.
		select {
		case <-done:
		case <-time.After(liveWait(t)):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	t.Cleanup(stop)
	return stop
}

func (f serveFixture) environment() []string {
	return []string{
		"PATH=" + f.path("bin"), "FARO_CONFIG=" + f.configPath, "TMPDIR=" + os.TempDir(),
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + f.path("bus"),
	}
}

func round2Job(t *testing.T, dir string) contract.Job {
	t.Helper()
	type startCommand struct{ Payload struct{ Job contract.Job } }
	job := round2Example[startCommand](t, "command.start-job").Payload.Job
	job.Paths.RunDir = contract.AbsPath(filepath.Join(dir, "run"))
	job.Paths.Workspace = contract.AbsPath(filepath.Join(dir, "workspace"))
	job.Paths.TempRoot = contract.AbsPath(filepath.Join(dir, "tmp"))
	tokenFile := filepath.Join(dir, "account.token")
	round2Write(t, tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN="+testOAuthToken+"\n"))
	round2Must(t, os.MkdirAll(filepath.Join(string(job.Paths.RunDir), "cli", "skills"), 0o700))
	job.Spec.Agent.TokenFile = contract.AbsPath(tokenFile)
	job.Spec.Agent.Session.Mode = contract.AgentSpecSessionModeNew
	job.Spec.Agent.Session.PreviousTotalCostUSD = nil
	return job
}
