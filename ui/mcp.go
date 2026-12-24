package ui

import (
	"net/http"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

const schemaMCP = "faro/api-read.v1#/$defs/mcp_list"

// mcpView is the MCP page: one row per registry entry, or the one error of a read that did not become a usable list.
type mcpView struct {
	Error string
	Rows  []mcpRow
}

type mcpRow struct {
	Name, URL, Kind, WorkTypes, Roles string
	Accounts                          []mcpAccount
}

type mcpAccount struct{ Account, State string }

// mcpKinds are the credential kinds in words.
var mcpKinds = map[contract.McpSourceKind]string{
	contract.McpSourceKindNone:         "no credential",
	contract.McpSourceKindSecretFile:   "secret file",
	contract.McpSourceKindAccountLogin: "account sign-in (OAuth)",
	contract.McpSourceKindClient:       "given by the client",
}

// mcpServers renders /ui/mcp, the registry read-only, from the MCP read.
func (s *server) mcpServers(w http.ResponseWriter, r *http.Request) {
	list, fail := fetch[contract.McpList](r.Context(), s.reads, authHeader(r), "/v1/mcp", schemaMCP)
	switch {
	case fail == nil:
		s.renderPage(w, r, "mcp.html", buildMCP(list))
	case isAuthFailure(fail.status):
		s.smallStatus(w, r, fail.status)
	default:
		s.renderPage(w, r, "mcp.html", mcpView{Error: fail.message})
	}
}

func buildMCP(list contract.McpList) mcpView {
	rows := make([]mcpRow, len(list.Servers))
	for i, e := range list.Servers {
		rows[i] = mcpRow{
			Name: string(e.Name), URL: "the task's own", Kind: mcpKinds[e.Source],
			WorkTypes: joinWords(e.WorkTypes), Roles: joinWords(e.Roles),
		}
		if e.URL != nil {
			rows[i].URL = string(*e.URL)
		}
		if rows[i].WorkTypes == "" {
			rows[i].WorkTypes = "any"
		}
		if rows[i].Roles == "" {
			rows[i].Roles = "any"
		}
		for _, a := range e.Accounts {
			rows[i].Accounts = append(rows[i].Accounts, mcpAccount{
				Account: string(a.Account), State: strings.ReplaceAll(string(a.SignIn), "_", " "),
			})
		}
	}
	return mcpView{Rows: rows}
}
