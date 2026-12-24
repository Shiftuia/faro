package step10_test

// An agent.run task's MCP servers reach its Claude turn as the CLI's own MCP config and nothing else, the token
// never in an argv, and nothing of faro's keeps the token once the task has ended.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/contract"
)

const (
	mcpURL   = "http://host.containers.internal:8790/mcp"
	mcpToken = "studio-run-step10-5d2e9b71-bearer"
	// libraryURL is the registry's library entry, a server without a credential.
	libraryURL = "https://library.example.invalid/mcp"
)

// claudeMCPConfig is the part of Claude's --mcp-config file a turn's servers live in.
type claudeMCPConfig struct {
	MCPServers map[string]struct {
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	} `json:"mcpServers"`
}

// turnCalls are the fake Podman's agent turn calls: the execs that run the CLI with a JSON schema.
func turnCalls(t *testing.T, f runFixture) [][]string {
	t.Helper()
	var out [][]string
	for _, call := range f.fake.calls(t) {
		if len(call) > 0 && call[0] == "exec" && slices.Contains(call, "--json-schema") {
			out = append(out, call)
		}
	}
	return out
}

// filesHolding lists every regular file under root that holds secret.
func filesHolding(t *testing.T, root, secret string) []string {
	t.Helper()
	var out []string
	must(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if raw, err := os.ReadFile(path); err == nil && bytes.Contains(raw, []byte(secret)) {
			out = append(out, path)
		}
		return nil
	}))
	return out
}

// AC-2: the turn of an agent.run task naming an MCP registry entry runs Claude with --mcp-config and
// --strict-mcp-config, and pre-approves that server's tools in --allowedTools as mcp__<server>, its one MCP entry, so
// the non-interactive turn can call them; while it runs, that config is an owner-only file holding the task's server alone, as a
// streamable HTTP server with its token as a bearer Authorization header. No podman argv names the token, and
// once the run and its task have ended no file under faro's roots holds it, the config included. A task naming
// none gets no --mcp-config and no mcp__ entry.
func TestAgentRunTurnGetsTheTasksMCPServersAndNoOther(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		t.Run("given", func(t *testing.T) {
			t.Parallel()
			f := preparedRun(t)
			out := runAgentRun(t, f, agentRun{output: validAgentRunOutput(),
				mcpServers: []map[string]any{{"name": "studio-media", "url": mcpURL, "bearer_token": mcpToken}}})
			if r := onlyRun(t, out.detail); r.State != contract.StageRunStateSucceeded {
				t.Fatalf("run %v, want succeeded", ended(out.detail.StageRuns))
			}
			turns := turnCalls(t, f)
			if len(turns) == 0 {
				t.Fatal("no agent turn ran")
			}
			for _, call := range turns {
				if option(call, "--mcp-config") == "" || !slices.Contains(call, "--strict-mcp-config") {
					t.Errorf("turn %q, want --mcp-config with --strict-mcp-config", call)
				}
				allowed := slices.DeleteFunc(toolArgs(call, "--allowedTools"), func(tool string) bool { return !strings.HasPrefix(tool, "mcp__") })
				if !slices.Equal(allowed, []string{"mcp__studio-media"}) {
					t.Errorf("turn pre-approves MCP tools %q, want mcp__studio-media alone: %q", allowed, call)
				}
			}
			for _, call := range f.fake.calls(t) {
				if strings.Contains(strings.Join(call, "\x00"), mcpToken) {
					t.Errorf("podman argv %q holds the token", call)
				}
			}
			snaps := f.fake.mcpConfigs(t)
			if len(snaps) != len(turns) {
				t.Fatalf("%d MCP config snapshots for %d turns", len(snaps), len(turns))
			}
			for _, snap := range snaps {
				if snap.Error != "" || !snap.Mode.IsRegular() || snap.Mode.Perm() != 0o600 {
					t.Fatalf("the turn's --mcp-config %s: mode %v, error %q; want a 0600 regular file", snap.Path, snap.Mode, snap.Error)
				}
				var cfg claudeMCPConfig
				must(t, json.Unmarshal([]byte(snap.Body), &cfg))
				if names := slices.Sorted(maps.Keys(cfg.MCPServers)); !slices.Equal(names, []string{"studio-media"}) {
					t.Fatalf("the config names servers %v, want studio-media alone", names)
				}
				s := cfg.MCPServers["studio-media"]
				if s.Type != "http" || s.URL != mcpURL || s.Headers["Authorization"] != "Bearer "+mcpToken {
					t.Errorf("studio-media config %+v, want type http, the task's url and its bearer token", s)
				}
				if _, err := os.Lstat(snap.Path); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("the MCP config %s outlived its run (%v)", snap.Path, err)
				}
			}
			if task := out.detail.Task; task.State != contract.TaskStateDone {
				t.Fatalf("task %s, want done", task.State)
			}
			root := filepath.Dir(string(out.published.Paths.TempRoot))
			if held := filesHolding(t, root, mcpToken); len(held) != 0 {
				t.Errorf("after the task's end the token is held by %v", held)
			}
		})
		t.Run("absent", func(t *testing.T) {
			t.Parallel()
			f := preparedRun(t)
			out := runAgentRun(t, f, agentRun{output: validAgentRunOutput()})
			if r := onlyRun(t, out.detail); r.State != contract.StageRunStateSucceeded {
				t.Fatalf("run %v, want succeeded", ended(out.detail.StageRuns))
			}
			turns := turnCalls(t, f)
			if len(turns) == 0 {
				t.Fatal("no agent turn ran")
			}
			for _, call := range turns {
				if slices.ContainsFunc(call, func(arg string) bool { return strings.HasPrefix(arg, "--mcp-config") }) {
					t.Errorf("turn %q of a task naming no MCP server has --mcp-config", call)
				}
				for _, tool := range toolArgs(call, "--allowedTools") {
					if strings.HasPrefix(tool, "mcp__") {
						t.Errorf("turn of a task naming no MCP server pre-approves %q", tool)
					}
				}
			}
			if out.published.Spec.Agent.McpServers != nil {
				t.Errorf("job mcp_servers %+v, want none", out.published.Spec.Agent.McpServers)
			}
		})
	})
}

