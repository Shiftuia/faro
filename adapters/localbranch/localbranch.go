// Package localbranch is the worker's Deliverer adapter over the owner's own clone of a repo
// (ADR 0030): a passed check's commit lands as a create-only branch there, named from the task's
// seq and the tail of its id, so the owner reviews and merges it by hand. The push runs from
// Faro's own clone and never touches the owner's HEAD, index or work tree.
package localbranch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/worker"
)

// Settings are the adapter's trusted inputs, carried to the unit through its environment
// (ADR 0031): the payload reads no config.
type Settings struct {
	GitTimeout time.Duration
}

// Adapter is the local-branch Deliverer.
type Adapter struct {
	settings Settings
	// beforePush is called with the 40-hex commit before every push attempt; nil outside tests.
	beforePush func(commit string)
}

// New returns a local-branch Deliverer over settings.
func New(settings Settings) *Adapter {
	return &Adapter{settings: settings}
}

// CheckStage refuses a deliver stage whose params or sources this adapter cannot carry: it takes
// no params of its own and delivers a passed check result alone.
func (a *Adapter) CheckStage(params contract.StageDeliverParams, sources []contract.OutputContract) error {
	if len(params) > 0 {
		return errors.New("local-branch: deliver stage params must be empty")
	}
	if len(sources) != 1 || sources[0] != contract.OutputContractFaroResultCheckV1 {
		return fmt.Errorf("local-branch: deliver stage sources must be exactly %s", contract.OutputContractFaroResultCheckV1)
	}
	return nil
}

// CheckRepo refuses a repo whose live_path names no git checkout. A repo with no live_path is
// not a dev target: startup accepts it, and a delivery into it fails as a protocol error.
func (a *Adapter) CheckRepo(repo contract.ConfigReposElem) error {
	if repo.LivePath == nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(string(*repo.LivePath), ".git")); err != nil {
		return fmt.Errorf("local-branch: repo %q live_path %q is not a git checkout: %w", repo.ID, *repo.LivePath, err)
	}
	return nil
}

// RejectionBranchExists is the one declared rejection: the task's branch name is already taken by
// another commit.
const RejectionBranchExists contract.Key = "branch_exists"

// Rejections declares every reason a local-branch delivery may be rejected for.
func (a *Adapter) Rejections() []contract.Key {
	return []contract.Key{RejectionBranchExists}
}

// intent is the adapter's own durable record of one logical delivery, kept at
// <delivery_dir>/intent.json: its existence tells a retry whether an earlier attempt already
// reached the push, so a clone lost at that point is unreconciled rather than spawn_error.
type intent struct {
	Ref    string `json:"ref"`
	Commit string `json:"commit"`
	// Previous is the commit this delivery superseded (a task returned for rework delivers again), so a retry that
	// finds the branch still there still knows it is the task's own.
	Previous string `json:"previous,omitempty"`
}

// Deliver pushes the checked commit onto the task's own branch in the repo's live_path,
// idempotent per req.Spec.DeliveryDir.
func (a *Adapter) Deliver(ctx context.Context, req worker.DeliverRequest) (worker.DeliverOutcome, error) {
	spec := req.Spec
	result, err := decodeCheck(spec)
	if err != nil {
		return failedOutcome(contract.FailureClassProtocolError), nil
	}
	if req.Repo.LivePath == nil {
		return failedOutcome(contract.FailureClassProtocolError), nil
	}
	clone, live := string(req.Repo.ClonePath), string(*req.Repo.LivePath)
	commit := string(result.Commit)
	if _, err := gitx.Run(ctx, gitx.Options{Timeout: a.settings.GitTimeout}, clone, "cat-file", "-e", commit+"^{commit}"); err != nil {
		if ctx.Err() != nil {
			return worker.DeliverOutcome{}, ctx.Err()
		}
		return failedOutcome(contract.FailureClassProtocolError), nil
	}

	branch := "faro/" + strconv.FormatInt(int64(spec.TaskSeq), 10) + "-" + string(spec.TaskID)[len(spec.TaskID)-8:]
	ref := "refs/heads/" + branch
	dir := string(spec.DeliveryDir)

	held, unreachable, perr := probeRef(ctx, a.settings.GitTimeout, live, ref)
	if perr != nil {
		return worker.DeliverOutcome{}, perr
	}
	if unreachable {
		found, ferr := intentExists(dir)
		if ferr != nil {
			return worker.DeliverOutcome{}, ferr
		}
		if found {
			return failedOutcome(contract.FailureClassUnreconciled), nil
		}
		return failedOutcome(contract.FailureClassSpawnError), nil
	}
	if held == commit {
		return a.deliveredOutcome(ctx, clone, live, branch, commit, true)
	}
	// A branch holding the commit this task's own earlier delivery put there is superseded, not occupied: the task
	// came back from integrate and delivers its reworked change; anything else there is another's.
	previous, own, ierr := ownEarlierDelivery(dir, branch, held)
	if ierr != nil {
		return worker.DeliverOutcome{}, ierr
	}
	if held != "" && !own {
		return worker.DeliverOutcome{Rejected: &worker.Rejected{
			Reason: RejectionBranchExists, Detail: contract.DeliveryResultDetail{"held": held},
		}}, nil
	}

	if err := writeIntent(dir, intent{Ref: branch, Commit: commit, Previous: previous}); err != nil {
		return worker.DeliverOutcome{}, err
	}
	if a.beforePush != nil {
		a.beforePush(commit)
	}
	_, perr = gitx.Run(ctx, gitx.Options{Timeout: a.settings.GitTimeout}, clone,
		"push", "--porcelain", "--force-with-lease="+ref+":"+held, "--", live, commit+":"+ref)
	if perr != nil {
		if ctx.Err() != nil {
			return worker.DeliverOutcome{}, ctx.Err()
		}
		return failedOutcome(contract.FailureClassUnreconciled), nil
	}
	return a.deliveredOutcome(ctx, clone, live, branch, commit, false)
}

