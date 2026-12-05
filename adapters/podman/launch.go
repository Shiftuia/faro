package podman

import (
	"fmt"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// createArgs is the podman create command of a fresh, confined container for
// job (ADR 0026): crun, no cgroup of its own (it inherits the lease unit's),
// Podman's own default rootless network, no capability, no new privilege, a
// read-only pinned image with bounded tmpfs for /tmp, and only the run's
// checkout, its own per-run CLI config directory read-write, and that
// directory's `skills` subtree read-only. No account home and no token file
// is ever mounted (ADR 0029): the OAuth token value reaches the container
// only through podman exec. The mount source and destination are the same
// host path: the runner's own paths, read from the job, stay valid unchanged
// inside the container. The entrypoint is Faro's own tini supervising an idle
// command, like checkCreateArgs: the image's own ENTRYPOINT never decides
// whether the container starts.
func createArgs(name string, job contract.Job) []string {
	workspace := string(job.Paths.Workspace)
	cliDir := filepath.Join(string(job.Paths.RunDir), "cli")
	skillsDir := filepath.Join(cliDir, "skills")
	tmp := agentTMPDIR(job)
	args := []string{
		"create", "--name", name, "--pull", "never",
		"--runtime", "crun", "--cgroups", "disabled",
		"--userns", "keep-id", "--cap-drop", "all",
		"--security-opt", "no-new-privileges",
		"--read-only",
		// Explicit, never podman's own default: the one declared tmpfs below is
		// the container's whole temporary-write surface.
		"--read-only-tmpfs=false",
		"--tmpfs", "/tmp:size=512m,mode=1777",
		"--env", "TMPDIR=" + tmp, "--env", "GOTMPDIR=" + tmp,
		"--entrypoint", checkEntrypoint,
	}
	workspaceMode := "ro"
	if job.WorkspaceKind == contract.WorkspaceKindRwMain {
		workspaceMode = "rw"
	}
	args = append(args,
		"--volume", workspace+":"+workspace+":"+workspaceMode,
		"--volume", cliDir+":"+cliDir,
		"--volume", skillsDir+":"+skillsDir+":ro",
	)
	if tmp == "/scratch" {
		args = append(args, "--tmpfs", fmt.Sprintf("/scratch:size=%dm,mode=1777", *job.Dev.ScratchMiB))
	}
	if job.Spec.Agent != nil {
		return append(append(args, job.Spec.Agent.Image), checkEntrypointArgs...)
	}
	return args
}

// agentTMPDIR is /scratch when an rw-main job declares a `[dev] scratch_mib`, the same condition
// under which createArgs mounts it as a tmpfs of that size; otherwise /tmp, the container's
// bounded default. turn.go's own exec uses the same rule, so a turn's commands (the agent's own
// build and test runs among them) reach the same scratch space its container was given, not the
// much smaller /tmp.
func agentTMPDIR(job contract.Job) string {
	if job.WorkspaceKind == contract.WorkspaceKindRwMain && job.Dev != nil && job.Dev.ScratchMiB != nil {
		return "/scratch"
	}
	return "/tmp"
}
