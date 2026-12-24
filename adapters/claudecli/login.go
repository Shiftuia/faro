package claudecli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

const (
	// credentialsFile is where the CLI keeps its sign-ins under its config directory.
	credentialsFile = ".credentials.json"
	// maxCredentialsBytes bounds the read of it: a turn may write the home it lives in.
	maxCredentialsBytes = 1 << 20
)

// MCPSignIn reads whether home holds the CLI's sign-in to server at url, without starting the CLI: a mcpOAuth
// member of that name and url holding a token. Whether the server still takes it, only a turn learns.
func (*Runner) MCPSignIn(home contract.AbsPath, server contract.McpServerName, url contract.McpServerURL) contract.McpSignIn {
	path := filepath.Join(string(home), credentialsFile)
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return contract.McpSignInSignedOut
	case err != nil || !info.Mode().IsRegular() || info.Size() > maxCredentialsBytes:
		return contract.McpSignInUnknown
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return contract.McpSignInUnknown
	}
	var held struct {
		MCPOAuth map[string]struct {
			ServerName   string `json:"serverName"`
			ServerURL    string `json:"serverUrl"`
			AccessToken  string `json:"accessToken"`
			RefreshToken string `json:"refreshToken"`
		} `json:"mcpOAuth"`
	}
	if json.Unmarshal(raw, &held) != nil {
		return contract.McpSignInUnknown
	}
	for _, s := range held.MCPOAuth {
		if s.ServerName == string(server) && s.ServerURL == string(url) && (s.AccessToken != "" || s.RefreshToken != "") {
			return contract.McpSignInSignedIn
		}
	}
	return contract.McpSignInSignedOut
}

// usesSignIn reports a server the CLI reaches with a sign-in of its own.
func usesSignIn(servers []contract.AgentSpecMcpServersElem) bool {
	return slices.ContainsFunc(servers, func(s contract.AgentSpecMcpServersElem) bool { return s.AccountLogin })
}

// runHome is the run's own CLI directory.
func runHome(job contract.Job) string { return filepath.Join(string(job.Paths.RunDir), "cli") }

// configHome is the CLI's config directory for job: the account's mcp_home when a server uses the account's
// sign-in, which the CLI keeps only there, else the run's own directory (ADR 0029, ADR 0038).
func configHome(job contract.Job) string {
	if agent := job.Spec.Agent; agent != nil && agent.McpHome != nil && usesSignIn(agent.McpServers) {
		return string(*agent.McpHome)
	}
	return runHome(job)
}

// checkSignIns refuses a turn whose account is not signed in to a server it names, before any process starts:
// the CLI would run it without that server's tools.
func (r *Runner) checkSignIns(agent *contract.AgentSpec) error {
	for _, s := range agent.McpServers {
		if !s.AccountLogin {
			continue
		}
		var home, why string
		switch {
		case agent.McpHome == nil:
			home, why = "<mcp_home>", "without an mcp_home"
		case worker.CheckMCPHome(string(*agent.McpHome)) != nil:
			home, why = string(*agent.McpHome), "without a usable home: "+worker.CheckMCPHome(string(*agent.McpHome)).Error()
		default:
			home = string(*agent.McpHome)
			switch r.MCPSignIn(*agent.McpHome, s.Name, s.URL) {
			case contract.McpSignInSignedIn:
				continue
			case contract.McpSignInSignedOut:
				why = "not signed in"
			case contract.McpSignInUnknown:
				why = "of unknown sign-in state, its credentials file unreadable"
			}
		}
		return fmt.Errorf("adapters/claudecli: %w: %s", worker.ErrMCPSignedOut, signInAdvice(agent.Route.AccountID, home, s.Name, why))
	}
	return nil
}

// signInAdvice names the server, the account and the command that signs it in.
func signInAdvice(account contract.Key, home string, server contract.McpServerName, why string) string {
	return fmt.Sprintf("MCP server %s: account %s is %s; as the faro user run %s=%s %s mcp login %s --no-browser",
		server, account, why, homeEnv, home, binary, server)
}
