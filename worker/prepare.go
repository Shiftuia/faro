package worker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

const tempEnv = "TMPDIR"

// errStopped ends a Prepare that the run's stop overtook.
var errStopped = errors.New("worker: the run's stop came before its Prepare completed")

// isPrepared reports whether a run's Prepare completed: the job is its last file.
func isPrepared(job contract.Job) (bool, error) {
	if own, err := prepare.HasRunDir(job); err != nil || !own {
		return false, err
	}
	return exists(filepath.Join(string(job.Paths.RunDir), jobFile))
}

// prepare makes the run directory, temp directory, workspace, prompt and, last,
// job.json. An earlier attempt's completed Prepare is only checked and left as it
// is, so the prompt a run started with never changes.
func (h *handling) prepare(ctx context.Context, job contract.Job) error {
	runDir := string(job.Paths.RunDir)
	if err := prepare.OwnDirs(filepath.Dir(runDir), runDir); err != nil {
		return err
	}
	if err := os.Chmod(runDir, 0o700); err != nil {
		return fmt.Errorf("worker: run directory: %w", err)
	}
	done, err := isPrepared(job)
	if err != nil {
		return err
	}
	if done {
		if _, err := prepare.TempDir(job); err != nil {
			return err
		}
		return prepare.OwnsWorkspace(job)
	}
	adapter, err := adapterFor(job)
	if err != nil {
		return err
	}
	pins, err := h.prepareWorkspace(ctx, job)
	// The pins serve the checkout and the repo contracts, and go with this Prepare.
	defer h.w.dropPins(ctx, job, pins)
	if err != nil {
		return err
	}
	if err := prepare.ChooseTempRoot(ctx, job, pins, h.w.deps.GitTimeout); err != nil {
		return err
	}
	if _, err := prepare.TempDir(job); err != nil {
		return err
	}
	prompt, err := adapter.Prompt(ctx, job, h.w.deps.Instructions, pins)
	if err != nil {
		return err
	}
	// The baseline is taken once the workspace is completely filled and the
	// pinned role and stage instructions are resolved.
	if err := prepare.SnapshotWorkspace(job, isolatedReadOnly(h.w.deps.AgentRuntime, job)); err != nil {
		return err
	}
	if prompt != nil {
		if err := writeFile(filepath.Join(runDir, promptFile), prompt); err != nil {
			return err
		}
	}
	raw, err := encode(job)
	if err != nil {
		return err
	}
	// The unit reads the job strictly, so one it would refuse is never written.
	if _, err := decodeAs[contract.Job]("faro/job.v1", raw); err != nil {
		return fmt.Errorf("worker: job: %w", err)
	}
	return h.publishJob(ctx, runDir, raw)
}

// publishJob writes job.json under the run's spawn mutex: once a stop has passed
// it, a run that is not prepared stays so.
func (h *handling) publishJob(ctx context.Context, runDir string, raw []byte) error {
	unlock, err := h.fence.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if h.fence.stopped {
		return errStopped
	}
	return writeFile(filepath.Join(runDir, jobFile), raw)
}

