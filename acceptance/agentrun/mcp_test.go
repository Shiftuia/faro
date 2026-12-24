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

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/adapters/mcpsource"
	"github.com/Shiftuia/faro/contract"
)

// A task names entries of the MCP registry (task-spec.v1 mcp) and its start job names exactly those servers
// (job.v1 agent.mcp_servers), each with what its credential kind needs and never a secret's value. The Go surface the
// tests compile against is in acceptance/mcp/README.md. Step10 pins the Claude turn
// (TestAgentRunTurnGetsTheTasksMCPServersAndNoOther).

// The client's MCP server: a studio endpoint on the host, reached from the agent container over Podman's default
// network, and its per-run bearer token, a value no record of faro's may hold.
const (
	studioURL   = "http://host.containers.internal:8790/mcp"
	studioToken = "studio-run-7f3a9c-c41b8e2d-bearer"
	// The other entries' server and the account home the elevenlabs entry is signed in to.
	notesURL = "https://notes.example.invalid/mcp"
	mcpHome  = "/home/fixture/.claude-mcp/primary"
)

func studio() object {
	return object{"name": "studio", "url": studioURL, "bearer_token": studioToken}
}

// named is an element naming a registry entry and nothing else.
func named(name string) object { return object{"name": name} }

// withMCP is s naming servers as its mcp.
func withMCP(s object, servers ...object) object {
	list := make([]any, 0, len(servers))
	for _, server := range servers {
		list = append(list, server)
	}
	s["mcp"] = list
	return s
}

// mcpKinds are the credential kinds each CLI's runner gives a turn in these fixtures: Claude's alone gives any.
func mcpKinds() map[contract.CLI][]contract.McpSourceKind {
	return map[contract.CLI][]contract.McpSourceKind{contract.CLISubscription: mcptest.Kinds()}
}

// newMCPFixture is newFixtureOn whose account has an mcp_home and whose engine knows mcpKinds and a registry of one
// or more entries per kind: studio and music_library-2 (client), elevenlabs (account_login), library (none, research's
// too), notes (none, research's alone) and vault (secret_file, the critic role's alone).
func newMCPFixture(t *testing.T, roles *skillstest.Roles, edit func(*contract.Config)) *fixture {
	t.Helper()
	f := newFixtureOn(t, "held", roles, func(cfg *contract.Config) {
		home := contract.AbsPath(mcpHome)
		cfg.Routing.Accounts[0].McpHome = &home
		edit(cfg)
	})
	f.vaultFile = filepath.Join(t.TempDir(), "vault.token")
	must(t, os.WriteFile(f.vaultFile, []byte("vault-secret\n"), 0o600))
	secret := contract.AbsPath(f.vaultFile)
	vault := mcptest.Entry("vault", contract.McpSourceKindSecretFile, notesURL, "agent.run")
	vault.SecretFile, vault.Roles = &secret, []contract.Key{"critic"}
	f.e.SetMCPCLIs(mcpKinds())
	f.e.SetMCPRegistry(mcptest.Registry(t, mcpsource.All(mcptest.Logins{}),
		mcptest.Entry("studio", contract.McpSourceKindClient, "", "agent.run"),
		mcptest.Entry("music_library-2", contract.McpSourceKindClient, "", "agent.run"),
		mcptest.Entry("elevenlabs", contract.McpSourceKindAccountLogin, mcptest.ElevenLabsURL, "agent.run"),
		mcptest.Entry("library", contract.McpSourceKindNone, notesURL, "agent.run", "research"),
		mcptest.Entry("notes", contract.McpSourceKindNone, notesURL, "research"),
		vault))
	return f
}

// startAgent is member of the task's start job's agent as raw JSON or text, "absent" when it has none.
func (f *fixture) startAgent(task contract.UUID, member string) string {
	f.t.Helper()
	return scalar[string](f.t, f.peer, `SELECT COALESCE(json_extract(o.payload_json,'$.job.spec.agent.'||?),'absent')
		FROM outbox o JOIN stage_runs r ON r.id=o.stage_run_id WHERE r.task_id=? AND o.kind='start_job'`, member, task)
}

