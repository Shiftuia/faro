package agentrun_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
)

// Task 47613: an agent.run task may name MCP servers (task-spec.v1 mcp_servers, job.v1 agent.mcp_servers, as
// committed). The tests compile against one engine method and one worker function:
//
//	// SetMCPCLIs names the CLIs whose runner gives a turn the MCP servers its job names; intake refuses a task
//	// naming mcp_servers unless every candidate route of its execute stage is on one of them, none until it is
//	// called. The composition root sets it from the runner registry, as it does SetProbedCLIs.
//	func (e *Engine) SetMCPCLIs(clis []contract.CLI)
//	// MCPCLIs are the CLIs of runners that give a turn MCP servers (Claude's; not agy's).
//	func MCPCLIs(runners map[contract.CLI]Runner) []contract.CLI
//
// Intake writes each token to an owner-only 0600 file holding the token alone, which the job names as token_file,
// and removes it when the task ends, in the end's own commit; it lives under one of the configured roots, where is
// the implementer's. Step10
// pins the Claude turn (TestAgentRunTurnGetsTheTasksMCPServersAndNoOther): its --mcp-config is a host path the
// container sees at its own path, under the run's CLI directory.

// The client's MCP server: a studio endpoint on the host, reached from the agent container over Podman's default
// network, and its per-run bearer token, a value no record of faro's may hold.
const (
	studioURL   = "http://host.containers.internal:8790/mcp"
	studioToken = "studio-run-7f3a9c-c41b8e2d-bearer"
)

func studio() object {
	return object{"name": "studio", "url": studioURL, "bearer_token": studioToken}
}

// withMCP is s naming servers as its mcp_servers.
func withMCP(s object, servers ...object) object {
	list := make([]any, 0, len(servers))
	for _, server := range servers {
		list = append(list, server)
	}
	s["mcp_servers"] = list
	return s
}

// mcpCLIs are the CLIs whose runner gives a turn MCP servers in these fixtures: Claude's alone.
var mcpCLIs = []contract.CLI{contract.CLISubscription}

// newMCPFixture is newFixtureOn whose engine knows mcpCLIs as the CLIs that take MCP servers.
func newMCPFixture(t *testing.T, roles *skillstest.Roles, edit func(*contract.Config)) *fixture {
	t.Helper()
	f := newFixtureOn(t, "held", roles, edit)
	f.e.SetMCPCLIs(mcpCLIs)
	return f
}

// jobMCPServers is the task's start job's agent.mcp_servers as raw JSON, "absent" when it has none.
func (f *fixture) jobMCPServers(task contract.UUID) string {
	f.t.Helper()
	return scalar[string](f.t, f.peer, `SELECT COALESCE(json_extract(o.payload_json,'$.job.spec.agent.mcp_servers'),'absent')
		FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id WHERE r.task_id=? AND o.kind='start_job'`, task)
}

// tokenFile is the token_file the task's start job names for its one MCP server.
func (f *fixture) tokenFile(task contract.UUID) string {
	f.t.Helper()
	var servers []struct {
		TokenFile string `json:"token_file"`
	}
	raw := f.jobMCPServers(task)
	if raw == "absent" {
		f.t.Fatal("the start job names no mcp_servers")
	}
	must(f.t, json.Unmarshal([]byte(raw), &servers))
	if len(servers) != 1 {
		f.t.Fatalf("job mcp_servers %+v, want one", servers)
	}
	return servers[0].TokenFile
}

// get reads path through the read API as the owner, expecting 200, and returns the body.
func (f *fixture) get(path string) []byte {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer "+ownerToken)
	w := httptest.NewRecorder()
	f.read.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		f.t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

// holdersOfToken lists what holds the studio token: a file under the fixture's directory (the database, its WAL
// and shared memory, the run, workspace and temp roots), or one of the reads the owner, the UI and `faro task show`
// see.
func (f *fixture) holdersOfToken(task contract.UUID) []string {
	f.t.Helper()
	var out []string
	must(f.t, filepath.WalkDir(filepath.Dir(f.dbPath), func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if raw, err := os.ReadFile(path); err == nil && bytes.Contains(raw, []byte(studioToken)) {
			out = append(out, path)
		}
		return nil
	}))
	for _, path := range []string{"/v1/tasks/" + string(task), "/v1/tasks", "/v1/events", "/v1/queue"} {
		if bytes.Contains(f.get(path), []byte(studioToken)) {
			out = append(out, "GET "+path)
		}
	}
	return out
}

