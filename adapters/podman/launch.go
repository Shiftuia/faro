package podman

import (
	"github.com/Shiftuia/faro/contract"
)

// createArgs is the podman create command of a fresh, confined container for
// job (ADR 0026): crun, no cgroup of its own (it inherits the lease unit's),
// no network but the model proxy socket, no capability, no new privilege, a
// read-only pinned image with bounded tmpfs for /tmp, and only the run's
// checkout, read-only, its account home and the proxy socket mounted. The
// mount source and destination are the same host path: the runner's own
// paths, read from the job, stay valid unchanged inside the container.
func createArgs(name string, settings Settings, job contract.Job) []string {
	workspace := string(job.Paths.Workspace)
	args := []string{
		"create", "--name", name,
		"--runtime", "crun", "--cgroups", "disabled", "--network", "none",
		"--userns", "keep-id", "--cap-drop", "all",
		"--security-opt", "no-new-privileges",
		"--read-only",
		// Explicit, never podman's own defaults: the mounted proxy socket and
		// the one declared tmpfs below are the container's whole proxy access
		// and temporary-write surface.
		"--http-proxy=false", "--read-only-tmpfs=false",
		"--tmpfs", "/tmp:size=512m,mode=1777",
		"--label", "faro.run=" + string(job.StageRunID),
		"--label", "faro.instance=" + string(settings.InstanceID),
		"--label", "faro.deployment=" + string(settings.DeploymentID),
		"--env", "TMPDIR=/tmp", "--env", "GOTMPDIR=/tmp",
		"--volume", workspace + ":" + workspace + ":ro",
	}
	if agent := job.Spec.Agent; agent != nil && agent.AccountHome != "" {
		args = append(args, "--volume", string(agent.AccountHome)+":"+string(agent.AccountHome))
	}
	if settings.ProxySocket != "" {
		args = append(args,
			"--volume", settings.ProxySocket+":"+settings.ProxySocket,
			// Literal, never podman's own "--env NAME" host passthrough: the
			// image's loopback proxy bridge reads this value inside the
			// container, which inherits no host environment (step 10b AC-2).
			"--env", "FARO_MODEL_PROXY_SOCKET="+settings.ProxySocket,
		)
	}
	return append(args, settings.Image)
}
