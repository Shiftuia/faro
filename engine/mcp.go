package engine

import (
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
)

// redactedToken stands for a bearer token in everything faro stores or shows (task-spec.v1 mcp): the token itself
// lives only in its owner-only file, for the task's life.
const redactedToken = "redacted"

// SetMCPCLIs names the credential kinds each CLI's runner can give a turn; a CLI not listed gives no MCP server,
// and none is listed until it is called. The composition root sets it before Run from its runner registry, so the
// engine never names a CLI.
func (e *Engine) SetMCPCLIs(clis map[contract.CLI][]contract.McpSourceKind) {
	e.mcpCLIs = maps.Clone(clis)
}

// SetMCPRegistry hands the registry the process started with to the engine, before anything is served or
// scheduled; every later change comes with a Reload.
func (e *Engine) SetMCPRegistry(registry mcp.Registry) {
	next := *e.applied.Load()
	next.registry = registry
	e.applied.Store(&next)
}

// MCPRegistry is the MCP registry new work is judged by now, with Config.
func (e *Engine) MCPRegistry() mcp.Registry { return e.applied.Load().registry }

// mcpRefusal is a refusal about the member at path of the spec's mcp.
func mcpRefusal(code contract.ErrorCode, path, keyword, detail string) *Refusal {
	r := refuse(code, detail)
	r.Details = []contract.ErrorDetailsElem{{Path: path, Keyword: keyword, Message: detail}}
	return r
}

func mcpPath(i int, member string) string { return "/mcp/" + strconv.Itoa(i) + member }

// refuseMCP is the one judgement of the MCP servers a spec names (ADR 0038): the work type takes them, each name
// is one registry entry its work type and roles may request, the element fits the entry's credential kind, and
// every route an agent stage could take gives that kind. An account not yet signed in is not refused: a held task
// may run long after, and the turn then fails by name.
func (w *writer) refuseMCP(spec contract.TaskSpec, decl contract.WorkType) *Refusal {
	if len(spec.Mcp) == 0 {
		return nil
	}
	if !decl.Intake.Mcp {
		return mcpRefusal(contract.ErrorCodeOptionNotAllowed, "/mcp", "intake", "this work type takes no MCP servers")
	}
	if refusal := refuseMCPNames(spec.Mcp); refusal != nil {
		return refusal
	}
	entries := make([]contract.McpRegistryEntry, len(spec.Mcp))
	for i, given := range spec.Mcp {
		entry, ok := w.registry.Lookup(given.Name)
		if !ok {
			return mcpRefusal(contract.ErrorCodeUnknownMcpServer, mcpPath(i, "/name"), "registry",
				"the MCP registry holds no server "+string(given.Name))
		}
		entries[i] = entry
	}
	for _, stage := range decl.Stages {
		if stage.Agent == nil {
			continue
		}
		role := stage.Agent.Role
		if spec.Role != nil && stage.Agent.RoleOverride {
			role = *spec.Role
		}
		for i, entry := range entries {
			if !mcp.MayRequest(entry, decl.Name, role) {
				return mcpRefusal(contract.ErrorCodeOptionNotAllowed, mcpPath(i, ""), "registry",
					"work type "+string(decl.Name)+" in role "+string(role)+" may not request MCP server "+string(entry.Name))
			}
		}
	}
	for i, entry := range entries {
		if misfits := w.registry.Source(entry).Admit(spec.Mcp[i]); len(misfits) > 0 {
			r := refuse(contract.ErrorCodeSchemaInvalid, "MCP server "+string(entry.Name)+": "+misfits[0].Message)
			for _, m := range misfits {
				r.Details = append(r.Details, contract.ErrorDetailsElem{
					Path: mcpPath(i, "/"+m.Member), Keyword: "source", Message: m.Message})
			}
			return r
		}
	}
	return w.refuseMCPRoutes(spec, decl, entries)
}

// refuseMCPNames refuses names no registry can hold and a name listed twice.
func refuseMCPNames(given []contract.TaskSpecMcpElem) *Refusal {
	seen := make(map[contract.McpServerName]bool, len(given))
	for i, s := range given {
		switch {
		case !mcp.ValidName(s.Name):
			return mcpRefusal(contract.ErrorCodeSchemaInvalid, mcpPath(i, "/name"), "format", mcp.NameRule)
		case seen[s.Name]:
			return mcpRefusal(contract.ErrorCodeSchemaInvalid, mcpPath(i, "/name"), "uniqueItems",
				"an MCP server name is listed twice")
		}
		seen[s.Name] = true
	}
	return nil
}

// refuseMCPRoutes refuses a spec when any route its agent stages could take cannot give a named server: the run
// would otherwise start without what the client counts on. Routes are those routing would try now
// (queue.ConfiguredRoutes); a later config change that adds one is the runner's own refusal at start.
func (w *writer) refuseMCPRoutes(spec contract.TaskSpec, decl contract.WorkType, entries []contract.McpRegistryEntry) *Refusal {
	refused := func(keyword, detail string) *Refusal {
		return mcpRefusal(contract.ErrorCodeOptionNotAllowed, "/mcp", keyword, detail)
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
			i := slices.IndexFunc(w.cfg.Routing.Accounts, func(a contract.Account) bool { return a.ID == route.AccountID })
			for _, entry := range entries {
				if !slices.Contains(w.e.mcpCLIs[route.CLI], entry.Source) {
					return refused("cli", "stage "+string(stage.ID)+" may run on "+string(route.CLI)+
						", which gives a turn no MCP server of source "+string(entry.Source))
				}
				login := w.registry.Source(entry).Access(entry, mcp.Session{}).AccountLogin
				if login && (i < 0 || w.cfg.Routing.Accounts[i].McpHome == nil) {
					return refused("account", "stage "+string(stage.ID)+" may run on account "+string(route.AccountID)+
						", which has no mcp_home to hold a sign-in to "+string(entry.Name))
				}
			}
		}
	}
	return nil
}

// withRedactedMCP is spec with every bearer token replaced by redactedToken, the form that is stored.
func withRedactedMCP(spec contract.TaskSpec) contract.TaskSpec {
	spec.Mcp = slices.Clone(spec.Mcp)
	for i := range spec.Mcp {
		if spec.Mcp[i].BearerToken != nil {
			redacted := redactedToken
			spec.Mcp[i].BearerToken = &redacted
		}
	}
	return spec
}

// suppliedMCPToken reports whether a task brought a token of its own for any server it names.
func suppliedMCPToken(spec contract.TaskSpec) bool {
	return slices.ContainsFunc(spec.Mcp, func(s contract.TaskSpecMcpElem) bool { return s.BearerToken != nil })
}

// placeMCPTokens writes each token the task supplied to its owner-only file under the task's own directory, the
// path the job names (task.MCPTokenFile).
func placeMCPTokens(runRoot contract.AbsPath, id contract.UUID, servers []contract.TaskSpecMcpElem) error {
	for _, s := range servers {
		if s.BearerToken == nil {
			continue
		}
		if err := os.MkdirAll(string(task.MCPTokenDir(runRoot, id)), 0o700); err != nil {
			return err
		}
		path := string(task.MCPTokenFile(runRoot, id, s.Name))
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = file.WriteString(*s.BearerToken)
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
