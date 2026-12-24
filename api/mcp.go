package api

import (
	"net/http"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
)

// mcpRegistry is the registry in force, empty without one.
func (r reader) mcpRegistry() mcp.Registry {
	if r.deps.MCP == nil {
		return mcp.Registry{}
	}
	return r.deps.MCP()
}

func (r reader) mcpList(w http.ResponseWriter, req *http.Request) {
	if err := noParameters(req); err != nil {
		fail(w, req, invalid(err))
		return
	}
	answer(w, req, mcpListOf(r.mcpRegistry(), r.cfg()))
}

// mcpListOf is every entry in file order, with each account's sign-in where the entry's kind has one. It carries no
// secret nor the path of one.
func mcpListOf(registry mcp.Registry, cfg contract.Config) contract.McpList {
	list := contract.McpList{Schema: "faro.api.v1.mcp", Servers: []contract.McpEntry{}}
	for _, row := range registry.Entries() {
		entry := contract.McpEntry{
			Name: row.Name, Source: row.Source, URL: row.URL, Accounts: []contract.McpAccount{},
			WorkTypes: append([]contract.Key{}, row.WorkTypes...), Roles: append([]contract.Key{}, row.Roles...),
		}
		source := registry.Source(row)
		for _, account := range cfg.Routing.Accounts {
			if account.McpHome == nil {
				continue
			}
			if state := source.SignIn(row, account); state != nil {
				entry.Accounts = append(entry.Accounts, contract.McpAccount{Account: account.ID, SignIn: *state})
			}
		}
		list.Servers = append(list.Servers, entry)
	}
	return list
}
