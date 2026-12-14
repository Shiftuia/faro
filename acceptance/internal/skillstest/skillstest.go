// Package skillstest is the agent-skills port the engine fixtures run on: one commit and the role
// bridges its role.yaml files hold, which a test moves the way a push to agent-skills main would.
package skillstest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/Shiftuia/faro/contract"
)

// Roles is a fake engine.Roles. The zero value is not usable; New builds one.
type Roles struct {
	mu      sync.Mutex
	commit  contract.GitSHA
	bridges map[string]contract.RoleBridge
	calls   int
}

// New is the port naming commit, with bridges as its roles there.
func New(commit string, bridges map[string]contract.RoleBridge) *Roles {
	return &Roles{commit: contract.GitSHA(commit), bridges: clone(bridges)}
}

// Pinned is the port naming commit with research's bridge alone, the role the example config bound.
func Pinned(commit string) *Roles { return New(commit, Research()) }

// Current is the commit and bridges the port names now, as copies a caller may change.
func (r *Roles) Current(context.Context) (contract.GitSHA, map[string]contract.RoleBridge, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.commit, clone(r.bridges), nil
}

// Push moves the port to commit with bridges, as a push to the agent-skills ref does.
func (r *Roles) Push(commit string, bridges map[string]contract.RoleBridge) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commit, r.bridges = contract.GitSHA(commit), clone(bridges)
}

// Bridges is a copy of the bridges the port names now.
func (r *Roles) Bridges() map[string]contract.RoleBridge {
	r.mu.Lock()
	defer r.mu.Unlock()
	return clone(r.bridges)
}

// Commit is the commit the port names now.
func (r *Roles) Commit() contract.GitSHA {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.commit
}

// Calls is how many times Current was asked.
func (r *Roles) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// Bridge is a role bridge with ceiling serving workTypes, no default model and no image.
func Bridge(ceiling []contract.Permission, workTypes ...contract.Key) contract.RoleBridge {
	return contract.RoleBridge{PermissionCeiling: slices.Clone(ceiling), WorkTypes: slices.Clone(workTypes)}
}

// RO is a read-only role bridge serving workTypes.
func RO(workTypes ...contract.Key) contract.RoleBridge {
	return Bridge([]contract.Permission{contract.PermissionRo}, workTypes...)
}

// RW is a role bridge whose ceiling holds ro and rw, serving workTypes.
func RW(workTypes ...contract.Key) contract.RoleBridge {
	return Bridge([]contract.Permission{contract.PermissionRo, contract.PermissionRw}, workTypes...)
}

// Research is research's bridge as the example config bound it: ro, no default model, research only.
func Research() map[string]contract.RoleBridge {
	return map[string]contract.RoleBridge{"research": RO("research")}
}

// With is bridges with each of extra added or replaced.
func With(bridges map[string]contract.RoleBridge, extra map[string]contract.RoleBridge) map[string]contract.RoleBridge {
	out := clone(bridges)
	for id, b := range extra {
		out[id] = cloneBridge(b)
	}
	return out
}

// Commit40 is a 40-hex commit id made of c.
func Commit40(c byte) string { return strings.Repeat(string(c), 40) }

// Manifest is roles/<id>/role.yaml for a role with one instruction file, instructions.md, no skills and bridge.
func Manifest(id string, bridge contract.RoleBridge) string {
	var b strings.Builder
	fmt.Fprintf(&b, "version: '1'\nid: %s\nstatus: active\ndescription: Fixture role %s\ninstructions: [instructions.md]\nskills: []\n", id, id)
	b.WriteString(BridgeYAML(bridge))
	return b.String()
}

// BridgeYAML is the bridge keys of a role.yaml: work_types and permission_ceiling, then default_model and image
// when bridge has them.
func BridgeYAML(bridge contract.RoleBridge) string {
	var b strings.Builder
	fmt.Fprintf(&b, "work_types: [%s]\n", join(bridge.WorkTypes))
	fmt.Fprintf(&b, "permission_ceiling: [%s]\n", join(bridge.PermissionCeiling))
	if m := bridge.DefaultModel; m != nil {
		fmt.Fprintf(&b, "default_model: {cli: %s, model: %s, effort: %s}\n", m.CLI, m.Model, m.Effort)
	}
	if bridge.Image != nil {
		fmt.Fprintf(&b, "image: %s\n", *bridge.Image)
	}
	return b.String()
}

func join[T ~string](values []T) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		parts = append(parts, string(v))
	}
	return strings.Join(parts, ", ")
}

func clone(bridges map[string]contract.RoleBridge) map[string]contract.RoleBridge {
	out := make(map[string]contract.RoleBridge, len(bridges))
	for _, id := range slices.Sorted(maps.Keys(bridges)) {
		out[id] = cloneBridge(bridges[id])
	}
	return out
}

func cloneBridge(b contract.RoleBridge) contract.RoleBridge {
	out := contract.RoleBridge{PermissionCeiling: slices.Clone(b.PermissionCeiling), WorkTypes: slices.Clone(b.WorkTypes)}
	if b.DefaultModel != nil {
		m := *b.DefaultModel
		out.DefaultModel = &m
	}
	if b.Image != nil {
		img := *b.Image
		out.Image = &img
	}
	return out
}