// jobMCPServers is the task's start job's agent.mcp_servers.
func (f *fixture) jobMCPServers(task contract.UUID) string { return f.startAgent(task, "mcp_servers") }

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
						} `json:"mcp"`
					} `json:"spec"`
				} `json:"task"`
			}
			must(t, json.Unmarshal(f.get("/v1/tasks/"+string(task)), &detail))
			if s := detail.Task.Spec.MCPServers; len(s) != 1 || s[0].Name != "studio" || s[0].URL != studioURL || s[0].BearerToken == studioToken {
				t.Fatalf("task show mcp %+v, want studio's name and url with the token redacted", s)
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

// AC-2: each kind of entry reaches the job with what its credential needs: a server without a credential has its url
// alone, a secret file its path, an account sign-in the mark of one, and then only the agent has the account's
// mcp_home. The servers are exactly those the task names, in its order.
func TestMCPEntriesReachTheJobWithTheirCredentialKind(t *testing.T) {
	f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	all := withMCP(spec("mcp-kinds"), named("elevenlabs"), named("library"), named("vault"))
	all["role"] = "critic"
	task := f.created(clientAToken, all)
	must(t, f.e.Schedule(t.Context()))
	var servers []contract.AgentSpecMcpServersElem
	must(t, json.Unmarshal([]byte(f.jobMCPServers(task)), &servers))
	vaultPath := contract.AbsPath(f.vaultFile)
	want(t, "job mcp_servers", string(encoded(t, servers)), string(encoded(t, []contract.AgentSpecMcpServersElem{
		{Name: "elevenlabs", URL: mcptest.ElevenLabsURL, AccountLogin: true},
		{Name: "library", URL: notesURL},
		{Name: "vault", URL: notesURL, TokenFile: &vaultPath},
	})))
	want(t, "job mcp_home", f.startAgent(task, "mcp_home"), mcpHome)
	want(t, "payloads holding the secret", f.count("SELECT 1 FROM outbox WHERE instr(payload_json, 'vault-secret') > 0"), 0)

	g := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	plain := g.created(clientAToken, withMCP(spec("mcp-no-login"), named("library")))
	must(t, g.e.Schedule(t.Context()))
	want(t, "job mcp_home without an account sign-in", g.startAgent(plain, "mcp_home"), "absent")
}

// AC-1, AC-2: a task may name only entries the registry holds and its work type and role may request, each with the
// members its kind takes; every refusal is at its place and stores nothing, no token file included.
func TestMCPServersAreCheckedAtIntake(t *testing.T) {
	f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	with := func(entry object, field string, value any) object {
		if value == nil {
			delete(entry, field)
		} else {
			entry[field] = value
		}
		return entry
	}
	for _, tc := range []struct {
		name    string
		servers []object
		code    string
		at      string
	}{
		{"repeated name", []object{studio(), with(studio(), "url", "http://host.containers.internal:8791/mcp")}, "schema_invalid", "/mcp/1/name"},
		{"name with a space", []object{with(studio(), "name", "the studio")}, "schema_invalid", "/mcp/0/name"},
		{"name with a dot", []object{with(studio(), "name", "studio.v2")}, "schema_invalid", "/mcp/0/name"},
		{"no such entry", []object{named("library"), named("missing-entry")}, "unknown_mcp_server", "/mcp/1/name"},
		{"another work type's entry", []object{named("notes")}, "option_not_allowed", "/mcp/0"},
		{"another role's entry", []object{named("library"), named("vault")}, "option_not_allowed", "/mcp/1"},
		{"no scheme", []object{with(studio(), "url", "host.containers.internal:8790/mcp")}, "schema_invalid", "/mcp/0/url"},
		{"another scheme", []object{with(studio(), "url", "ftp://host.containers.internal/mcp")}, "schema_invalid", "/mcp/0/url"},
		{"no host", []object{with(studio(), "url", "http:///mcp")}, "schema_invalid", "/mcp/0/url"},
		{"token with a line break", []object{with(studio(), "bearer_token", "studio\r\nX-Injected: 1")}, "schema_invalid", "/mcp/0/bearer_token"},
		{"client entry without a url", []object{with(studio(), "url", nil)}, "schema_invalid", "/mcp/0/url"},
		{"client entry without a token", []object{with(studio(), "bearer_token", nil)}, "schema_invalid", "/mcp/0/bearer_token"},
		{"url for a registered server", []object{with(named("elevenlabs"), "url", studioURL)}, "schema_invalid", "/mcp/0/url"},
		{"token for a registered server", []object{with(named("library"), "bearer_token", studioToken)}, "schema_invalid", "/mcp/0/bearer_token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := "mcp-" + strings.ReplaceAll(strings.ReplaceAll(tc.name, " ", "-"), "'", "")
			reply := f.submit(clientAToken, withMCP(spec(key), tc.servers...), http.StatusUnprocessableEntity)
			refused(t, reply, tc.code, tc.at)
			if last := tc.servers[len(tc.servers)-1]["name"].(string); tc.code != "schema_invalid" && !strings.Contains(reply["message"].(string), last) {
				t.Errorf("the refusal %q does not name %s", reply["message"], last)
			}
			f.nothingRecorded(key)
		})
	}
	f.created(clientAToken, withMCP(spec("mcp-two"), studio(), with(studio(), "name", "music_library-2")))
	research := example[object](t, "task-spec.research")
	research["idempotency_key"], research["repos"] = "research-mcp", []any{}
	f.created(ownerToken, withMCP(research, named("notes")))
}

