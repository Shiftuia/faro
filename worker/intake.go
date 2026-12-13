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

// RepoContractRefusal reads repo's contract at its main branch, as a run's Prepare would, and returns why it
// cannot serve the work: a contract that does not decode (a check timeout_s of 0 or past its maximum among them), or
// one that serves says it cannot (nil serves asks nothing more, serves gets nil for a repo without a contract), each
// naming the repo. A failure to fetch or read is the host's, never the repo's: it is logged and answers no
// refusal: the work is not refused for the network, and the run's own Prepare meets it again. The read happens at
// intake and release so an unusable contract costs no queue time or agent work (tasks 7548, 18372).
func (w *Worker) RepoContractRefusal(
	ctx context.Context,
	repo contract.ConfigReposElem,
	serves func(*contract.RepoContract, contract.Key) error,
) string {
	remote := w.deps.Repos[repo.ID].Remote
	if remote == "" {
		return ""
	}
	job := contract.JobReposElem{RepoID: repo.ID, ClonePath: repo.Path, MainBranch: repo.MainBranch}
	pin, err := w.pinIntakeMain(ctx, job, remote)
	if err != nil {
		slog.WarnContext(ctx, "intake_contract_unread", "repo_id", string(repo.ID), "error", err.Error())
		return ""
	}
	defer w.dropRwMainPins(ctx, job, []string{pin.ref})
	declared, err := prepare.ReadRepoContract(ctx, w.deps.GitTimeout, job, pin.commit)
	if err == nil && serves != nil {
		err = serves(declared, repo.ID)
	}
	switch {
	case err == nil:
		return ""
	case errors.Is(err, prepare.ErrRepoContract), errors.Is(err, prepare.ErrDevSettings), errors.Is(err, prepare.ErrToolchainMissing):
		return err.Error()
	default:
		slog.WarnContext(ctx, "intake_contract_unread", "repo_id", string(repo.ID), "error", err.Error())
		return ""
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
