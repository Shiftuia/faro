// Package mcp is the MCP registry (ADR 0038): every MCP server a task can be given is a named entry, and how a
// session reaches it is the entry's credential source, behind the port Source.
package mcp

import (
	"errors"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

// Source is one credential kind.
type Source interface {
	// Check reports whether a registry row of this kind is usable; its error says why and never shows a secret.
	Check(entry contract.McpRegistryEntry) error
	// Admit reports each member of a task's element that does not fit this kind.
	Admit(given contract.TaskSpecMcpElem) []Misfit
	// Access is what a session needs to reach entry: its url and at most one credential reference, never a secret's
	// value. It does no IO.
	Access(entry contract.McpRegistryEntry, session Session) contract.AgentSpecMcpServersElem
	// SignIn is the state of account's sign-in to entry, nil for a kind that needs none.
	SignIn(entry contract.McpRegistryEntry, account contract.Account) *contract.McpSignIn
}

// Misfit is one member of a task's element its entry's kind refuses; Message never shows the value.
type Misfit struct{ Member, Message string }

// Session is what a task brought for one entry it named.
type Session struct {
	Given contract.TaskSpecMcpElem
	// TokenFile is where intake placed the token Given carried, if it carried one.
	TokenFile contract.AbsPath
}

// Registry is the entries in force, each with its source. The zero value is empty.
type Registry struct {
	entries []contract.McpRegistryEntry
	sources map[contract.McpSourceKind]Source
}

// New checks every row of doc and names the first bad one.
func New(doc contract.McpRegistry, sources map[contract.McpSourceKind]Source) (Registry, error) {
	r := Registry{entries: slices.Clone(doc.Servers), sources: sources}
	seen := make(map[contract.McpServerName]bool, len(r.entries))
	for _, e := range r.entries {
		var err error
		source, known := sources[e.Source]
		switch {
		case !ValidName(e.Name):
			err = errors.New(NameRule)
		case seen[e.Name]:
			err = errors.New("the name is listed twice")
		case len(e.WorkTypes) == 0 && len(e.Roles) == 0:
			err = errors.New("nobody may request it: give work_types or roles")
		case !known:
			err = errors.New("unknown source " + string(e.Source))
		default:
			err = source.Check(e)
		}
		if err != nil {
			return Registry{}, errors.New("mcp server " + string(e.Name) + ": " + err.Error())
		}
		seen[e.Name] = true
	}
	return r, nil
}

// Entries are the registry's rows in file order.
func (r Registry) Entries() []contract.McpRegistryEntry { return slices.Clone(r.entries) }

// Names are the entries' names in file order.
func (r Registry) Names() []contract.McpServerName {
	names := make([]contract.McpServerName, len(r.entries))
	for i, e := range r.entries {
		names[i] = e.Name
	}
	return names
}

// Lookup finds an entry by its exact name.
func (r Registry) Lookup(name contract.McpServerName) (contract.McpRegistryEntry, bool) {
	i := slices.IndexFunc(r.entries, func(e contract.McpRegistryEntry) bool { return e.Name == name })
	if i < 0 {
		return contract.McpRegistryEntry{}, false
	}
	return r.entries[i], true
}

// Source is the credential source of an entry this registry holds.
func (r Registry) Source(entry contract.McpRegistryEntry) Source { return r.sources[entry.Source] }

// MayRequest reports whether a turn of role in a task of workType may be given entry: each list the entry has must
// hold its member, and an entry with neither list is nobody's.
func MayRequest(entry contract.McpRegistryEntry, workType, role contract.Key) bool {
	if len(entry.WorkTypes) == 0 && len(entry.Roles) == 0 {
		return false
	}
	return (len(entry.WorkTypes) == 0 || slices.Contains(entry.WorkTypes, workType)) &&
		(len(entry.Roles) == 0 || slices.Contains(entry.Roles, role))
}

// NameRule says what ValidName accepts.
const NameRule = "an MCP server name holds ASCII letters, digits, '-' and '_'"

// ValidName reports a name a CLI can carry in its tool names.
func ValidName(name contract.McpServerName) bool {
	for i := range len(name) {
		c := name[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return name != ""
}
