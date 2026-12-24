package mcp_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/mcpsource"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

const notesURL = "https://notes.example.invalid/mcp"

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// secretFile is a new owner-only file holding body.
func secretFile(t *testing.T, body string, perm os.FileMode) *contract.AbsPath {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server.token")
	must(t, os.WriteFile(path, []byte(body), perm))
	must(t, os.Chmod(path, perm))
	abs := contract.AbsPath(path)
	return &abs
}

func withSecret(e contract.McpRegistryEntry, file *contract.AbsPath) contract.McpRegistryEntry {
	e.SecretFile = file
	return e
}

// AC-1: a registry holds one good row of each credential kind, in file order, and finds each by its exact name.
func TestTheRegistryHoldsAnEntryOfEachCredentialKind(t *testing.T) {
	rows := []contract.McpRegistryEntry{
		mcptest.Entry("library", contract.McpSourceKindNone, notesURL, "agent.run"),
		withSecret(mcptest.Entry("vault", contract.McpSourceKindSecretFile, notesURL, "agent.run"), secretFile(t, "vault-token\n", 0o600)),
		mcptest.Entry("elevenlabs", contract.McpSourceKindAccountLogin, mcptest.ElevenLabsURL, "agent.run"),
		mcptest.Entry("studio-media", contract.McpSourceKindClient, "", "agent.run"),
	}
	r := mcptest.Registry(t, mcpsource.All(nil), rows...)
	var names []contract.McpServerName
	for _, e := range r.Entries() {
		names = append(names, e.Name)
	}
	if want := []contract.McpServerName{"library", "vault", "elevenlabs", "studio-media"}; !slices.Equal(names, want) {
		t.Errorf("entries %v, want %v", names, want)
	}
	if e, ok := r.Lookup("elevenlabs"); !ok || e.URL == nil || *e.URL != mcptest.ElevenLabsURL {
		t.Errorf("Lookup(elevenlabs) = %+v, %t", e, ok)
	}
	if _, ok := r.Lookup("Elevenlabs"); ok {
		t.Error("a name was matched without its case")
	}
	if _, ok := (mcp.Registry{}).Lookup("library"); ok {
		t.Error("the zero registry holds an entry")
	}
}

// AC-1: a row its kind cannot serve refuses the whole registry, naming the row; a secret never shows in the error.
func TestABadRegistryRowIsRefusedByName(t *testing.T) {
	const good = "agent.run"
	secret := func(file *contract.AbsPath) contract.McpRegistryEntry {
		return withSecret(mcptest.Entry("broken", contract.McpSourceKindSecretFile, notesURL, good), file)
	}
	absent := contract.AbsPath(filepath.Join(t.TempDir(), "absent"))
	link := contract.AbsPath(filepath.Join(t.TempDir(), "link"))
	must(t, os.Symlink(string(*secretFile(t, "tok-linked", 0o600)), string(link)))
	for name, row := range map[string]contract.McpRegistryEntry{
		"nobody may request it":     mcptest.Entry("broken", contract.McpSourceKindNone, notesURL),
		"no url":                    mcptest.Entry("broken", contract.McpSourceKindNone, "", good),
		"another scheme":            mcptest.Entry("broken", contract.McpSourceKindNone, "ftp://notes.example.invalid/mcp", good),
		"no url for a sign-in":      mcptest.Entry("broken", contract.McpSourceKindAccountLogin, "", good),
		"a url the client gives":    mcptest.Entry("broken", contract.McpSourceKindClient, notesURL, good),
		"a name with a dot":         mcptest.Entry("broken.v2", contract.McpSourceKindNone, notesURL, good),
		"an unknown kind":           mcptest.Entry("broken", "vendor", notesURL, good),
		"no secret file":            secret(nil),
		"an absent secret file":     secret(&absent),
		"a linked secret file":      secret(&link),
		"a readable secret file":    secret(secretFile(t, "tok-readable", 0o644)),
		"an empty secret file":      secret(secretFile(t, "\n", 0o600)),
		"a secret of two lines":     secret(secretFile(t, "tok-one\ntok-two\n", 0o600)),
		"a secret file for no kind": withSecret(mcptest.Entry("broken", contract.McpSourceKindNone, notesURL, good), secretFile(t, "tok-unused", 0o600)),
	} {
		t.Run(name, func(t *testing.T) {
			ok := mcptest.Entry("library", contract.McpSourceKindNone, notesURL, good)
			_, err := mcp.New(contract.McpRegistry{Servers: []contract.McpRegistryEntry{ok, row}}, mcpsource.All(mcptest.Logins{}))
			if err == nil || !strings.Contains(err.Error(), string(row.Name)) {
				t.Fatalf("New = %v, want a refusal naming %s", err, row.Name)
			}
			if strings.Contains(err.Error(), "tok-") {
				t.Errorf("the refusal shows the secret: %v", err)
			}
		})
	}
	twice := mcptest.Entry("library", contract.McpSourceKindNone, notesURL, good)
	if _, err := mcp.New(contract.McpRegistry{Servers: []contract.McpRegistryEntry{twice, twice}}, mcpsource.All(mcptest.Logins{})); err == nil ||
		!strings.Contains(err.Error(), "library") {
		t.Errorf("a repeated name = %v, want a refusal naming it", err)
	}
}

