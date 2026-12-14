package task

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// A role image must name a configured row, and repo-toolchain stays reserved even when an owner configures a row
// under that key; rw is the owner's, listed in roles.rw_allowed.
func TestCheckRoleRefusesWhatAgentSkillsMayNotAsk(t *testing.T) {
	reserved, ghost := graph.ReservedToolchainImageKey, contract.Key("ghost")
	cfg := contract.Config{
		Images:  contract.ConfigImages{string(reserved): {Ref: "x"}},
		Roles:   contract.ConfigRoles{RwAllowed: []contract.Key{"dev"}},
		Routing: contract.ConfigRouting{Accounts: []contract.Account{{ID: "a", CLI: "subscription", Enabled: true}}},
	}
	ro, rw := []contract.Permission{contract.PermissionRo}, []contract.Permission{contract.PermissionRo, contract.PermissionRw}
	roles := map[string]contract.RoleBridge{
		"ok":       {PermissionCeiling: ro, WorkTypes: []contract.Key{"research"}},
		"dev":      {PermissionCeiling: rw, WorkTypes: []contract.Key{"research"}},
		"sneaky":   {PermissionCeiling: rw, WorkTypes: []contract.Key{"research"}},
		"reserved": {PermissionCeiling: ro, WorkTypes: []contract.Key{"research"}, Image: &reserved},
		"typo":     {PermissionCeiling: ro, WorkTypes: []contract.Key{"research"}, DefaultModel: &contract.Candidate{CLI: "subscripton"}},
		"model":    {PermissionCeiling: ro, WorkTypes: []contract.Key{"research"}, DefaultModel: &contract.Candidate{CLI: "subscription"}},
		"ghostly":  {PermissionCeiling: ro, WorkTypes: []contract.Key{"research"}, Image: &ghost},
	}
	for _, c := range []struct {
		role, workType string
		code           contract.ErrorCode
		names          string
	}{
		{"ok", "research", "", ""},
		{"dev", "research", "", ""},
		{"nobody", "research", contract.ErrorCodeUnknownRole, "nobody"},
		{"ok", "other", contract.ErrorCodeRoleIncompatible, "work type"},
		{"sneaky", "research", contract.ErrorCodeRoleIncompatible, "rw_allowed"},
		{"reserved", "research", contract.ErrorCodeRoleIncompatible, "reserved"},
		{"typo", "research", contract.ErrorCodeRoleIncompatible, "default_model"},
		{"model", "research", "", ""},
		{"ghostly", "research", contract.ErrorCodeRoleIncompatible, "ghost"},
	} {
		got := CheckRole(cfg, roles, c.role, contract.Key(c.workType))
		switch {
		case c.code == "" && got != nil:
			t.Errorf("%s refused: %+v", c.role, got)
		case c.code != "" && (got == nil || got.Code != c.code || !strings.Contains(got.Detail, c.names)):
			t.Errorf("%s = %+v, want %s naming %q", c.role, got, c.code, c.names)
		}
	}
}
