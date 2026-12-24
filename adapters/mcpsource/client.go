package mcpsource

import (
	"errors"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// client reaches a server the requesting client mints for its task: the task brings the url and the token.
type client struct{}

func (client) Check(entry contract.McpRegistryEntry) error {
	if entry.URL != nil || entry.SecretFile != nil {
		return errors.New("source client takes no url or secret_file: each task gives its own")
	}
	return nil
}

func (client) Admit(given contract.TaskSpecMcpElem) []mcp.Misfit {
	var out []mcp.Misfit
	if given.URL == nil || !httpURL(string(*given.URL)) {
		out = append(out, mcp.Misfit{Member: "url", Message: urlRule})
	}
	if given.BearerToken == nil || !visibleASCII(*given.BearerToken) {
		out = append(out, mcp.Misfit{Member: "bearer_token", Message: "an MCP server token holds visible ASCII only"})
	}
	return out
}

func (client) Access(entry contract.McpRegistryEntry, session mcp.Session) contract.AgentSpecMcpServersElem {
	server := contract.AgentSpecMcpServersElem{Name: entry.Name}
	// An entry turned client under an open task that gave no url: the runner then refuses the empty url.
	if session.Given.URL != nil {
		server.URL = *session.Given.URL
		server.TokenFile = &session.TokenFile
	}
	return server
}

func (client) SignIn(contract.McpRegistryEntry, contract.Account) *contract.McpSignIn { return nil }