// prepareWorkspace claims the workspace, fills it and returns the pins it was
// filled at, which the repo contracts are read at too. A dir workspace (a
// deliver job) builds no checkout; it only makes sure its target's clone
// exists, which its Deliverer fetches and reads at its own pin.
func (h *handling) prepareWorkspace(ctx context.Context, job contract.Job) (prepare.Pins, error) {
	switch job.WorkspaceKind {
	case contract.WorkspaceKindDir:
		if err := prepare.ClaimWorkspace(job); err != nil {
			return nil, err
		}
		for _, repo := range job.Repos {
			remote := h.w.deps.Repos[repo.RepoID].Remote
			if remote == "" {
				return nil, errors.New("worker: repo " + string(repo.RepoID) + " has no declared remote")
			}
			if err := h.w.ensureClone(ctx, repo, remote); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet:
		if err := prepare.ClaimWorkspace(job); err != nil {
			return nil, err
		}
		pins, err := h.w.pinRepos(ctx, job)
		if err != nil {
			return nil, err
		}
		// The checkout gets a copy: it cannot change what the contracts are read at.
		if err := h.w.deps.Checkout(ctx, job, maps.Clone(pins)); err != nil {
			return pins, fmt.Errorf("worker: checkout: %w", err)
		}
		return pins, prepare.OwnsWorkspace(job)
	case contract.WorkspaceKindRwMain:
		if len(job.Repos) != 1 || job.Dev == nil {
			return nil, errors.New("worker: an rw-main job needs exactly one repo and a dev block")
		}
		if err := prepare.ClaimWorkspace(job); err != nil {
			return nil, err
		}
		if err := prepare.CheckFreeSpace(string(job.Paths.Workspace), job.Dev.Harvest.MinFreeMiB); err != nil {
			return nil, err
		}
		repo := job.Repos[0]
		switch {
		case job.Spec.Agent != nil && job.Spec.Check == nil:
			return h.prepareRwMainAgent(ctx, job, repo)
		case job.Spec.Check != nil && job.Spec.Agent == nil:
			return h.prepareRwMainCheck(ctx, job, repo)
		default:
			return nil, errors.New("worker: an rw-main job needs an agent spec or a check spec alone")
		}
	default:
		return nil, errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
}

// prepareRwMainAgent fetches the main branch's contract and resolves it as an agent's dev
// settings, clones the task's or the newest output's commit and mounts its protected paths
// read-only (run-isolation: "Writable checkout only").
func (h *handling) prepareRwMainAgent(ctx context.Context, job contract.Job, repo contract.JobReposElem) (prepare.Pins, error) {
	runner, ok := h.w.deps.Runners[job.Spec.Agent.Route.CLI]
	if !ok {
		return nil, errors.New("worker: no runner for cli " + string(job.Spec.Agent.Route.CLI))
	}
	mainPin, checkoutCommit, refs, err := h.w.pinRwMain(ctx, job, repo)
	if err != nil {
		return nil, err
	}
	defer h.w.dropRwMainPins(ctx, repo, refs)
	job.Dev.Base = &checkoutCommit
	declared, err := prepare.ReadRepoContract(ctx, h.w.deps.GitTimeout, repo, mainPin)
	if err != nil {
		return nil, err
	}
	image, err := prepare.ResolveDev(repo.RepoID, job.Dev, declared, job.Capacity.MemMiB, runner.ProtectedPaths())
	if err != nil {
		return nil, err
	}
	job.Spec.Agent.Image = image
	pins := prepare.Pins{repo.RepoID: checkoutCommit}
	if err := h.w.deps.Checkout(ctx, job, maps.Clone(pins)); err != nil {
		return pins, fmt.Errorf("worker: checkout: %w", err)
	}
	readOnly, err := prepare.ProtectedReadOnly(string(job.Paths.Workspace), job.Dev.Protected)
	if err != nil {
		return pins, err
	}
	job.Dev.ReadOnly = append([]contract.RelPath{}, readOnly...)
	return pins, prepare.OwnsWorkspace(job)
}

// prepareRwMainCheck requires the job's own checkout commit, never falling back to a branch pin
// the way an agent's does (work-types-and-roles: "The check stage"), fetches the main branch's
// contract and resolves it as the check's published spec, and clones that commit fresh, writable
// whole (run-isolation: "One container per check run").
func (h *handling) prepareRwMainCheck(ctx context.Context, job contract.Job, repo contract.JobReposElem) (prepare.Pins, error) {
	if repo.Checkout == nil {
		return nil, fmt.Errorf("worker: check of repo %s names no checkout commit: %w", repo.RepoID, prepare.ErrDevSettings)
	}
	mainPin, checkoutCommit, refs, err := h.w.pinRwMain(ctx, job, repo)
	if err != nil {
		return nil, err
	}
	defer h.w.dropRwMainPins(ctx, repo, refs)
	job.Dev.Base = &checkoutCommit
	declared, err := prepare.ReadRepoContract(ctx, h.w.deps.GitTimeout, repo, mainPin)
	if err != nil {
		return nil, err
	}
	image, spec, err := prepare.ResolveCheck(
		repo.RepoID, job.Dev, declared, job.Capacity.MemMiB, job.Timeouts.WallS, job.Spec.Check.Image)
	if err != nil {
		return nil, err
	}
	job.Spec.Check.Image = image
	job.Spec.Check.Env = spec.Env
	job.Spec.Check.TimeoutS = spec.TimeoutS
	job.Spec.Check.OutputBytes = spec.OutputBytes
	pins := prepare.Pins{repo.RepoID: checkoutCommit}
	if err := h.w.deps.Checkout(ctx, job, maps.Clone(pins)); err != nil {
		return pins, fmt.Errorf("worker: checkout: %w", err)
	}
	return pins, prepare.OwnsWorkspace(job)
}
