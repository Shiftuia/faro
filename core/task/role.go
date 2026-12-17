package task

import (
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// RoleRefusal is why a role cannot serve a stage: the typed code intake answers and the detail it names.
type RoleRefusal struct {
	Code   contract.ErrorCode
	Detail string
}

// CheckRole is why role id, as roles (agent-skills at the commit read) holds it, cannot run a stage of
// workType under cfg, nil when it can. Intake and the scheduler share it, so a role a push to main made
// unusable is refused at the door and, for work already taken, left waiting, never run.
func CheckRole(cfg contract.Config, roles map[string]contract.RoleBridge, id string, workType contract.Key) *RoleRefusal {
	bridge, ok := roles[id]
	if !ok {
		return &RoleRefusal{contract.ErrorCodeUnknownRole, "unknown role " + id}
	}
	if !slices.Contains(bridge.WorkTypes, workType) {
		return &RoleRefusal{contract.ErrorCodeRoleIncompatible, "the role does not allow this work type"}
	}
	if why := cfg.Roles.RwRefusal(id, bridge.PermissionCeiling); why != "" {
		return &RoleRefusal{contract.ErrorCodeRoleIncompatible, why}
	}
	// A default model that declares third-party terms would dead-end every repo without a ceiling (ADR 0037).
	if dm := bridge.DefaultModel; dm != nil && dm.DataUse != nil {
		return &RoleRefusal{contract.ErrorCodeRoleIncompatible, "role " + id + " default_model declares data_use, which a role default may not"}
	}
	if dm := bridge.DefaultModel; dm != nil && !slices.ContainsFunc(cfg.Routing.Accounts, func(a contract.Account) bool {
		return a.Enabled && a.CLI == dm.CLI
	}) {
		return &RoleRefusal{contract.ErrorCodeRoleIncompatible, "role " + id + " default_model names cli " + string(dm.CLI) + ", which has no enabled account"}
	}
	if bridge.Image != nil {
		if *bridge.Image == graph.ReservedToolchainImageKey {
			return &RoleRefusal{contract.ErrorCodeRoleIncompatible, "role " + id + " image " + string(*bridge.Image) + " is reserved for the repo's own toolchain"}
		}
		if _, ok := cfg.Images[string(*bridge.Image)]; !ok {
			return &RoleRefusal{contract.ErrorCodeRoleIncompatible, "role " + id + " image " + string(*bridge.Image) + " has no [images." + string(*bridge.Image) + "] row"}
		}
	}
	return nil
}