// deliveredOutcome reads the sensitive paths C's Faro-Sensitive trailers name from Faro's own
// clone, which keeps the commit reachable, and reports the delivery with them in detail.
func (a *Adapter) deliveredOutcome(ctx context.Context, clone, live, branch, commit string, recovered bool) (worker.DeliverOutcome, error) {
	sensitive, err := sensitivePaths(ctx, a.settings.GitTimeout, clone, commit)
	if err != nil {
		if ctx.Err() != nil {
			return worker.DeliverOutcome{}, ctx.Err()
		}
		return failedOutcome(contract.FailureClassProtocolError), nil
	}
	return worker.DeliverOutcome{Delivered: &worker.Delivered{
		Ref: branch, Commit: contract.GitSHA(commit), Recovered: recovered,
		Detail: contract.DeliveryResultDetail{"clone": live, "branch": branch, "sensitive": sensitive},
	}}, nil
}

// probeRef reads ref's commit in the clone at dir: held is empty when ref does not exist there.
// unreachable is true for anything else git cannot cleanly report as absence (a missing or
// unreadable clone): the caller, never this probe, decides what that means for the delivery.
func probeRef(ctx context.Context, timeout time.Duration, dir, ref string) (held string, unreachable bool, err error) {
	out, runErr := gitx.Run(ctx, gitx.Options{Timeout: timeout}, dir, "rev-parse", "--verify", "-q", ref)
	if runErr == nil {
		return strings.TrimSpace(string(out)), false, nil
	}
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 {
		return "", false, nil
	}
	return "", true, nil
}

// sensitivePaths lists, in order, the paths commit's message names in a Faro-Sensitive trailer;
// empty, never nil, when it names none.
func sensitivePaths(ctx context.Context, timeout time.Duration, clone, commit string) ([]string, error) {
	out, err := gitx.Run(ctx, gitx.Options{Timeout: timeout}, clone, "log", "-1", "--format=%B", commit)
	if err != nil {
		return nil, err
	}
	const prefix = "Faro-Sensitive: "
	paths := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			paths = append(paths, rest)
		}
	}
	return paths, nil
}

// errUnsupportedSchema reports a deliver spec result this adapter does not render: any schema but
// the check's, or a check that did not pass.
var errUnsupportedSchema = errors.New("local-branch: unsupported deliver spec result")

// decodeCheck strict-decodes spec's result body against the one schema and verdict this adapter
// carries (A-2: the adapter decodes its own input with its private types, never core's).
func decodeCheck(spec contract.DeliverSpec) (*contract.CheckResult, error) {
	if spec.Result.Schema != contract.OutputContractFaroResultCheckV1 {
		return nil, errUnsupportedSchema
	}
	raw, err := json.Marshal(spec.Result.Body)
	if err != nil {
		return nil, err
	}
	v, err := decode.Decode(string(contract.OutputContractFaroResultCheckV1), raw)
	if err != nil {
		return nil, err
	}
	result, ok := v.(*contract.CheckResult)
	if !ok || result.Status != contract.CheckStatusPassed {
		return nil, errUnsupportedSchema
	}
	return result, nil
}

// ownEarlierDelivery reports whether the branch's held commit is what this delivery dir's own intent recorded, as its
// commit or the one it superseded, and the commit a new intent supersedes: held, or none when the branch is absent.
func ownEarlierDelivery(dir, branch, held string) (previous string, own bool, err error) {
	if held == "" {
		return "", false, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "intent.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	var prior intent
	if err := json.Unmarshal(raw, &prior); err != nil {
		return "", false, nil
	}
	own = prior.Ref == branch && (prior.Commit == held || prior.Previous == held)
	return held, own, nil
}

func intentExists(dir string) (bool, error) {
	_, err := os.Stat(filepath.Join(dir, "intent.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// writeIntent durably replaces <dir>/intent.json, fsynced before the adapter's first push: a
// retry or a restart reads its presence to tell a push already attempted from one never started.
func writeIntent(dir string, in intent) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-intent-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, "intent.json")); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	return errors.Join(syncErr, f.Close())
}

func failedOutcome(class contract.FailureClass) worker.DeliverOutcome {
	return worker.DeliverOutcome{Failure: class}
}
