package worker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// ReadIntakeContract reads repo's contract at its main branch, as a run's Prepare would. It returns why the
// contract cannot serve the work: one that does not decode (a check timeout_s of 0 or past its maximum among them), or
// one that serves says it cannot (nil serves asks nothing more, serves gets nil for a repo without a contract), each
// naming the repo. Otherwise it returns the model_data_use ceiling the contract declares, nil when it declares none. A
// failure to fetch or read is the host's, never the repo's: it is logged and answers no refusal and no ceiling, so the
// task is not refused for the network and takes paid routes only, and the run's own Prepare meets the failure again.
// The read happens at intake and release so an unusable contract costs no queue time or agent work (tasks 7548,
// 18372) and a task cannot loosen its own data-use rule (ADR 0037).
func (w *Worker) ReadIntakeContract(
	ctx context.Context,
	repo contract.ConfigReposElem,
	serves func(*contract.RepoContract, contract.Key) error,
) (ceiling *contract.DataUse, refusal string) {
	remote := w.deps.Repos[repo.ID].Remote
	if remote == "" {
		return nil, ""
	}
	job := contract.JobReposElem{RepoID: repo.ID, ClonePath: repo.Path, MainBranch: repo.MainBranch}
	pin, err := w.pinIntakeMain(ctx, job, remote)
	if err != nil {
		slog.WarnContext(ctx, "intake_contract_unread", "repo_id", string(repo.ID), "error", err.Error())
		return nil, ""
	}
	defer w.dropRwMainPins(ctx, job, []string{pin.ref})
	declared, err := prepare.ReadRepoContract(ctx, w.deps.GitTimeout, job, pin.commit)
	if err == nil && serves != nil {
		err = serves(declared, repo.ID)
	}
	switch {
	case err == nil:
		if declared == nil {
			return nil, ""
		}
		return declared.ModelDataUse, ""
	case errors.Is(err, prepare.ErrRepoContract), errors.Is(err, prepare.ErrDevSettings), errors.Is(err, prepare.ErrToolchainMissing):
		return nil, err.Error()
	default:
		slog.WarnContext(ctx, "intake_contract_unread", "repo_id", string(repo.ID), "error", err.Error())
		return nil, ""
	}
}

type intakePin struct {
	ref    string
	commit contract.GitSHA
}

// pinIntakeMain fetches the repo's main branch into a private pin of its own, so a read at intake never races a
// run's pins.
func (w *Worker) pinIntakeMain(ctx context.Context, repo contract.JobReposElem, remote string) (intakePin, error) {
	if err := w.ensureClone(ctx, repo, remote); err != nil {
		return intakePin{}, err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return intakePin{}, fmt.Errorf("worker: intake pin: %w", err)
	}
	pin := intakePin{ref: pinNamespace + "intake-" + hex.EncodeToString(suffix)}
	if err := w.fetch(ctx, repo, remote, "+refs/heads/"+string(repo.MainBranch)+":"+pin.ref); err != nil {
		w.dropRwMainPins(ctx, repo, []string{pin.ref})
		return intakePin{}, err
	}
	raw, err := runGit(ctx, w.deps.GitTimeout, string(repo.ClonePath), "show-ref", "--verify", "--hash", pin.ref)
	if err != nil {
		w.dropRwMainPins(ctx, repo, []string{pin.ref})
		return intakePin{}, err
	}
	pin.commit = contract.GitSHA(strings.TrimSpace(string(raw)))
	return pin, nil
}
