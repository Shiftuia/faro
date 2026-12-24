package main

import (
	"github.com/Shiftuia/faro/adapters/mcpsource"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/worker"
)

// runnerLogins answers the MCP sources' sign-in question from the runner registry: the account's own runner reads
// its mcp_home.
type runnerLogins map[contract.CLI]worker.Runner

var _ mcpsource.Logins = runnerLogins(nil)

func (l runnerLogins) MCPSignIn(account contract.Account, server contract.McpServerName, url contract.McpServerURL) contract.McpSignIn {
	runner, ok := l[account.CLI].(worker.MCPRunner)
	if !ok || account.McpHome == nil {
		return contract.McpSignInUnknown
	}
	return runner.MCPSignIn(*account.McpHome, server, url)
}

// loadMCPRegistry reads the registry file the configuration names; none named is the empty registry.
func loadMCPRegistry(cfg contract.Config, runners map[contract.CLI]worker.Runner) (mcp.Registry, error) {
	if cfg.McpRegistryFile == nil {
		return mcp.Registry{}, nil
	}
	return config.LoadMCPRegistry(string(*cfg.McpRegistryFile), mcpsource.All(runnerLogins(runners)))
}
