//go:build realproc

package step10_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
)

// The live gate drives the host's own systemctl, Podman and go, and checks that no agent CLI is on its PATH.
func init() { keepHostPATH = true }

// liveStopGrace is the daemon's limits.stop_grace_s: the unit stop's SIGTERM-to-kill window.
const liveStopGrace = 60 * time.Second

type liveFixture struct {
	root, socket, config string
	image                string
	workType             string
	client               *http.Client
	swapCap              bool
}

func newLiveFixture(t *testing.T, mode, workType string) *liveFixture {
	t.Helper()
	if os.Getenv("FARO_REALPROC") != "1" {
		t.Skip("set FARO_REALPROC=1 on the disposable Linux test account")
	}
	for _, name := range []string{"claude", "agy", "gemini", "codex", "opencode"} {
		if _, err := exec.LookPath(name); !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("realproc requires a disposable test account without %s on PATH", name)
		}
	}
	image := requiredEnv(t, "FARO_REALPROC_IMAGE")
	if name, sum, ok := strings.Cut(image, "@sha256:"); !ok || name == "" || len(sum) != 64 {
		t.Fatal("FARO_REALPROC_IMAGE must name the pre-provisioned synthetic probe image by digest")
	}
	hostres := requiredEnv(t, "FARO_REALPROC_BROKER_SOCKET")
	credential := requiredEnv(t, "FARO_REALPROC_BROKER_CREDENTIAL_FILE")
	version := requiredEnv(t, "FARO_REALPROC_BROKER_VERSION")
	f := &liveFixture{root: shortDir(t), image: image, workType: workType, swapCap: swapCapable(t, version)}
	f.socket, f.config = filepath.Join(f.root, "api", "faro.sock"), filepath.Join(f.root, "config.toml")
	for _, dir := range []string{"api", "data", "state", "runs", "workspaces", "temp", "types", "skills", "repo", "live", "account", "backup"} {
		must(t, os.Mkdir(filepath.Join(f.root, dir), 0700))
	}
	f.prepare(t, mode, hostres, credential)
	f.client = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", f.socket)
		},
		DisableKeepAlives: true,
	}}
	f.serve(t)
	return f
}

func requiredEnv(t *testing.T, name string) string {
	t.Helper()
	if v := os.Getenv(name); v != "" {
		return v
	}
	t.Fatalf("FARO_REALPROC=1 requires %s", name)
	return ""
}

func swapCapable(t *testing.T, version string) bool {
	t.Helper()
	parts := strings.Split(strings.TrimPrefix(version, "v"), ".")
	if len(parts) != 3 {
		t.Fatal("FARO_REALPROC_BROKER_VERSION must be an installed release such as v0.8.0")
	}
	major, err := strconv.Atoi(parts[0])
	must(t, err)
	minor, err := strconv.Atoi(parts[1])
	must(t, err)
	_, err = strconv.Atoi(parts[2])
	must(t, err)
	return major > 0 || minor >= 8
}

func (f *liveFixture) prepare(t *testing.T, mode, hostres, credential string) {
	t.Helper()
	// The listener is reachable from the host. The probe may only try its own loopback.
	loopback, err := net.Listen("tcp4", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { must(t, loopback.Close()) })
	_, port, err := net.SplitHostPort(loopback.Addr().String())
	must(t, err)
	hostCanary := filepath.Join(f.root, "host-canary")
	must(t, os.WriteFile(hostCanary, []byte("fixture canary"), 0600))
	denied := []string{hostCanary, f.socket, hostres, "/var/run/docker.sock", "/run/podman/podman.sock",
		filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "docker.sock"),
		filepath.Join("/run/user", strconv.Itoa(os.Getuid()), "podman", "podman.sock"),
		filepath.Join(f.root, "repo"), filepath.Join(f.root, "remote"), filepath.Join(f.root, "live"),
		filepath.Join(f.root, "skills"), filepath.Join(f.root, "data")}
	if home, err := os.UserHomeDir(); err == nil {
		denied = append(denied, home, filepath.Join(home, ".ssh"), filepath.Join(home, "dev"))
	}
	f.prepareRepos(t, denied, mode, port)
	f.prepareDeclaration(t)
	f.writeConfig(t, hostres, credential)
}

