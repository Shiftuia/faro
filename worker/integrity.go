package worker

import "github.com/Shiftuia/faro/contract"

// isolatedReadOnly reports an agent job whose turns a container isolates and
// whose stage grants only read-only permission.
func isolatedReadOnly(runtime AgentRuntime, job contract.Job) bool {
	agent := job.Spec.Agent
	return runtime != nil && agent != nil &&
		len(agent.Permissions) == 1 && agent.Permissions[0] == contract.PermissionRo
}
