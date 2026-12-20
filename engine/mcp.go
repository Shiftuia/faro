package engine

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
)

// redactedToken stands for a bearer token in everything faro stores or shows (task-spec.v1 mcp_servers): the
// token itself lives only in its owner-only file, for the task's life.
const redactedToken = "redacted"

// SetMCPCLIs names the CLIs whose runner gives a turn the MCP servers its job names; intake refuses a task naming
// mcp_servers unless every route of its agent stages is on one of them, and none is until it is called. The
// composition root sets it before Run from its runner registry, so the engine never names a CLI.
func (e *Engine) SetMCPCLIs(clis []contract.CLI) { e.mcpCLIs = slices.Clone(clis) }

// mcpServersRefusal checks each entry of a client-result spec's mcp_servers against the semantic rules of
// task-spec.v1: names of ASCII letters, digits, '-' and '_', each once; an absolute http(s) URL with a host; a
// token of visible ASCII only (it becomes a header value). It reads the spec alone.
func mcpServersRefusal(spec contract.TaskSpec) *Refusal {
	var details []contract.ErrorDetailsElem
	seen := make(map[contract.McpServerName]bool, len(spec.McpServers))
	bad := func(i int, member, message string) {
		details = append(details, contract.ErrorDetailsElem{
			Path: "/mcp_servers/" + strconv.Itoa(i) + "/" + member, Keyword: "format", Message: message})
	}
	for i, s := range spec.McpServers {
		switch {
		case !visibleASCII(string(s.Name), nameByte):
			bad(i, "name", "an MCP server name holds ASCII letters, digits, '-' and '_'")
		case seen[s.Name]:
			details = append(details, contract.ErrorDetailsElem{Path: "/mcp_servers/" + strconv.Itoa(i) + "/name",
				Keyword: "uniqueItems", Message: "an MCP server name is listed twice"})
		}
		seen[s.Name] = true
		if !httpURL(string(s.URL)) {
			bad(i, "url", "an MCP server url is an absolute http or https URL with a host")
		}
		if !visibleASCII(s.BearerToken, func(byte) bool { return true }) {
			bad(i, "bearer_token", "an MCP server token holds visible ASCII only")
		}
	}
	if len(details) == 0 {
		return nil
	}
	r := refuse(contract.ErrorCodeSchemaInvalid, details[0].Message)
	r.Details = details
	return r
}

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

// visibleASCII reports a non-empty string of visible ASCII bytes (no space, no control) that all satisfy ok.
func visibleASCII(s string, ok func(byte) bool) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] <= ' ' || s[i] >= 0x7f || !ok(s[i]) {
			return false
		}
	}
	return true
}

func httpURL(raw string) bool {
	if !visibleASCII(raw, func(byte) bool { return true }) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

// refuseMCPRoutes refuses a spec naming MCP servers when any route its agent stages could take runs on a CLI whose
// runner gives a turn none: the run would otherwise start without the servers the client counts on. Routes are
// those routing would try now (queue.ConfiguredRoutes); a later config change that adds one is the runner's own
// refusal at start.
func (w *writer) refuseMCPRoutes(spec contract.TaskSpec, decl contract.WorkType) *Refusal {
	if len(spec.McpServers) == 0 {
		return nil
	}
	for _, stage := range decl.Stages {
		if stage.Agent == nil {
			continue
		}
		role := stage.Agent.Role
		if spec.Role != nil && stage.Agent.RoleOverride {
			role = *spec.Role
		}
		t := queue.Task{WorkType: decl.Name, Stage: stage.ID, Role: role, Tier: spec.Tier, Model: task.RequestFor(spec, stage.Agent)}
		for _, route := range queue.ConfiguredRoutes(w.cfg, w.roles, w.models, t) {
			if !slices.Contains(w.e.mcpCLIs, route.CLI) {
				detail := "stage " + string(stage.ID) + " may run on " + string(route.CLI) + ", which gives a turn no MCP servers"
				r := refuse(contract.ErrorCodeOptionNotAllowed, detail)
				r.Details = []contract.ErrorDetailsElem{{Path: "/mcp_servers", Keyword: "cli", Message: detail}}
				return r
			}
		}
	}
	return nil
}

// withRedactedMCP is spec with every bearer token replaced by redactedToken, the form that is stored.
func withRedactedMCP(spec contract.TaskSpec) contract.TaskSpec {
	spec.McpServers = slices.Clone(spec.McpServers)
	for i := range spec.McpServers {
		spec.McpServers[i].BearerToken = redactedToken
	}
	return spec
}

// placeMCPTokens writes each server's token to its owner-only file under the task's own directory, the path the
// job names (task.MCPTokenFile).
func placeMCPTokens(runRoot contract.AbsPath, id contract.UUID, servers []contract.TaskSpecMcpServersElem) error {
	for _, s := range servers {
		if err := os.MkdirAll(string(task.MCPTokenDir(runRoot, id)), 0o700); err != nil {
			return err
		}
		path := string(task.MCPTokenFile(runRoot, id, s.Name))
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = file.WriteString(s.BearerToken)
		if cerr := file.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// dropMCPTokens removes the token directory of each task that ended in the committed transaction. A failure is
// logged, never the task's: the end is already durable.
// shortcut: a removal that fails or a crash before it leaves the file until the host cleans <run_root>/mcp; the
// maintenance sweep of closed tasks should take it (found item).
func (e *Engine) dropMCPTokens(ended []contract.UUID) {
	for _, id := range ended {
		dir := string(task.MCPTokenDir(e.Config().Server.RunRoot, id))
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("mcp_token_removal_failed", "path", dir, "error", fmt.Sprint(err))
		}
	}
}