// AC-2: naming servers is the work type's to allow (intake.mcp): where its declaration does not, the task is refused
// at /mcp whatever it names, and the same task without servers is admitted.
func TestAWorkTypeWithoutMCPRefusesServers(t *testing.T) {
	f := newFixtureDeclared(t, "held", skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {},
		func(files map[string][]byte) {
			var doc object
			must(t, json.Unmarshal(files["agent.run.json"], &doc))
			delete(doc["intake"].(object), "mcp")
			files["agent.run.json"] = encoded(t, doc)
		})
	f.e.SetMCPCLIs(mcpKinds())
	f.e.SetMCPRegistry(mcptest.Registry(t, mcpsource.All(mcptest.Logins{}), mcptest.Entry("library", contract.McpSourceKindNone, notesURL, "agent.run")))
	refused(t, f.submit(clientAToken, withMCP(spec("mcp-off"), named("library")), http.StatusUnprocessableEntity), "option_not_allowed", "/mcp")
	f.nothingRecorded("mcp-off")
	f.created(clientAToken, spec("mcp-off"))
}

// AC-1: with no registry every named server is unknown.
func TestAnEmptyRegistryKnowsNoServer(t *testing.T) {
	f := newFixture(t)
	f.e.SetMCPCLIs(mcpKinds())
	refused(t, f.submit(clientAToken, withMCP(spec("mcp-none"), studio()), http.StatusUnprocessableEntity), "unknown_mcp_server", "/mcp/0/name")
	f.nothingRecorded("mcp-none")
}

// AC-2: until video-studio sends mcp, the old top-level key mcp_servers is read as mcp at the API edge alone: the task
// stores mcp and its job has the server; a repeat of the same bytes is the same task; both keys together are refused.
// The test goes with the rename once that repository's caller is deployed.
func TestTheOldMCPServersKeyIsReadAsMCP(t *testing.T) {
	f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	old := withMCP(spec("mcp-old-key"), studio())
	old["mcp_servers"] = old["mcp"]
	refused(t, f.submit(clientAToken, old, http.StatusUnprocessableEntity), "schema_invalid", "")
	f.nothingRecorded("mcp-old-key")
	delete(old, "mcp")
	task := f.created(clientAToken, old)
	want(t, "stored mcp name", scalar[string](t, f.peer, "SELECT json_extract(spec_json,'$.mcp[0].name') FROM tasks WHERE id=?", task), "studio")
	want(t, "stored mcp_servers", f.count("SELECT 1 FROM tasks WHERE json_extract(spec_json,'$.mcp_servers') IS NOT NULL"), 0)
	again := f.submit(clientAToken, old, http.StatusOK)
	want(t, "the repeat's task", again["task_id"], any(string(task)))
	must(t, f.e.Schedule(t.Context()))
	if raw, err := os.ReadFile(f.tokenFile(task)); err != nil || string(raw) != studioToken {
		t.Errorf("token_file holds %q (%v), want the token alone", raw, err)
	}
}