// AC-1: who may request an entry is its data: each list that is not empty must hold the task's work type or role.
func TestWhoMayRequestAnEntryIsItsData(t *testing.T) {
	entry := func(workTypes, roles []contract.Key) contract.McpRegistryEntry {
		return contract.McpRegistryEntry{Name: "x", WorkTypes: workTypes, Roles: roles}
	}
	keys := func(k ...contract.Key) []contract.Key { return k }
	for _, tc := range []struct {
		name           string
		entry          contract.McpRegistryEntry
		workType, role contract.Key
		want           bool
	}{
		{"its work type", entry(keys("agent.run", "research"), nil), "research", "any", true},
		{"another work type", entry(keys("agent.run"), nil), "research", "any", false},
		{"its role", entry(nil, keys("critic")), "research", "critic", true},
		{"another role", entry(nil, keys("critic")), "agent.run", "agent-run", false},
		{"both", entry(keys("agent.run"), keys("critic")), "agent.run", "critic", true},
		{"the role alone of both", entry(keys("agent.run"), keys("critic")), "research", "critic", false},
		{"the work type alone of both", entry(keys("agent.run"), keys("critic")), "agent.run", "agent-run", false},
		{"neither list", entry(nil, nil), "agent.run", "agent-run", false},
	} {
		if got := mcp.MayRequest(tc.entry, tc.workType, tc.role); got != tc.want {
			t.Errorf("%s: MayRequest = %t, want %t", tc.name, got, tc.want)
		}
	}
}

