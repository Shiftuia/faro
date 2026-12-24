package mcpsource

import (
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// Logins reads whether an account's CLI is signed in to a server. The composition root answers it from its runner
// registry, so no source names a CLI.
type Logins interface {
	MCPSignIn(account contract.Account, server contract.McpServerName, url contract.McpServerURL) contract.McpSignIn
}

// accountLogin reaches a server with the sign-in the account's own CLI holds; faro never sees the credential.
type accountLogin struct {
	registered
	logins Logins
}

func (accountLogin) Check(entry contract.McpRegistryEntry) error { return check(entry, false) }

func (accountLogin) Access(entry contract.McpRegistryEntry, _ mcp.Session) contract.AgentSpecMcpServersElem {
	server := access(entry)
	server.AccountLogin = true
	return server
}

func (a accountLogin) SignIn(entry contract.McpRegistryEntry, account contract.Account) *contract.McpSignIn {
	state := a.logins.MCPSignIn(account, entry.Name, *entry.URL)
	return &state
}
