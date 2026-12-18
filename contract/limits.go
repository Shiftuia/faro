package contract

import "slices"

// MaxCheckTimeoutS is the largest [dev.check] timeout_s a repo contract may declare, one owner for the schema's
// maximum (repo-contract.v1): core sizes a check run's wall budget from it and Prepare names a timeout past it. A
// test of contract/decode pins it to the schema.
const MaxCheckTimeoutS = 14400

// RoleImageWorkType is the one work type whose roles may bring their own toolchain image (a `[roles.<id>]`
// bridge's `image`); core reads it here because a work type is data and core never names one.
const RoleImageWorkType Key = "agent.run"

// RwRefusal is why the role id whose role.yaml holds ceiling may not be used, or "": rw is the owner's policy
// (config roles.rw_allowed), never a role.yaml's own claim. Intake and prepare both ask it, so they cannot disagree.
func (r ConfigRoles) RwRefusal(id string, ceiling []Permission) string {
	if slices.Contains(ceiling, PermissionRw) && !slices.Contains(r.RwAllowed, Key(id)) {
		return "role " + id + " asks for rw in its role.yaml but is not listed in roles.rw_allowed"
	}
	return ""
}

// TurnDir is the directory an agent turn runs in: the task's workdir when the job names one, else Faro's own
// workspace. Every Runner reads it, so a turn's cwd, PWD and session path follow one rule.
func (p JobPaths) TurnDir() AbsPath {
	if p.Workdir != nil {
		return p.Workdir.Path
	}
	return p.Workspace
}