func (f *liveFixture) prepareRepos(t *testing.T, denied []string, mode, port string) {
	t.Helper()
	repo, skills := filepath.Join(f.root, "repo"), filepath.Join(f.root, "skills")
	for _, path := range []string{repo, skills} {
		git(t, path, "init", "-b", "main", "--object-format=sha1")
	}
	probe := map[string]any{"mode": mode, "host_port": port, "forbidden": denied}
	writeJSON(t, filepath.Join(repo, "probe.json"), probe)
	if f.workType == "agent.run" {
		dir := filepath.Join(f.root, "client", "episode")
		must(t, os.MkdirAll(dir, 0700))
		writeJSON(t, filepath.Join(dir, "probe.json"), probe)
	}
	if f.workType == "dev.repo" {
		body := strings.Replace(devContract(devTable("agent", "[]", "128")), `"fixture"`, `"hostres"`, 1)
		must(t, os.WriteFile(filepath.Join(repo, "faro-contract.toml"), []byte(body), 0600))
	}
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "synthetic container probe")
	remote := filepath.Join(f.root, "remote")
	git(t, repo, "clone", "--bare", "--no-hardlinks", ".", remote)
	git(t, repo, "remote", "add", "origin", remote)
	var decl contract.WorkType
	must(t, json.Unmarshal(shipped.WorkType(t, f.workType), &decl))
	for _, stage := range decl.Stages {
		if stage.Agent == nil {
			continue
		}
		id := string(stage.Agent.Role)
		role := filepath.Join(skills, "roles", id)
		must(t, os.MkdirAll(role, 0700))
		manifest := skillstest.Manifest(id, skillstest.Bridge(stage.Agent.Permissions, decl.Name))
		must(t, os.WriteFile(filepath.Join(role, "role.yaml"), []byte(manifest), 0600))
		must(t, os.WriteFile(filepath.Join(role, "instructions.md"), []byte("Run the synthetic probe."), 0600))
	}
	git(t, skills, "add", ".")
	git(t, skills, "commit", "-qm", "fixture role")
	// faro's agent-skills clone follows its origin's main, as the host's does.
	skillsRemote := filepath.Join(f.root, "skills-remote")
	git(t, skills, "clone", "--bare", "--no-hardlinks", ".", skillsRemote)
	git(t, skills, "remote", "add", "origin", skillsRemote)
	git(t, skills, "fetch", "-q", "origin")
}

func (f *liveFixture) prepareDeclaration(t *testing.T) {
	t.Helper()
	var decl map[string]any
	must(t, json.Unmarshal(shipped.WorkType(t, f.workType), &decl))
	if f.workType == "research" {
		decl["stages"].([]any)[0].(map[string]any)["capacity"] = "light"
	}
	writeJSON(t, filepath.Join(f.root, "types", f.workType+".json"), decl)
	shipped.WriteWorkTypes(t, filepath.Join(f.root, "types"), shipped.SchemasOf(t, f.workType))
}

