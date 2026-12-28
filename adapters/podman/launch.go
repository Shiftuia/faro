package podman

import (
	"fmt"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// createArgs is the podman create command of a fresh, confined container for
// job (ADR 0026): crun, no cgroup of its own (it inherits the lease unit's),
// Podman's own default rootless network, no capability, no new privilege, a
// read-only pinned image with bounded tmpfs for /tmp, and only the run's
// checkout, its own per-run CLI config directory read-write, that
// directory's `skills` subtree and the object stores the checkout borrows
// read-only, and, for an rw-main run, its job's
// dev.launch mounts and variables (a configured git read credential's file
// mounted read-only among them). No OAuth token file is ever mounted (ADR
// 0029): the OAuth token value reaches the container only through podman
// exec. A turn that keeps its account in a home directory names it in homes,
// mounted read-write at its own path, the one exception (ADR 0033), and a job
// naming a workdir mounts that folder read-write at its own path. The mount source and destination are
// the same host path: the runner's own paths, read from the job, stay valid
// unchanged inside the container. The entrypoint is Faro's own tini
// supervising an idle command, like checkCreateArgs: the image's own
// ENTRYPOINT never decides whether the container starts.
func createArgs(name string, job contract.Job, homes ...string) []string {
	workspace := string(job.Paths.Workspace)
	cliDir := filepath.Join(string(job.Paths.RunDir), "cli")
	skillsDir := filepath.Join(cliDir, "skills")
	tmp := containerTMPDIR(job)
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
	args = appendStores(args, prepare.ObjectStores(job))
	for _, home := range homes {
		args = append(args, "--volume", home+":"+home+":rw")
	}
	if w := job.Paths.Workdir; w != nil {
		// A client's working folder, the one place besides the CLI's own directories a turn may write.
		args = append(args, "--volume", string(w.Path)+":"+string(w.Path)+":rw")
	}
	if tmp == "/scratch" {
		args = appendScratch(args, job.Dev)
	}
	args = appendDevLaunch(args, job.Dev)
	if job.Spec.Agent != nil {
		return append(append(args, job.Spec.Agent.Image), checkEntrypointArgs...)
	}
	return args
}

// appendStores mounts each object store a checkout borrows from, read-only at its own path: the alternates of the
// checkout read the same inside the container, and a run cannot write the clone.
func appendStores(args, stores []string) []string {
	for _, store := range stores {
		args = append(args, "--volume", store+":"+store+":ro")
	}
	return args
}

// appendScratch adds the container's /scratch: the run's own host directory when its toolchain
// keeps scratch on disk (dev.launch.scratch_dir), else a tmpfs of the contract's scratch_mib.
func appendScratch(args []string, dev *contract.DevSpec) []string {
	if dev.Launch != nil && dev.Launch.ScratchDir != nil {
		return append(args, "--volume", string(*dev.Launch.ScratchDir)+":/scratch:rw")
	}
	return append(args, "--tmpfs", fmt.Sprintf("/scratch:size=%dm,mode=1777", *dev.ScratchMiB))
}

// appendDevLaunch adds job.Dev's published launch, just before the image: the /dev/shm tmpfs when
// the toolchain sizes one (podman's own is read-only under --read-only-tmpfs=false), every mount as
// --volume source:target:ro or :rw, then every variable as --env NAME=value, each in the job's
// own order. A job with no dev block, or no launch published for it, adds nothing (run-isolation:
// "A read-only git credential in dev containers").
func appendDevLaunch(args []string, dev *contract.DevSpec) []string {
	if dev == nil || dev.Launch == nil {
		return args
	}
	if dev.Launch.ShmMiB != nil {
		args = append(args, "--tmpfs", fmt.Sprintf("/dev/shm:size=%dm,mode=1777", *dev.Launch.ShmMiB))
	}
	for _, m := range dev.Launch.Mounts {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		args = append(args, "--volume", string(m.Source)+":"+string(m.Target)+":"+mode)
	}
	for _, e := range dev.Launch.Env {
		args = append(args, "--env", e.Name+"="+e.Value)
	}
	return args
}

// containerTMPDIR is /scratch when job declares a `[dev] scratch_mib`, the same condition under
// which a container mounts it as a tmpfs of that size (or its scratch dir); otherwise /tmp, the
// container's bounded default (run-isolation: "One container per check run"). Every container's
// create and every turn or check exec use it, so a turn's `make check` reaches the same scratch
// the check stage gets instead of the much smaller /tmp.
func containerTMPDIR(job contract.Job) string {
	if job.Dev != nil && job.Dev.ScratchMiB != nil {
		return "/scratch"
	}
	return "/tmp"
}
