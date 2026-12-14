package engine

import (
	"context"
	"sync"

	"github.com/Shiftuia/faro/contract"
)

// fakeRoles is a Roles whose commit and bridges a test moves, as a push to agent-skills main does.
type fakeRoles struct {
	mu      sync.Mutex
	commit  contract.GitSHA
	bridges map[string]contract.RoleBridge
}

// researchRoles is the port at commit with the research role alone, read-only.
func researchRoles(commit contract.GitSHA) *fakeRoles {
	return &fakeRoles{commit: commit, bridges: map[string]contract.RoleBridge{"research": {
		PermissionCeiling: []contract.Permission{contract.PermissionRo}, WorkTypes: []contract.Key{"research"},
	}}}
}

func (r *fakeRoles) Current(context.Context) (contract.GitSHA, map[string]contract.RoleBridge, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]contract.RoleBridge, len(r.bridges))
	for id, b := range r.bridges {
		out[id] = b
	}
	return r.commit, out, nil
}

func (r *fakeRoles) push(commit contract.GitSHA) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commit = commit
}