func (f *liveFixture) writeConfig(t *testing.T, hostres, credential string) {
	t.Helper()
	cfg := example[map[string]any](t, "config.example")
	cfg["broker"] = "hostres"
	join := func(s string) string { return filepath.Join(f.root, s) }
	cfg["server"] = map[string]any{
		"data_dir": join("data"), "state_dir": join("state"), "run_root": join("runs"),
		"workspace_root": join("workspaces"), "temp_root": join("temp"),
		"unix_socket": f.socket, "lock_file": join("state/faro.lock"),
	}
	host := cfg["hostres"].(map[string]any)
	host["endpoint"] = (&url.URL{Scheme: "unix", Path: hostres}).String()
	host["tenant_token_file"], host["sessions_file"] = credential, join("state/sessions.json")
	cfg["agent_skills"] = map[string]any{"path": join("skills"), "ref": "main"}
	cfg["work_types_dir"] = join("types")
	cfg["images"] = map[string]any{"agent": map[string]any{"ref": f.image}}
	repos := cfg["repos"].([]any)
	repo := repos[0].(map[string]any)
	repo["path"], repo["remote"], repo["live_path"] = join("repo"), join("remote"), join("live")
	cfg["repos"] = repos[:1]
	if f.workType == "agent.run" || f.workType == "dev.repo" {
		// Neither first turn harvests a repo. Both declarations include rw stages.
		cfg["harvest"] = map[string]any{"gitleaks": "/bin/false"}
		cfg["git"] = map[string]any{"credential_helper": "/bin/false", "author": map[string]any{"name": faroAuthor.Name, "email": faroAuthor.Email}}
	}
	switch f.workType {
	case "agent.run":
		cfg["owner"] = map[string]any{"actor": "reviewer"}
		cfg["workdir_roots"] = []any{map[string]any{"client": "faro-cli", "root": join("client")}}
		cfg["roles"].(map[string]any)["rw_allowed"] = []any{"agent-run"}
	case "dev.repo":
		git(t, f.root, "clone", "--no-hardlinks", "remote", "live")
		capacity := cfg["capacity"].(map[string]any)
		capacity["agent-build"], capacity["check"] = capacity["agent"], capacity["agent"]
	}
	routing := cfg["routing"].(map[string]any)
	tokenFile := join("state/account.token")
	must(t, os.WriteFile(tokenFile, []byte("CLAUDE_CODE_OAUTH_TOKEN=step10-probe-placeholder\n"), 0600))
	routing["accounts"].([]any)[0].(map[string]any)["token_file"] = tokenFile
	limits := cfg["limits"].(map[string]any)
	limits["stall_s"], limits["exit_grace_s"], limits["stop_grace_s"] = 90, 30, int(liveStopGrace/time.Second)
	cfg["maintenance"].(map[string]any)["backup_dir"] = join("backup")
	delete(cfg["notify"].(map[string]any), "discord")
	delete(cfg["notify"].(map[string]any), "target")
	var data bytes.Buffer
	must(t, toml.NewEncoder(&data).Encode(tomlConfig(cfg)))
	must(t, os.WriteFile(f.config, data.Bytes(), 0600))
}

func tomlConfig(value any) any {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			if child == nil {
				delete(item, key)
			} else {
				item[key] = tomlConfig(child)
			}
		}
	case []any:
		for i, child := range item {
			item[i] = tomlConfig(child)
		}
	case float64:
		return int64(item)
	}
	return value
}

func (f *liveFixture) serve(t *testing.T) {
	t.Helper()
	binary := filepath.Join(f.root, "faro")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./cmd/faro")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "GOPROXY=off", "CGO_ENABLED=0", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build production Faro: %v\n%s", err, out)
	}
	daemon := exec.Command(binary, "serve")
	daemon.Env = append(os.Environ(), "FARO_CONFIG="+f.config)
	must(t, daemon.Start())
	done := make(chan error, 1)
	go func() { done <- daemon.Wait() }()
	exited := false
	t.Cleanup(func() {
		if exited {
			return
		}
		_ = daemon.Process.Signal(syscall.SIGTERM)
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("production Faro shutdown: %v", err)
			}
		case <-time.After(livewait.Bound(t)):
			_ = daemon.Process.Kill()
			err := <-done
			t.Errorf("production Faro did not shut down within %s, forced exit: %v", livewait.Bound(t), err)
		}
	})
	livewait.Until(t, "production API to bind", func() bool {
		select {
		case err := <-done:
			exited = true
			t.Fatalf("production Faro exited before serving: %v", err)
		default:
		}
		ctx, cancel := context.WithTimeout(t.Context(), livewait.Bound(t))
		defer cancel()
		res, err := f.exchange(ctx, http.MethodGet, "/v1/queue", nil)
		if err != nil {
			return false
		}
		defer func() { _ = res.Body.Close() }()
		return res.StatusCode == http.StatusOK
	})
}

func (f *liveFixture) exchange(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://faro"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.Body == nil {
		return nil, errors.New("Faro response has no body")
	}
	return res, nil
}