// geminiCritic is an agent.run role whose role.yaml routes it to agy.
func geminiCritic() contract.RoleBridge {
	b := agentRole()
	b.DefaultModel = &contract.Candidate{CLI: contract.CLIAgy, Model: "gemini-3-pro", Effort: contract.EffortHigh}
	return b
}

// withAgy adds an enabled agy account, so an agy route is one the router could take.
func withAgy(cfg *contract.Config) {
	cfg.Routing.Accounts = append(cfg.Routing.Accounts, contract.Account{ID: "agy-owner", CLI: contract.CLIAgy,
		TokenFile: "/home/fixture/.agy-home", Enabled: true, MaxConcurrent: 1})
}

// AC-1, AC-3: a task naming MCP servers is refused at submit, option_not_allowed at /mcp naming the CLI,
// when any candidate route of its execute stage runs on a CLI whose runner gives a turn no MCP servers: a role
// whose default model is on agy, and a routing row that would fail over to agy. Nothing is stored, and the same
// task without servers is admitted on either route.
func TestMCPServersOnARouteWithoutMCPAreRefusedAtSubmit(t *testing.T) {
	requireNamesAgy := func(t *testing.T, reply object) {
		t.Helper()
		refused(t, reply, "option_not_allowed", "/mcp")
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
	delete(s, "mcp")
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

// AC-2: an entry reached with the account's sign-in is admitted only when every route could be signed in: a candidate
// account without an mcp_home refuses the task naming the account, and a CLI whose runner gives a turn servers but not
// of this kind refuses it naming the CLI. A server of another kind is not held to either.
func TestAnAccountLoginServerNeedsAHomeOnEveryRoute(t *testing.T) {
	f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(cfg *contract.Config) {
		spare := cfg.Routing.Accounts[0]
		spare.ID, spare.McpHome = "spare-account", nil
		cfg.Routing.Accounts = append(cfg.Routing.Accounts, spare)
	})
	reply := f.submit(clientAToken, withMCP(spec("mcp-no-home"), named("elevenlabs")), http.StatusUnprocessableEntity)
	refused(t, reply, "option_not_allowed", "/mcp")
	if !strings.Contains(reply["message"].(string), "spare-account") {
		t.Errorf("the refusal %q does not name the account", reply["message"])
	}
	f.nothingRecorded("mcp-no-home")
	f.created(clientAToken, withMCP(spec("mcp-no-home"), named("library")))

	g := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), func(*contract.Config) {})
	g.e.SetMCPCLIs(map[contract.CLI][]contract.McpSourceKind{contract.CLISubscription: {contract.McpSourceKindClient}})
	reply = g.submit(clientAToken, withMCP(spec("mcp-no-kind"), named("elevenlabs")), http.StatusUnprocessableEntity)
	refused(t, reply, "option_not_allowed", "/mcp")
	if !strings.Contains(reply["message"].(string), string(contract.CLISubscription)) {
		t.Errorf("the refusal %q does not name the CLI", reply["message"])
	}
	g.created(clientAToken, withMCP(spec("mcp-no-kind"), studio()))
}

// AC-2: a run whose account is not signed in to a server blocks its task on the failure gate and notifies the owner,
// with no retry; the account itself is not signed out, so the next task runs on it.
func TestASignedOutMCPServerBlocksItsTaskAndKeepsTheAccount(t *testing.T) {
	f := newMCPFixture(t, skillstest.New(fixtureCommit, agentRunRoles()), withAgentSink)
	task := f.created(clientAToken, withMCP(spec("mcp-signed-out"), named("elevenlabs")))
	f.fail(f.claim(task), "mcp_signed_out", nil)
	want(t, "task", f.state(task), "blocked/-")
	want(t, "failure gates", f.count("SELECT 1 FROM gates WHERE task_id=? AND kind='failure' AND state='open'", task), 1)
	want(t, "runs", f.count("SELECT 1 FROM stage_runs WHERE task_id=?", task), 1)
	want(t, "gate notifications", f.count(`SELECT 1 FROM outbox WHERE kind='send_notification' AND task_id=?
		AND json_extract(payload_json,'$.template')='gate_opened'`, task), 1)
	next := f.created(clientAToken, spec("after-signed-out"))
	f.finish(f.claim(next), done(validOutput()))
	want(t, "the next task on the account", f.state(next), "done/succeeded")
}
