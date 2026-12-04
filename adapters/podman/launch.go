package podman

import (
	"fmt"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// createArgs is the podman create command of a fresh, confined container for
// job (ADR 0026): crun, no cgroup of its own (it inherits the lease unit's),
// no network but the model proxy socket, no capability, no new privilege, a
// read-only pinned image with bounded tmpfs for /tmp, and only the run's
// checkout read-only, its own per-run CLI config directory read-write, that
// directory's `skills` subtree read-only, and the proxy socket mounted. No
// account home and no token file is ever mounted (ADR 0029): the OAuth token
// value reaches the container only through podman exec. The mount source
// and destination are the same host path: the runner's own paths, read from
// the job, stay valid unchanged inside the container.
func createArgs(name string, settings Settings, job contract.Job) []string {
	workspace := string(job.Paths.Workspace)
	cliDir := filepath.Join(string(job.Paths.RunDir), "cli")
	skillsDir := filepath.Join(cliDir, "skills")
	args := []string{
		"create", "--name", name, "--pull", "never",
		"--runtime", "crun", "--cgroups", "disabled",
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
	}
	args = append(args, networkArgs(job.Network)...)
	workspaceMode := "ro"
	if job.WorkspaceKind == contract.WorkspaceKindRwMain {
		workspaceMode = "rw"
	}
	args = append(args,
		"--volume", workspace+":"+workspace+":"+workspaceMode,
		"--volume", cliDir+":"+cliDir,
		"--volume", skillsDir+":"+skillsDir+":ro",
	)
	if job.WorkspaceKind == contract.WorkspaceKindRwMain && job.Dev != nil {
		for _, rel := range job.Dev.ReadOnly {
			mount := filepath.Join(workspace, string(rel))
			args = append(args, "--volume", mount+":"+mount+":ro")
		}
		if job.Dev.ScratchMiB != nil {
			args = append(args, "--tmpfs", fmt.Sprintf("/scratch:size=%dm,mode=1777", *job.Dev.ScratchMiB))
		}
	}
	if settings.ProxySocket != "" {
		args = append(args,
			"--volume", settings.ProxySocket+":"+settings.ProxySocket,
			// Literal, never podman's own "--env NAME" host passthrough: the
			// image's loopback proxy bridge reads this value inside the
			// container, which inherits no host environment.
			"--env", "FARO_MODEL_PROXY_SOCKET="+settings.ProxySocket,
		)
	}
	if job.Spec.Agent != nil {
		return append(args, job.Spec.Agent.Image)
	}
	return args
}

// networkArgs is --network none exactly when network is absent or none (run-isolation: "The
// declared network"); open omits it, giving Podman's ordinary rootless network instead.
func networkArgs(network *contract.StageNetwork) []string {
	if network == nil || *network == contract.StageNetworkNone {
		return []string{"--network", "none"}
	}
	return nil
}
