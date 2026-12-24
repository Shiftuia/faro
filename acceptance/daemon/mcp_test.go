package daemon_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/adapters/mcpsource"
	"github.com/Shiftuia/faro/contract"
)

// The MCP registry is the TOML file `mcp_registry_file` names, read with the config at `faro serve` start, on every
// SIGHUP reload and by `faro config validate`.

// mcpRow is one [[servers]] row whose kind takes no credential, for research tasks.
func mcpRow(name string) string {
	return "[[servers]]\nname = \"" + name + "\"\nurl = \"https://" + name + ".example.invalid/mcp\"\nsource = \"none\"\nwork_types = [\"research\"]\n"
}

const loginRow = "[[servers]]\nname = \"elevenlabs\"\nurl = \"" + mcptest.ElevenLabsURL + "\"\nsource = \"account_login\"\nwork_types = [\"research\"]\n"

func (f *fixture) writeRegistry(t *testing.T, rows ...string) {
	t.Helper()
	put(t, filepath.Join(f.dir, "mcp.toml"), []byte(strings.Join(rows, "\n")))
}

// useRegistry writes the registry file and names it in the config.
func (f *fixture) useRegistry(t *testing.T, rows ...string) {
	t.Helper()
	f.writeRegistry(t, rows...)
	f.cfg["mcp_registry_file"] = filepath.Join(f.dir, "mcp.toml")
	f.writeConfig(t)
}

// useMCPHome gives the fixture's account an mcp_home.
func (f *fixture) useMCPHome(t *testing.T, home string) {
	t.Helper()
	f.cfg["routing"].(document)["accounts"].([]any)[0].(document)["mcp_home"] = home
	f.writeConfig(t)
}

// tryMCP reads GET /v1/mcp over the Unix socket; a failed or malformed answer is no answer.
func tryMCP(t *testing.T, ctx context.Context, f *fixture) (contract.McpList, bool) {
	t.Helper()
	var list contract.McpList
	resp, err := request(t, ctx, unixClient(t, f.socket), http.MethodGet, "http://faro/v1/mcp", "", nil)
	if err != nil {
		return list, false
	}
	defer func() { _ = resp.Body.Close() }()
	return list, resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&list) == nil
}

func serverNames(list contract.McpList) string {
	names := make([]string, 0, len(list.Servers))
	for _, s := range list.Servers {
		names = append(names, string(s.Name))
	}
	return strings.Join(names, ",")
}

// wantRefusedStart checks serve and config validate both refuse the fixture's config naming name.
func (f *fixture) wantRefusedStart(t *testing.T, name string) {
	t.Helper()
	if got := start(t, faroBinary, f).refuse(t, exitDeadline); !strings.Contains(got, name) {
		t.Errorf("the refused start does not name %q:\n%s", name, got)
	}
	if _, stderr, err := f.cli(t, nil, nil, "config", "validate"); err == nil || !strings.Contains(stderr, name) {
		t.Errorf("config validate: %v, want a refusal naming %q:\n%s", err, name, stderr)
	}
}

// AC-1: a registry row its credential kind cannot serve refuses serve and config validate, naming the row, as does an
// account's mcp_home that is no owner-only directory of its own.
func TestServeRefusesABadMCPRowOrHomeNamingIt(t *testing.T) {
	t.Run("a client row with a url", func(t *testing.T) {
		f := newFixture(t)
		f.useRegistry(t, mcpRow("library"), strings.Replace(mcpRow("broken-row"), `"none"`, `"client"`, 1))
		f.wantRefusedStart(t, "broken-row")
	})
	t.Run("a secret file that is not there", func(t *testing.T) {
		f := newFixture(t)
		f.useRegistry(t, strings.Replace(mcpRow("broken-row"), `"none"`, `"secret_file"`, 1)+
			"secret_file = \""+filepath.Join(f.dir, "absent.token")+"\"\n")
		f.wantRefusedStart(t, "broken-row")
	})
	for name, home := range map[string]func(t *testing.T, f *fixture) string{
		"absent": func(_ *testing.T, f *fixture) string { return filepath.Join(f.dir, "absent") },
		"readable beyond its owner": func(t *testing.T, f *fixture) string {
			path := filepath.Join(f.dir, "account")
			must(t, os.Chmod(path, 0o755))
			return path
		},
		"a symlink": func(t *testing.T, f *fixture) string {
			path := filepath.Join(f.dir, "linked")
			must(t, os.Symlink(filepath.Join(f.dir, "account"), path))
			return path
		},
	} {
		t.Run("mcp_home "+name, func(t *testing.T) {
			f := newFixture(t)
			f.useMCPHome(t, home(t, f))
			f.wantRefusedStart(t, "mcp_home")
		})
	}
}

