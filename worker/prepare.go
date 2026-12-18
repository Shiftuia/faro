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
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return fmt.Errorf("worker: run directory: %w", err)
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
	pins, patch, err := h.prepareWorkspace(ctx, job)
	// The pins serve the checkout and the repo contracts, and go with this Prepare.
	defer h.w.dropPins(ctx, job, pins)
	if err != nil {
		return err
	}
	if err := prepare.ChooseTempRoot(ctx, job, pins, h.w.deps.GitTimeout); err != nil {
		return err
	}
	temp, err := prepare.TempDir(job)
	if err != nil {
		return err
	}
	if err := prepare.MakeScratch(job, temp); err != nil {
		return err
	}
	prompt, err := adapter.Prompt(ctx, job, h.w.deps.Instructions, pins, patch)
	if err != nil {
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

// prepareWorkspace claims the workspace, fills it and returns the pins it was filled at, which
// the repo contracts are read at too, and for an ro-main review job, the patch its prompt carries.
// A dir or workdir workspace builds no checkout (a workdir job's folder is checked, never claimed); it only makes sure its target's clone
// exists, which its Deliverer fetches and reads at its own pin.
func (h *handling) prepareWorkspace(ctx context.Context, job contract.Job) (prepare.Pins, *reviewDiff, error) {
	switch job.WorkspaceKind {
	case contract.WorkspaceKindDir, contract.WorkspaceKindWorkdir:
		if err := checkWorkdir(job); err != nil {
			return nil, nil, err
		}
		if err := prepare.ClaimWorkspace(job); err != nil {
			return nil, nil, err
		}
		if err := copyTaskInputs(job); err != nil {
			return nil, nil, err
		}
		for _, repo := range job.Repos {
			remote := h.w.deps.Repos[repo.RepoID].Remote
			if remote == "" {
				return nil, nil, errors.New("worker: repo " + string(repo.RepoID) + " has no declared remote")
			}
			if err := h.w.ensureClone(ctx, repo, remote); err != nil {
				return nil, nil, err
			}
		}
		return nil, nil, nil
	case contract.WorkspaceKindRoMain, contract.WorkspaceKindRoMainSet:
		if err := prepare.ClaimWorkspace(job); err != nil {
			return nil, nil, err
		}
		pins, err := h.w.pinRepos(ctx, job)
		if err != nil {
			return nil, nil, err
		}
		// The checkout gets a copy: it cannot change what the contracts are read at.
		if err := h.w.deps.Checkout(ctx, job, maps.Clone(pins)); err != nil {
			return pins, nil, fmt.Errorf("worker: checkout: %w", err)
		}
		patch, err := h.reviewPrepPatch(ctx, job)
		if err != nil {
			return pins, nil, err
		}
		return pins, patch, prepare.OwnsWorkspace(job)
	case contract.WorkspaceKindRwMain:
		if len(job.Repos) != 1 || job.Dev == nil {
			return nil, nil, errors.New("worker: an rw-main job needs exactly one repo and a dev block")
		}
		if err := prepare.ClaimWorkspace(job); err != nil {
			return nil, nil, err
		}
		if err := prepare.CheckFreeSpace(string(job.Paths.Workspace), job.Dev.Harvest.MinFreeMiB); err != nil {
			return nil, nil, err
		}
		repo := job.Repos[0]
		switch {
		case job.Spec.Agent != nil && job.Spec.Check == nil && job.Spec.Integrate == nil:
			pins, err := h.prepareRwMainAgent(ctx, job, repo)
			return pins, nil, err
		case job.Spec.Check != nil && job.Spec.Agent == nil && job.Spec.Integrate == nil:
			pins, err := h.prepareRwMainCheck(ctx, job, repo)
			return pins, nil, err
		case job.Spec.Integrate != nil && job.Spec.Agent == nil && job.Spec.Check == nil:
			pins, err := h.prepareRwMainIntegrate(ctx, job, repo)
			return pins, nil, err
		default:
			return nil, nil, errors.New("worker: an rw-main job needs an agent, a check or an integrate spec alone")
		}
	default:
		return nil, nil, errors.New("worker: unknown workspace kind " + string(job.WorkspaceKind))
	}
}

// reviewPrepPatch is the review diff of an ro-main job whose checkout names a diff_base, else nil, with the delta of a
// later round (a delta_base).
func (h *handling) reviewPrepPatch(ctx context.Context, job contract.Job) (*reviewDiff, error) {
	if job.WorkspaceKind != contract.WorkspaceKindRoMain || len(job.Repos) != 1 {
		return nil, nil
	}
	co := job.Repos[0].Checkout
	if co == nil || co.DiffBase == nil {
		return nil, nil
	}
	d, err := h.w.reviewPatch(ctx, job.Repos[0], *co.DiffBase, co.Commit)
	if err != nil || co.DeltaBase == nil {
		return d, err
	}
	d.delta, err = h.w.reviewPatch(ctx, job.Repos[0], *co.DeltaBase, co.Commit)
	return d, err
}

// continuationOf is the continuation the repo's checkout carries (job.v1 checkout.continuation), nil without one.
func continuationOf(repo contract.JobReposElem) *contract.JobReposElemCheckoutContinuation {
	if repo.Checkout == nil {
		return nil
	}
	return repo.Checkout.Continuation
}

// prepareRwMainAgent fetches the main branch's contract, resolves it as the agent's dev settings
// and clones the task's or the newest output's commit, writable whole (work-types-and-roles:
// "Writable checkout only").
func (h *handling) prepareRwMainAgent(ctx context.Context, job contract.Job, repo contract.JobReposElem) (prepare.Pins, error) {
	if _, ok := h.w.deps.Runners[job.Spec.Agent.Route.CLI]; !ok {
		return nil, errors.New("worker: no runner for cli " + string(job.Spec.Agent.Route.CLI))
	}
	mainPin, checkoutCommit, refs, err := h.w.pinRwMain(ctx, job, repo)
	if err != nil {
		return nil, err
	}
	defer h.w.dropRwMainPins(ctx, repo, refs)
	// The harvest reads it as current main: what the run took from main is never its own change.
	if err := writeFile(filepath.Join(string(job.Paths.RunDir), mainFile), []byte(mainPin)); err != nil {
		return nil, err
	}
	declared, err := prepare.ReadRepoContract(ctx, h.w.deps.GitTimeout, repo, mainPin)
	if err != nil {
		return nil, err
	}
	image, err := prepare.ResolveToolchain(repo.RepoID, job.Dev, declared, job.Capacity.MemMiB)
	if err != nil {
		return nil, err
	}
	job.Spec.Agent.Image = image
	if err := prepare.PublishLaunch(job.Dev, job.Capacity.CPUTokens); err != nil {
		return nil, err
	}
	exact, err := h.w.protectedExactPaths(ctx, repo, job.Dev.ProtectedOutputs)
	if err != nil {
		return nil, err
	}
	job.Dev.ProtectedExact = exact
	job.Dev.Base = &checkoutCommit
	if k := continuationOf(repo); k != nil {
		// The checkout is a stopped run's partial commit; the harvest still measures from the stage's original base
		// and start, so the final commit holds the whole stage change.
		if rebasing(repo) || job.Dev.Rebase != nil {
			return nil, fmt.Errorf("worker: continuation of repo %s also rebases: %w", repo.RepoID, prepare.ErrDevSettings)
		}
		job.Dev.Base, job.Dev.Start = &k.Base, k.Start
		if k.Protected != nil {
			if checkoutCommit, job.Dev.Start, err = h.w.settleProtected(ctx, job, repo, k); err != nil {
				return nil, err
			}
		}
	}
	if rebasing(repo) {
		// A resumed task's first run: the ended task's change goes onto main's pin as an integrate conflict's goes
		// onto the main it names, through the same start commit.
		if repo.Checkout.DiffBase == nil {
			return nil, fmt.Errorf("worker: rebasing run of repo %s names no diff base", repo.RepoID)
		}
		job.Dev.Rebase = &contract.DevRebase{Onto: mainPin, From: *repo.Checkout.DiffBase}
	}
	if job.Dev.Rebase != nil {
		// After the protected sets: a conflict in a path the run may not edit stops here, before any container.
		start, err := h.w.rebaseStart(ctx, job, repo)
		if err != nil {
			return nil, err
		}
		onto := job.Dev.Rebase.Onto
		job.Dev.Base, job.Dev.Start, checkoutCommit = &onto, &start, start
	}
	pins := prepare.Pins{repo.RepoID: checkoutCommit}
	if err := h.w.deps.Checkout(ctx, job, maps.Clone(pins)); err != nil {
		return pins, fmt.Errorf("worker: checkout: %w", err)
	}
	job.Dev.ReadOnly = []contract.RelPath{}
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
	if rebasing(repo) {
		if checkoutCommit, err = h.w.rebaseOntoMain(ctx, job, repo, mainPin); err != nil {
			return nil, err
		}
	}
	job.Dev.Base = &checkoutCommit
	// The run archives the OpenSpec changes its commit adds over main's pin before it checks (task 48775).
	archives, err := h.w.changesToArchive(ctx, repo, mainPin, checkoutCommit)
	if err != nil {
		return nil, fmt.Errorf("worker: archive list: %w", err)
	}
	if err := writeJSON(filepath.Join(string(job.Paths.RunDir), archiveFile), archives); err != nil {
		return nil, err
	}
	declared, err := prepare.ReadRepoContract(ctx, h.w.deps.GitTimeout, repo, mainPin)
	if err != nil {
		return nil, err
	}
	image, spec, err := prepare.ResolveCheck(
		repo.RepoID, job.Dev, declared, job.Capacity.MemMiB, job.Spec.Check.Image)
	if err != nil {
		return nil, err
	}
	job.Spec.Check.Image = image
	job.Spec.Check.Env = spec.Env
	job.Spec.Check.TimeoutS = spec.TimeoutS
	job.Spec.Check.OutputBytes = spec.OutputBytes
	if err := prepare.PublishLaunch(job.Dev, job.Capacity.CPUTokens); err != nil {
		return nil, err
	}
	pins := prepare.Pins{repo.RepoID: checkoutCommit}
	if err := h.w.deps.Checkout(ctx, job, maps.Clone(pins)); err != nil {
		return pins, fmt.Errorf("worker: checkout: %w", err)
	}
	return pins, prepare.OwnsWorkspace(job)
}

// prepareRwMainIntegrate publishes the main branch's pin as dev.base, whether its repo contract opts out of
// integrating ([dev] integrate = "none"), which ends the run skipped, and its protected paths. It checks nothing out and resolves no check:
// the merged tree does not exist until the run fetches the remote's main (execIntegrate), and integrate runs no
// container.
func (h *handling) prepareRwMainIntegrate(ctx context.Context, job contract.Job, repo contract.JobReposElem) (prepare.Pins, error) {
	if repo.Checkout == nil || repo.Checkout.DiffBase == nil || repo.LivePath == nil {
		return nil, fmt.Errorf("worker: integrate of repo %s names no checked commit, diff base or live_path: %w",
			repo.RepoID, prepare.ErrDevSettings)
	}
	mainPin, _, refs, err := h.w.pinRwMain(ctx, job, repo)
	if err != nil {
		return nil, err
	}
	defer h.w.dropRwMainPins(ctx, repo, refs)
	job.Dev.Base = &mainPin
	declared, err := prepare.ReadRepoContract(ctx, h.w.deps.GitTimeout, repo, mainPin)
	if err != nil {
		return nil, err
	}
	if declared != nil && declared.Dev != nil && declared.Dev.Integrate != nil && *declared.Dev.Integrate == contract.DevSettingsIntegrateNone {
		optedOut := true
		job.Spec.Integrate.OptedOut = &optedOut
	} else if err := prepare.ResolveProtected(repo.RepoID, job.Dev, declared); err != nil {
		return nil, err
	}
	return prepare.Pins{repo.RepoID: mainPin}, prepare.OwnsWorkspace(job)
}