// captureLogs sends every log record at any level to a buffer until the test ends.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// AC-1, AC-2: an agent.run task naming an MCP server gets its start job's agent.mcp_servers with the server's
// name and url and a token_file, an owner-only 0600 file holding the token alone; the job never carries the
// token itself. A task naming none has no mcp_servers in its job.
func TestAgentRunMCPServersReachTheJobByTokenFile(t *testing.T) {
	f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	task := f.created(clientAToken, withMCP(spec("mcp-job"), studio()))
	must(t, f.e.Schedule(t.Context()))
	raw := f.jobMCPServers(task)
	if raw == "absent" {
		t.Fatal("the start job names no mcp_servers")
	}
	var servers []object
	must(t, json.Unmarshal([]byte(raw), &servers))
	if len(servers) != 1 || servers[0]["name"] != "studio" || servers[0]["url"] != studioURL {
		t.Fatalf("job mcp_servers %s, want the studio server alone", raw)
	}
	if _, ok := servers[0]["bearer_token"]; ok || strings.Contains(raw, studioToken) {
		t.Fatalf("job mcp_servers %s carries the token by value", raw)
	}
	path := f.tokenFile(task)
	if !filepath.IsAbs(path) {
		t.Fatalf("token_file %q is not absolute", path)
	}
	info, err := os.Lstat(path)
	must(t, err)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("token_file mode %v, want a regular 0600 file", info.Mode())
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != studioToken {
		t.Errorf("token_file holds %q (%v), want the token alone", got, err)
	}
	want(t, "payloads holding the token", f.count("SELECT 1 FROM outbox WHERE instr(payload_json, ?) > 0", studioToken), 0)

	g := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	plain := g.created(clientAToken, spec("no-mcp"))
	must(t, g.e.Schedule(t.Context()))
	want(t, "job mcp_servers of a task naming none", g.jobMCPServers(plain), "absent")
}

// AC-2: the token is a secret. After intake one file holds it, the token file; no database file, log line, other
// file under faro's roots or read (task show, the task list, events, the queue, the result) does, and the task's
// reads show the server's name and url with the token redacted. Once the task ends, succeeded, failed or
// cancelled while queued, the token file is gone and nothing of faro's holds the token.
func TestMCPTokenIsRedactedEverywhereAndGoneWhenTheTaskEnds(t *testing.T) {
	ends := []struct {
		name  string
		state string
		end   func(f *fixture, task contract.UUID)
	}{
		{"succeeded", "done/succeeded", func(f *fixture, task contract.UUID) { f.finish(f.claim(task), done(validOutput())) }},
		{"failed", "done/failed", func(f *fixture, task contract.UUID) {
			f.fail(f.claim(task), "invalid_output", nil, object{"path": "/output", "keyword": "required"})
		}},
		{"cancelled", "cancelled/cancelled", func(f *fixture, task contract.UUID) {
			f.cancel(clientAToken, task, "cancel-mcp", http.StatusOK)
		}},
	}
	for _, end := range ends {
		t.Run(end.name, func(t *testing.T) {
			logs := captureLogs(t)
			f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
			reply := f.submit(clientAToken, withMCP(spec("mcp-secret"), studio()), http.StatusCreated)
			if strings.Contains(string(encoded(t, reply)), studioToken) {
				t.Fatalf("the intake answer holds the token: %v", reply)
			}
			task := contract.UUID(reply["task_id"].(string))
			held := f.holdersOfToken(task)
			if len(held) != 1 || strings.HasPrefix(held[0], "GET ") || strings.HasPrefix(filepath.Base(held[0]), filepath.Base(f.dbPath)) {
				t.Fatalf("after intake the token is held by %v, want its token file alone", held)
			}
			tokenFile := held[0]

			var detail struct {
				Task struct {
					Spec struct {
						MCPServers []struct {
							Name        string `json:"name"`
							URL         string `json:"url"`
							BearerToken string `json:"bearer_token"`
						} `json:"mcp_servers"`
					} `json:"spec"`
				} `json:"task"`
			}
			must(t, json.Unmarshal(f.get("/v1/tasks/"+string(task)), &detail))
			if s := detail.Task.Spec.MCPServers; len(s) != 1 || s[0].Name != "studio" || s[0].URL != studioURL || s[0].BearerToken == studioToken {
				t.Fatalf("task show mcp_servers %+v, want studio's name and url with the token redacted", s)
			}

			end.end(f, task)
			want(t, "task", f.state(task), end.state)
			if _, err := os.Lstat(tokenFile); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the token file %s outlived the task's end (%v)", tokenFile, err)
			}
			if held := f.holdersOfToken(task); len(held) != 0 {
				t.Errorf("after the task's end the token is held by %v", held)
			}
			if end.name != "cancelled" && bytes.Contains(encoded(t, f.result(clientAToken, string(task), http.StatusOK)), []byte(studioToken)) {
				t.Error("the result read holds the token")
			}
			if strings.Contains(logs.String(), studioToken) {
				t.Errorf("a log line holds the token:\n%s", logs)
			}
		})
	}
}