// AC-1, AC-3: serve reads each account's sign-in where the CLI keeps it: the read and `faro mcp list` show the account
// signed out until its mcp_home holds a sign-in for the server, with no restart or reload. A registry edited to add an
// entry is in force after a reload; one with a bad row is refused naming it and the old registry stays.
func TestServeShowsSignInsAndFollowsRegistryReloads(t *testing.T) {
	f := newFixture(t)
	home := filepath.Join(f.dir, "account")
	f.useMCPHome(t, home)
	f.useRegistry(t, loginRow)
	p, log := startLogged(t, f)
	signIn := func() contract.McpSignIn {
		t.Helper()
		list, ok := tryMCP(t, t.Context(), f)
		if !ok || len(list.Servers) != 1 || len(list.Servers[0].Accounts) != 1 || list.Servers[0].Accounts[0].Account != primaryAccount {
			t.Fatalf("GET /v1/mcp = %+v (%t), want elevenlabs with %s", list, ok, primaryAccount)
		}
		return list.Servers[0].Accounts[0].SignIn
	}
	want(t, "sign-in before the owner signs in", signIn(), contract.McpSignInSignedOut)
	mcptest.SignIn(t, home, "elevenlabs", mcptest.ElevenLabsURL)
	want(t, "sign-in after it", signIn(), contract.McpSignInSignedIn)
	if out := string(f.cliOK(t, nil, nil, "mcp", "list")); !strings.Contains(out, "elevenlabs") || !strings.Contains(out, "signed_in") {
		t.Errorf("faro mcp list printed %q, want elevenlabs signed in", out)
	}

	f.writeRegistry(t, loginRow, mcpRow("library"))
	p.reload(t)
	p.awaitReloadOutcome(t, log)
	p.await(t, "the added entry", func(ctx context.Context) bool {
		list, ok := tryMCP(t, ctx, f)
		return ok && serverNames(list) == "elevenlabs,library"
	})
	f.writeRegistry(t, loginRow, strings.Replace(mcpRow("broken-row"), "https://", "ftp://", 1))
	p.reload(t)
	if line := p.awaitLog(t, log, "config_reload_failed"); !strings.Contains(line, "broken-row") {
		t.Errorf("config_reload_failed does not name the bad row: %q", line)
	}
	list, ok := tryMCP(t, t.Context(), f)
	if !ok || serverNames(list) != "elevenlabs,library" {
		t.Errorf("after a refused registry the read lists %q (%t), want the one before", serverNames(list), ok)
	}
	p.terminate(t)
}

// seedMCPTask stores a queued research task naming the entry library, under a halt so that serve starts no run of it.
func (f *fixture) seedMCPTask(t *testing.T) (*sql.DB, contract.UUID) {
	t.Helper()
	db, cfg := f.seedDB(t)
	writer := fixtureEngine(db, cfg, f.pin)
	writer.SetMCPCLIs(map[contract.CLI][]contract.McpSourceKind{contract.CLISubscription: mcptest.Kinds()})
	writer.SetMCPRegistry(mcptest.Registry(t, mcpsource.All(mcptest.Logins{}),
		mcptest.Entry("library", contract.McpSourceKindNone, "https://library.example.invalid/mcp", "research")))
	spec := example[contract.TaskSpec](t, "task-spec.research")
	spec.Mcp = []contract.TaskSpecMcpElem{{Name: "library"}}
	owner := contract.Actor{Kind: "human", ID: "reviewer"}
	reply, err := writer.CreateTask(t.Context(), owner, spec, contract.SHA256(digest(jsonBytes(t, spec))))
	must(t, err)
	_, err = writer.SetSwitch(t.Context(), owner, example[contract.SwitchRequest](t, "api.switch-halt"))
	must(t, err)
	return db, reply.TaskID
}

// AC-2: while a task is open the registry keeps the entries it names, so its job never meets an unknown one: a reload
// that drops one is refused naming the entry and keeps the old registry, and a start on such a registry is refused;
// once the task has ended the same registry starts.
func TestARegistryKeepsTheEntriesOfOpenTasks(t *testing.T) {
	f := newFixture(t)
	f.useRegistry(t, mcpRow("library"), mcpRow("notes"))
	db, task := f.seedMCPTask(t)
	p, log := startLogged(t, f)
	f.writeRegistry(t, mcpRow("notes"))
	p.reload(t)
	if line := p.awaitLog(t, log, "config_reload_failed"); !strings.Contains(line, "library") {
		t.Errorf("config_reload_failed does not name the dropped entry: %q", line)
	}
	if list, ok := tryMCP(t, t.Context(), f); !ok || serverNames(list) != "library,notes" {
		t.Errorf("after the refused reload the read lists %q (%t), want library,notes", serverNames(list), ok)
	}
	p.terminate(t)

	if got := start(t, faroBinary, f).refuse(t, exitDeadline); !strings.Contains(got, "library") {
		t.Errorf("the refused start does not name the dropped entry:\n%s", got)
	}
	execSQL(t, db, `UPDATE tasks SET state='cancelled', outcome_code='cancelled', closed_at=?,
		outcome_json='{"code":"cancelled","delivery_ref":null,"gate_id":null}' WHERE id=?`, invocationEnd, task)
	again, _ := startLogged(t, f)
	again.terminate(t)
}
