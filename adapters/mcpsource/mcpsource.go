// Package mcpsource holds the credential sources of the MCP registry, one per kind behind mcp.Source. The kinds
// that carry nothing of their own share the rules here: the url is the registry's and a task gives only the name.
package mcpsource

import (
	"errors"
	"net/url"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// All is one source per kind; account sign-ins are read through logins.
func All(logins Logins) map[contract.McpSourceKind]mcp.Source {
	return map[contract.McpSourceKind]mcp.Source{
		contract.McpSourceKindNone:         none{},
		contract.McpSourceKindSecretFile:   secretFile{},
		contract.McpSourceKindAccountLogin: accountLogin{logins: logins},
		contract.McpSourceKindClient:       client{},
	}
}

// registered is the part of a source whose server the registry alone describes.
type registered struct{}

// Admit refuses what only a client-minted entry takes from the task.
func (registered) Admit(given contract.TaskSpecMcpElem) []mcp.Misfit {
	var out []mcp.Misfit
	const own = "the registry holds this server's url and credential"
	if given.URL != nil {
		out = append(out, mcp.Misfit{Member: "url", Message: own})
	}
	if given.BearerToken != nil {
		out = append(out, mcp.Misfit{Member: "bearer_token", Message: own})
	}
	return out
}

// SignIn is nil: there is no account sign-in to read.
func (registered) SignIn(contract.McpRegistryEntry, contract.Account) *contract.McpSignIn { return nil }

// check is the row rule of a registered server: a url, and no secret_file unless the kind reads one.
func check(entry contract.McpRegistryEntry, wantsSecret bool) error {
	switch {
	case entry.URL == nil || !httpURL(string(*entry.URL)):
		return errors.New("url: " + urlRule)
	case !wantsSecret && entry.SecretFile != nil:
		return errors.New("secret_file belongs to source secret_file alone")
	case wantsSecret && entry.SecretFile == nil:
		return errors.New("secret_file is required")
	}
	return nil
}

func access(entry contract.McpRegistryEntry) contract.AgentSpecMcpServersElem {
	return contract.AgentSpecMcpServersElem{Name: entry.Name, URL: *entry.URL}
}

const urlRule = "an MCP server url is an absolute http or https URL with a host"

func httpURL(raw string) bool {
	if !visibleASCII(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// visibleASCII reports a non-empty string of visible ASCII bytes (no space, no control): what a header value takes.
func visibleASCII(s string) bool {
	for i := range len(s) {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return s != ""
}