// AC-1: mcp_servers is a client-result work type's option, and each entry is checked at intake: a research task
// naming one is option_not_allowed; a repeated name, a name outside ASCII letters, digits, '-' and '_', a url that
// is no absolute http(s) URL and a token with a control character are schema_invalid at that entry. A refused
// intake stores nothing, no token file included.
func TestMCPServersAreCheckedAtIntake(t *testing.T) {
	f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	research := example[object](t, "task-spec.research")
	research["idempotency_key"], research["repos"] = "research-mcp", []any{}
	refused(t, f.submit(ownerToken, withMCP(research, studio()), http.StatusUnprocessableEntity), "option_not_allowed", "")
	f.nothingRecorded("research-mcp")

	with := func(field string, value any) object {
		s := studio()
		s[field] = value
		return s
	}
	for _, tc := range []struct {
		name    string
		servers []object
		at      string
	}{
		{"repeated name", []object{studio(), with("url", "http://host.containers.internal:8791/mcp")}, "/mcp_servers/1/name"},
		{"name with a space", []object{with("name", "the studio")}, "/mcp_servers/0/name"},
		{"name with a dot", []object{with("name", "studio.v2")}, "/mcp_servers/0/name"},
		{"no scheme", []object{with("url", "host.containers.internal:8790/mcp")}, "/mcp_servers/0/url"},
		{"another scheme", []object{with("url", "ftp://host.containers.internal/mcp")}, "/mcp_servers/0/url"},
		{"no host", []object{with("url", "http:///mcp")}, "/mcp_servers/0/url"},
		{"token with a line break", []object{with("bearer_token", "studio\r\nX-Injected: 1")}, "/mcp_servers/0/bearer_token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := "mcp-" + strings.ReplaceAll(tc.name, " ", "-")
			refused(t, f.submit(clientAToken, withMCP(spec(key), tc.servers...), http.StatusUnprocessableEntity), "schema_invalid", tc.at)
			f.nothingRecorded(key)
		})
	}
	f.created(clientAToken, withMCP(spec("mcp-two"), studio(), with("name", "music_library-2")))
}

// geminiCritic is a read-only agent.run role whose role.yaml routes it to agy.
func geminiCritic() contract.RoleBridge {
	b := skillstest.RO("agent.run")
	b.DefaultModel = &contract.Candidate{CLI: contract.CLIAgy, Model: "gemini-3-pro", Effort: contract.EffortHigh}
	return b
}

// withAgy adds an enabled agy account, so an agy route is one the router could take.
func withAgy(cfg *contract.Config) {
	cfg.Routing.Accounts = append(cfg.Routing.Accounts, contract.Account{ID: "agy-owner", CLI: contract.CLIAgy,
		TokenFile: "/home/fixture/.agy-home", Enabled: true, MaxConcurrent: 1})
}

// AC-1, AC-3: a task naming MCP servers is refused at submit, option_not_allowed at /mcp_servers naming the CLI,
// when any candidate route of its execute stage runs on a CLI whose runner gives a turn no MCP servers: a role
// whose default model is on agy, and a routing row that would fail over to agy. Nothing is stored, and the same
// task without mcp_servers is admitted on either route.
func TestMCPServersOnARouteWithoutMCPAreRefusedAtSubmit(t *testing.T) {
	requireNamesAgy := func(t *testing.T, reply object) {
		t.Helper()
		refused(t, reply, "option_not_allowed", "/mcp_servers")
		if !strings.Contains(string(encoded(t, reply)), string(contract.CLIAgy)) {
			t.Errorf("the refusal %v does not name the CLI", reply)
		}
	}
	roles := skillstest.New(fixtureCommit, skillstest.With(agentRunRoles(), map[string]contract.RoleBridge{"gemini-critic": geminiCritic()}))
	f := newMCPFixture(t, roles, withAgy)
	s := withMCP(spec("mcp-agy-role"), studio())
	s["role"] = "gemini-critic"
	requireNamesAgy(t, f.submit(clientAToken, s, http.StatusUnprocessableEntity))
	f.nothingRecorded("mcp-agy-role")
	delete(s, "mcp_servers")
	f.created(clientAToken, s)

	failover := func(cfg *contract.Config) {
		withAgy(cfg)
		cfg.Routing.Table = append([]contract.ConfigRoutingTableElem{{WorkType: "agent.run", Stage: "*", Tier: "*",
			Candidates: []contract.Candidate{
				{CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh},
				{CLI: contract.CLIAgy, Model: "gemini-3-pro", Effort: contract.EffortHigh},
			}}}, cfg.Routing.Table...)
	}
	g := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), failover)
	requireNamesAgy(t, g.submit(clientAToken, withMCP(spec("mcp-agy-failover"), studio()), http.StatusUnprocessableEntity))
	g.nothingRecorded("mcp-agy-failover")
	g.created(clientAToken, spec("mcp-agy-failover"))
}
