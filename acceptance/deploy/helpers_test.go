package deploy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
)

type document = map[string]any

// goImage is the minimal config's [images.go] ref; a fake podman reports the ref in bin/missing as absent.
const goImage = "localhost/faro-toolchain-go@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

var faroBinary string

func TestMain(m *testing.M) {
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) int {
	dir, err := os.MkdirTemp("", "faro-deploy-build-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	faroBinary = filepath.Join(dir, "faro")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-o", faroBinary, "./cmd/faro")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "build faro: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

// fixture is one host as a deployer sees it: a state dir and nothing under it, the shipped declarations, an
// agent-skills repo with both shipped roles at one pin, the owner's clone of each repo, the secret files, and a bin
// dir holding git, a fake podman and a fake hostres. cfg is testdata/minimal.toml for that host.
type fixture struct {
	root, state, bin, path string
	cfg                    document
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	// A short root keeps the default socket path under the Unix limit.
	root, err := os.MkdirTemp("", "faro-dp-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	root, err = filepath.EvalSymlinks(root)
	must(t, err)
	f := &fixture{root: root, state: filepath.Join(root, "state"), bin: filepath.Join(root, "bin"),
		path: filepath.Join(root, "config.toml")}
	for _, dir := range []string{"state", "bin", "skills", "repos/faro", "repos/second-brain", "live/faro", "live/second-brain"} {
		must(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	for _, id := range []string{"faro", "second-brain"} {
		git(t, filepath.Join(root, "live", id), "init", "-q")
	}
	pin := f.skills(t)
	put(t, filepath.Join(root, "secrets.env"), "CLAUDE_CODE_OAUTH_TOKEN=deploy-fixture-token\n")
	put(t, filepath.Join(root, "tenant.token"), "deploy-fixture-tenant\n")
	put(t, filepath.Join(root, "discord.url"), "http://127.0.0.1:9/faro\n")
	gitPath, err := exec.LookPath("git")
	must(t, err)
	gitPath, err = filepath.Abs(gitPath)
	must(t, err)
	must(t, os.Symlink(gitPath, filepath.Join(f.bin, "git")))
	executable(t, filepath.Join(f.bin, "hostres"), "#!/bin/sh\nexit 97\n")
	executable(t, filepath.Join(f.bin, "podman"), "#!/bin/sh\n"+
		"[ \"$1 $2\" = \"image exists\" ] || exit 125\n"+
		"missing=\n[ -f '"+f.bin+"/missing' ] && read -r missing < '"+f.bin+"/missing'\n"+
		"[ \"$3\" = \"$missing\" ] && exit 1\nexit 0\n")
	f.cfg = f.decode(t, "testdata/minimal.toml", pin)
	f.write(t, f.cfg)
	return f
}

// skills commits every role a shipped work type names to a fresh agent-skills repo and returns the pin.
func (f *fixture) skills(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(f.root, "skills")
	git(t, repo, "init", "-q", "--object-format=sha1")
	for role, bridge := range shippedRoles(t) {
		dir := filepath.Join(repo, "roles", role)
		must(t, os.MkdirAll(dir, 0o700))
		put(t, filepath.Join(dir, "role.yaml"), skillstest.Manifest(role, bridge))
		put(t, filepath.Join(dir, "instructions.md"), "A fixture role; it never runs.\n")
	}
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "roles")
	return git(t, repo, "rev-parse", "HEAD")
}

// shippedRoles are the role bridges the shipped declarations' agent stages imply: a role serves every work
// type naming it, its ceiling holds ro and every permission its stages ask for.
func shippedRoles(t *testing.T) map[string]contract.RoleBridge {
	t.Helper()
	opus := &contract.Candidate{CLI: "subscription", Model: "opus", Effort: "high"}
	roles := map[string]contract.RoleBridge{}
	for file, raw := range shipped.AllWorkTypes(t) {
		if strings.Contains(file, "/") {
			continue // a result schema
		}
		var d struct {
			Stages []struct {
				Agent *struct {
					Role        string                `json:"role"`
					Permissions []contract.Permission `json:"permissions"`
				} `json:"agent"`
			} `json:"stages"`
		}
		must(t, json.Unmarshal(raw, &d))
		for _, s := range d.Stages {
			if s.Agent == nil {
				continue
			}
			b, ok := roles[s.Agent.Role]
			if !ok {
				b = skillstest.RO()
				b.DefaultModel = opus
			}
			if !slices.Contains(b.WorkTypes, contract.Key(strings.TrimSuffix(file, ".json"))) {
				b.WorkTypes = append(b.WorkTypes, contract.Key(strings.TrimSuffix(file, ".json")))
			}
			for _, p := range s.Agent.Permissions {
				if !slices.Contains(b.PermissionCeiling, p) {
					b.PermissionCeiling = append(b.PermissionCeiling, p)
				}
			}
			roles[s.Agent.Role] = b
		}
	}
	if len(roles) == 0 {
		t.Fatal("no shipped declaration names a role")
	}
	return roles
}

// decode reads a testdata config for this host.
func (f *fixture) decode(t *testing.T, name, pin string) document {
	t.Helper()
	raw, err := os.ReadFile(name)
	must(t, err)
	text := strings.NewReplacer("@ROOT@", f.root, "@WORK_TYPES@", shipped.WorkTypesDir(t), "@PIN@", pin).Replace(string(raw))
	var doc document
	_, err = toml.Decode(text, &doc)
	must(t, err)
	return doc
}

func (f *fixture) pin() string {
	return f.cfg["agent_skills"].(document)["ref"].(string)
}

func (f *fixture) write(t *testing.T, cfg document) {
	t.Helper()
	var buf bytes.Buffer
	must(t, toml.NewEncoder(&buf).Encode(cfg))
	put(t, f.path, buf.String())
}

// load writes cfg as this host's config file and loads it as faro serve does.
func (f *fixture) load(t *testing.T, cfg document) contract.Config {
	t.Helper()
	f.write(t, cfg)
	loaded, err := config.Load(f.path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return loaded
}

// command is the built faro with this host's PATH and config and no user bus.
func (f *fixture) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, faroBinary, args...)
	cmd.Dir = f.root
	cmd.Env = []string{"PATH=" + f.bin, "HOME=" + f.root, "FARO_CONFIG=" + f.path, "TMPDIR=" + os.TempDir(),
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(f.root, "no-user-bus.sock")}
	cmd.WaitDelay = time.Second
	return cmd
}

// run runs command to its end and returns its output and exit code.
func (f *fixture) run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := f.command(livewait.Context(t), args...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		code = exit.ExitCode()
	default:
		t.Fatalf("faro %v: %v\n%s%s", args, err, out.String(), errOut.String())
	}
	return out.String(), errOut.String(), code
}

// stateEntries lists what the state dir holds.
func (f *fixture) stateEntries(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.state)
	must(t, err)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// table is cfg's sub-table name, made when cfg has none.
func table(cfg document, name string) document {
	if sub, ok := cfg[name].(document); ok {
		return sub
	}
	sub := document{}
	cfg[name] = sub
	return sub
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Faro Acceptance",
		"-c", "user.email=faro@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func put(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(text), 0o600))
}

func executable(t *testing.T, path, script string) {
	t.Helper()
	must(t, fakebin.Write(path, []byte(script), 0o700))
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