// AC-1: every credential source keeps the port's one contract: what a task's element may carry, what the session is
// given (one credential reference at most, never a secret's value), and whether an account's sign-in applies.
func TestEachCredentialSourceKeepsThePort(t *testing.T) {
	const taskToken = contract.AbsPath("/run/mcp/task/x")
	sources := mcpsource.All(mcptest.Logins{"primary": contract.McpSignInSignedOut})
	vaultFile := secretFile(t, "vault-token\n", 0o600)
	given := contract.McpServerURL("http://host.containers.internal:8790/mcp")
	bare := contract.TaskSpecMcpElem{Name: "x"}
	full := contract.TaskSpecMcpElem{Name: "x", URL: &given, BearerToken: ptr("client-token")}
	signedOut := contract.McpSignInSignedOut
	for _, tc := range []struct {
		row      contract.McpRegistryEntry
		admitted contract.TaskSpecMcpElem
		refused  contract.TaskSpecMcpElem
		access   contract.AgentSpecMcpServersElem
		signIn   *contract.McpSignIn
	}{
		{mcptest.Entry("x", contract.McpSourceKindNone, notesURL, "w"), bare, full,
			contract.AgentSpecMcpServersElem{Name: "x", URL: notesURL}, nil},
		{withSecret(mcptest.Entry("x", contract.McpSourceKindSecretFile, notesURL, "w"), vaultFile), bare, full,
			contract.AgentSpecMcpServersElem{Name: "x", URL: notesURL, TokenFile: vaultFile}, nil},
		{mcptest.Entry("x", contract.McpSourceKindAccountLogin, notesURL, "w"), bare, full,
			contract.AgentSpecMcpServersElem{Name: "x", URL: notesURL, AccountLogin: true}, &signedOut},
		{mcptest.Entry("x", contract.McpSourceKindClient, "", "w"), full, bare,
			contract.AgentSpecMcpServersElem{Name: "x", URL: given, TokenFile: ptr(taskToken)}, nil},
	} {
		t.Run(string(tc.row.Source), func(t *testing.T) {
			s, ok := sources[tc.row.Source]
			if !ok {
				t.Fatal("no source of this kind")
			}
			must(t, s.Check(tc.row))
			if misfits := s.Admit(tc.admitted); len(misfits) != 0 {
				t.Errorf("Admit of a fitting element = %+v", misfits)
			}
			var members []string
			for _, m := range s.Admit(tc.refused) {
				members = append(members, m.Member)
				if m.Message == "" || strings.Contains(m.Message, "client-token") {
					t.Errorf("misfit message %q, want a reason without the token", m.Message)
				}
			}
			if slices.Sort(members); !slices.Equal(members, []string{"bearer_token", "url"}) {
				t.Errorf("Admit of a misfit names %v, want bearer_token and url", members)
			}
			got := s.Access(tc.row, mcp.Session{Given: tc.admitted, TokenFile: taskToken})
			if got.Name != tc.access.Name || got.URL != tc.access.URL || got.AccountLogin != tc.access.AccountLogin ||
				deref(got.TokenFile) != deref(tc.access.TokenFile) {
				t.Errorf("Access = %+v, want %+v", got, tc.access)
			}
			if state := s.SignIn(tc.row, contract.Account{ID: "primary"}); deref(state) != deref(tc.signIn) {
				t.Errorf("SignIn = %q, want %q", deref(state), deref(tc.signIn))
			}
		})
	}
	if len(sources) != len(mcptest.Kinds()) {
		t.Errorf("%d sources, want one per kind", len(sources))
	}
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// AC-1: the registry file is strict TOML of faro/mcp-registry.v1: an unknown key, a missing member or a kind the
// schema lacks refuses it, as does a row a source refuses, and an absent file.
func TestTheRegistryFileIsReadStrictly(t *testing.T) {
	const good = "[[servers]]\nname = \"library\"\nurl = \"" + notesURL + "\"\nsource = \"none\"\nwork_types = [\"agent.run\"]\n"
	load := func(t *testing.T, body string) (mcp.Registry, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "mcp.toml")
		must(t, os.WriteFile(path, []byte(body), 0o600))
		return config.LoadMCPRegistry(path, mcpsource.All(mcptest.Logins{}))
	}
	r, err := load(t, good)
	must(t, err)
	if e, ok := r.Lookup("library"); !ok || e.Source != contract.McpSourceKindNone {
		t.Errorf("the loaded registry holds %+v, %t", e, ok)
	}
	for name, tc := range map[string]struct{ body, names string }{
		"an unknown key":  {good + "token = \"x\"\n", "token"},
		"no source":       {strings.Replace(good, "source = \"none\"\n", "", 1), "/servers/0"},
		"an unknown kind": {strings.Replace(good, "\"none\"", "\"oauth\"", 1), "source"},
		"a row no source takes": {
			strings.Replace(good, "\"none\"", "\"client\"", 1), "library"},
		"no TOML": {"[[servers", ""},
	} {
		if _, err := load(t, tc.body); err == nil || !strings.Contains(err.Error(), tc.names) {
			t.Errorf("%s: %v, want a refusal naming %q", name, err, tc.names)
		}
	}
	if _, err := config.LoadMCPRegistry(filepath.Join(t.TempDir(), "absent.toml"), mcpsource.All(mcptest.Logins{})); err == nil {
		t.Error("an absent registry file loaded")
	}
}

// AC-3: config/mcp.toml ships the elevenlabs entry, reached with the account's own sign-in, and Studio's
// client-minted studio-media, both for agent.run alone.
func TestTheShippedRegistryHoldsElevenLabsAndStudioMedia(t *testing.T) {
	r, err := config.LoadMCPRegistry(filepath.Join(shipped.Root(t), "config", "mcp.toml"), mcpsource.All(mcptest.Logins{}))
	must(t, err)
	eleven, ok := r.Lookup("elevenlabs")
	if !ok || eleven.Source != contract.McpSourceKindAccountLogin || deref(eleven.URL) != mcptest.ElevenLabsURL {
		t.Errorf("elevenlabs = %+v, %t; want account_login at %s", eleven, ok, mcptest.ElevenLabsURL)
	}
	studio, ok := r.Lookup("studio-media")
	if !ok || studio.Source != contract.McpSourceKindClient {
		t.Errorf("studio-media = %+v, %t; want kind client", studio, ok)
	}
	for _, e := range []contract.McpRegistryEntry{eleven, studio} {
		if !mcp.MayRequest(e, "agent.run", "agent-run") || mcp.MayRequest(e, "dev.repo", "implementer") {
			t.Errorf("%s may be requested by %v / %v, want agent.run alone", e.Name, e.WorkTypes, e.Roles)
		}
	}
}