// AC-2: a turn whose server is reached with the account's sign-in has the account's mcp_home mounted read-write at its
// own path as the CLI's config directory, and its --mcp-config names the task's servers alone by url, no header among
// them: the CLI adds the sign-in itself. The home keeps its sign-in after the run. The same account's turn with only a
// client's server neither mounts nor names the home.
func TestAnAccountLoginTurnMountsTheAccountsMCPHome(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		for _, login := range []bool{true, false} {
			t.Run(map[bool]string{true: "account sign-in", false: "client's server"}[login], func(t *testing.T) {
				t.Parallel()
				f := preparedRun(t)
				home := filepath.Join(filepath.Dir(string(f.job.Paths.TempRoot)), "mcp-home")
				mcptest.SignIn(t, home, "elevenlabs", mcptest.ElevenLabsURL)
				servers := []map[string]any{{"name": "studio-media", "url": mcpURL, "bearer_token": mcpToken}}
				if login {
					servers = []map[string]any{{"name": "elevenlabs"}, {"name": "library"}}
				}
				out := runAgentRun(t, f, agentRun{output: validAgentRunOutput(), mcpServers: servers, mcpHome: home})
				if r := onlyRun(t, out.detail); r.State != contract.StageRunStateSucceeded {
					t.Fatalf("run %v, want succeeded", ended(out.detail.StageRuns))
				}
				readOnly, mounted := bindMounts(created(t, f))[home]
				if mounted != login || readOnly {
					t.Errorf("mcp_home mounted %t (read-only %t), want %t read-write", mounted, readOnly, login)
				}
				turns := turnCalls(t, f)
				if len(turns) == 0 {
					t.Fatal("no agent turn ran")
				}
				for _, call := range turns {
					if hasOption(call, "--env", "CLAUDE_CONFIG_DIR="+home) != login {
						t.Errorf("turn %q names the mcp_home as its config directory: want %t", call, login)
					}
				}
				if !login {
					return
				}
				for _, snap := range f.fake.mcpConfigs(t) {
					var cfg claudeMCPConfig
					must(t, json.Unmarshal([]byte(snap.Body), &cfg))
					if names := slices.Sorted(maps.Keys(cfg.MCPServers)); !slices.Equal(names, []string{"elevenlabs", "library"}) {
						t.Fatalf("the config names servers %v, want elevenlabs and library", names)
					}
					for name, url := range map[string]string{"elevenlabs": mcptest.ElevenLabsURL, "library": libraryURL} {
						if s := cfg.MCPServers[name]; s.Type != "http" || s.URL != url || len(s.Headers) != 0 {
							t.Errorf("%s config %+v, want type http at %s without headers", name, s, url)
						}
					}
				}
				if held := filesHolding(t, home, "fixture-refresh"); len(held) != 1 {
					t.Errorf("after the run the sign-in is held by %v, want the home's own file", held)
				}
			})
		}
	})
}
