package main

import (
	"context"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
)

// staticRoles is an engine.Roles that always names commit and the read-only research role.
type staticRoles string

var _ engine.Roles = staticRoles("")

func (r staticRoles) Current(context.Context) (contract.GitSHA, map[string]contract.RoleBridge, error) {
	return contract.GitSHA(r), map[string]contract.RoleBridge{"research": {
		PermissionCeiling: []contract.Permission{contract.PermissionRo}, WorkTypes: []contract.Key{"research"},
	}}, nil
}
