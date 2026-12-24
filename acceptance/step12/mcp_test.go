package step12_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/mcpsource"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/ui"
)

const (
	schemaMCP  = "faro/api-read.v1#/$defs/mcp_list"
	vaultValue = "vault-secret-value"
	// voicesURL holds no /v1/, which the page tests take for a link to the API.
	voicesURL = "https://voices.example.invalid/mcp"
)

// mcpReads is the read API over a registry of one entry per credential kind, with three accounts: signed in, signed
// out, and one without an mcp_home. secretPath is the vault entry's secret file.
func mcpReads(t *testing.T) (h http.Handler, f *fixture, deps func(*api.ReadDeps), secretPath string) {
	t.Helper()
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	first := cfg.Routing.Accounts[0]
	account := func(id contract.Key, home string) contract.Account {
		a := first
		a.ID = id
		if home != "" {
			path := contract.AbsPath(home)
			a.McpHome = &path
		}
		return a
	}
	cfg.Routing.Accounts = []contract.Account{account("signed", "/homes/signed"), account("expired", "/homes/expired"), account("homeless", "")}
	f = setupWithDeclarations(t, cfg, map[string][]byte{"research.json": shipped.WorkType(t, "research")})
	secretPath = filepath.Join(t.TempDir(), "vault.token")
	must(t, os.WriteFile(secretPath, []byte(vaultValue+"\n"), 0o600))
	secret := contract.AbsPath(secretPath)
	vault := mcptest.Entry("vault", contract.McpSourceKindSecretFile, "https://vault.example.invalid/mcp")
	vault.SecretFile, vault.Roles = &secret, []contract.Key{"critic"}
	registry := mcptest.Registry(t, mcpsource.All(mcptest.Logins{"signed": contract.McpSignInSignedIn, "expired": contract.McpSignInSignedOut}),
		mcptest.Entry("elevenlabs", contract.McpSourceKindAccountLogin, voicesURL, "agent.run"),
		mcptest.Entry("studio-media", contract.McpSourceKindClient, "", "agent.run"),
		mcptest.Entry("library", contract.McpSourceKindNone, "https://library.example.invalid/mcp", "agent.run", "research"),
		vault)
	deps = func(d *api.ReadDeps) { d.MCP = func() mcp.Registry { return registry } }
	return f.reads(at(minute), deps), f, deps, secretPath
}

// AC-1: GET /v1/mcp lists the registry in file order: name, url (null where each task gives its own), credential kind,
// who may name it, and the sign-in state of every account with an mcp_home for the entry that uses one. It shows no
// secret and no path of one, needs the read permission and takes no query parameter; without a registry it is empty.
func TestTheMCPReadListsTheRegistry(t *testing.T) {
	h, f, _, secretPath := mcpReads(t)
	doc := read(t, h, "/v1/mcp", schemaMCP)
	want(t, doc["schema"], any("faro.api.v1.mcp"))
	want(t, canon(t, []byte(encoded(t, doc["servers"]))), canon(t, []byte(`[
		{"name":"elevenlabs","url":"`+voicesURL+`","source":"account_login","work_types":["agent.run"],"roles":[],
			"accounts":[{"account":"signed","sign_in":"signed_in"},{"account":"expired","sign_in":"signed_out"}]},
		{"name":"studio-media","url":null,"source":"client","work_types":["agent.run"],"roles":[],"accounts":[]},
		{"name":"library","url":"https://library.example.invalid/mcp","source":"none","work_types":["agent.run","research"],"roles":[],"accounts":[]},
		{"name":"vault","url":"https://vault.example.invalid/mcp","source":"secret_file","work_types":[],"roles":["critic"],"accounts":[]}]`)))
	body := get(t, h, "/v1/mcp", token).Body.String()
	hides(t, body, vaultValue, secretPath, "/homes/")
	want(t, get(t, h, "/v1/mcp", "not-a-client").Code, http.StatusUnauthorized)
	want(t, get(t, h, "/v1/mcp?name=vault", token).Code, http.StatusUnprocessableEntity)
	empty := read(t, f.reads(at(minute)), "/v1/mcp", schemaMCP)
	want(t, len(list(t, empty["servers"])), 0)
}

// AC-1: faro mcp list sends the one read and prints every entry with its kind and each account's state; any other
// form is a usage error that sends nothing.
func TestCLIMCPListPrintsTheRegistry(t *testing.T) {
	h, _, _, secretPath := mcpReads(t)
	l := &loopback{h: h}
	status, out, errOut := run(t, l, token, "mcp", "list")
	want(t, status, 0)
	want(t, errOut, "")
	want(t, len(l.seen), 1)
	want(t, l.seen[0].method+" "+l.seen[0].path, "GET /v1/mcp")
	shows(t, out, "elevenlabs", "account_login", voicesURL, "signed_in", "expired", "signed_out", "studio-media", "client",
		"library", "none", "vault", "secret_file", "critic")
	hides(t, out, vaultValue, secretPath)
	for _, args := range [][]string{{"mcp"}, {"mcp", "show"}, {"mcp", "list", "vault"}} {
		l.seen = nil
		status, _, errOut := run(t, l, token, args...)
		if status != 2 || errOut == "" || len(l.seen) != 0 {
			t.Errorf("faro %s: status %d, stderr %q, %d requests; want a usage error sending nothing",
				strings.Join(args, " "), status, errOut, len(l.seen))
		}
	}
}

// AC-1: /ui/mcp, linked from the screen, shows the registry read-only, one row per entry in #mcp: name, url, kind (an
// account's sign-in is labelled as OAuth), who may use it and each account's state. It needs the read permission and
// says so when the read fails.
func TestUIMCPShowsTheRegistryReadOnly(t *testing.T) {
	_, f, deps, secretPath := mcpReads(t)
	h := f.screen(at(minute), deps)
	shows(t, page(t, h, "/ui/", http.StatusOK), `href="mcp"`)
	body := page(t, h, "/ui/mcp", http.StatusOK)
	table := visible(byID(t, body, "mcp"))
	shows(t, table, "elevenlabs", voicesURL, "account sign-in (OAuth)", "signed in", "expired", "signed out", "studio-media",
		"library", "agent.run", "research", "vault", "critic")
	hides(t, body, vaultValue, secretPath, "<form", "homeless")
	htmlAnswer(t, getAs(t, h, "/ui/mcp", "Bearer not-a-client"), "/ui/mcp", http.StatusUnauthorized)

	broken := ui.New(injected{next: f.reads(at(minute), deps), target: readOf("/v1/mcp", false), answer: refused})
	hides(t, page(t, broken, "/ui/mcp", http.StatusOK), "elevenlabs")
}
