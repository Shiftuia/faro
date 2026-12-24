// Package mcptest builds MCP registries for the acceptance suites, and the sign-ins an account's mcp_home holds.
package mcptest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// ElevenLabsURL is the url of the shipped elevenlabs entry.
const ElevenLabsURL = "https://api.elevenlabs.io/v1/mcp-creative"

// Logins is a fake of the runner registry's sign-in read: the state per account id, unknown when absent.
type Logins map[contract.Key]contract.McpSignIn

// MCPSignIn implements mcpsource.Logins.
func (l Logins) MCPSignIn(account contract.Account, _ contract.McpServerName, _ contract.McpServerURL) contract.McpSignIn {
	if state, ok := l[account.ID]; ok {
		return state
	}
	return contract.McpSignInUnknown
}

// Registry is the registry of entries over sources. The caller passes the production ones, mcpsource.All: only
// cmd/faro and test files may import an adapter (INV-1).
func Registry(t testing.TB, sources map[contract.McpSourceKind]mcp.Source, entries ...contract.McpRegistryEntry) mcp.Registry {
	t.Helper()
	r, err := mcp.New(contract.McpRegistry{Servers: entries}, sources)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Entry is a row of kind source that workTypes may name; an empty url leaves the member out.
func Entry(name string, source contract.McpSourceKind, url string, workTypes ...contract.Key) contract.McpRegistryEntry {
	e := contract.McpRegistryEntry{Name: contract.McpServerName(name), Source: source, WorkTypes: workTypes}
	if url != "" {
		u := contract.McpServerURL(url)
		e.URL = &u
	}
	return e
}

// Kinds are every credential kind, what Claude's runner gives a turn.
func Kinds() []contract.McpSourceKind {
	return []contract.McpSourceKind{contract.McpSourceKindNone, contract.McpSourceKindSecretFile,
		contract.McpSourceKindAccountLogin, contract.McpSourceKindClient}
}

// SignIn makes home an owner-only directory in which Claude's CLI is signed in to server at url.
// The document is the CLI's .credentials.json as far as faro reads it: one mcpOAuth member per server, each naming
// its serverName and serverUrl. It is written from the CLI's known layout, not from a recorded sign-in; the first
// host run confirms it, and this function is then the one place to correct.
func SignIn(t testing.TB, home, server, url string) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"mcpOAuth": map[string]any{server + "|0123456789abcdef": map[string]any{
		"serverName": server, "serverUrl": url, "clientId": "fixture-client",
		"accessToken": "fixture-access", "refreshToken": "fixture-refresh", "expiresAt": 4102444800000,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".credentials.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
