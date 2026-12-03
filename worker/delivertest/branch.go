package delivertest

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// BranchExists is the one rejection Branch declares: its task's branch holds
// another commit.
const BranchExists contract.Key = "branch_exists"

// BranchSource is the only source schema Branch accepts: a check stage's
// verdict naming the commit to put on the branch.
const BranchSource contract.OutputContract = "faro/result.check.v1"

// Branch is an in-memory Deliverer and its own Target, shaped like an adapter
// that creates one branch per task in a clone or on a forge. The branch is
// named from the task's seq and the tail of its id, so it is unique across
// databases; it is only ever created, holding the commit its source names,
// and nothing else writes to it, so it never races.
type Branch struct {
	mu        sync.Mutex
	refs      map[string]contract.GitSHA
	intents   map[contract.AbsPath]string // delivery dir to ref
	writes    int
	down, cut bool
}

func NewBranch() *Branch {
	return &Branch{refs: map[string]contract.GitSHA{}, intents: map[contract.AbsPath]string{}}
}

// CheckStage accepts no params and exactly one source, a check verdict.
func (b *Branch) CheckStage(params contract.StageDeliverParams, sources []contract.OutputContract) error {
	if len(params) != 0 {
		return errors.New("branch takes no params")
	}
	if len(sources) != 1 || sources[0] != BranchSource {
		return errors.New("branch delivers only " + string(BranchSource))
	}
	return nil
}

func (b *Branch) Rejections() []contract.Key { return []contract.Key{BranchExists} }

// Deliver creates the task's branch at the source's commit, or finds it there.
func (b *Branch) Deliver(ctx context.Context, req worker.DeliverRequest) (worker.DeliverOutcome, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil {
		return worker.DeliverOutcome{}, ctx.Err()
	}
	spec := req.Spec
	commitStr, _ := spec.Result.Body["commit"].(string)
	commit := contract.GitSHA(commitStr)
	if spec.Result.Schema != BranchSource || !gitSHA(commitStr) {
		return worker.DeliverOutcome{Failure: contract.FailureClassProtocolError}, nil
	}
	ref := branchRef(spec)
	_, found := b.intents[spec.DeliveryDir]
	switch held := b.refs[ref]; {
	case b.down && found:
		return worker.DeliverOutcome{Failure: contract.FailureClassUnreconciled}, nil
	case b.down:
		return worker.DeliverOutcome{Failure: contract.FailureClassSpawnError}, nil
	case held == commit:
		return worker.DeliverOutcome{Delivered: &worker.Delivered{Ref: ref, Commit: commit, Recovered: true}}, nil
	case held != "":
		return worker.DeliverOutcome{Rejected: &worker.Rejected{Reason: BranchExists,
			Detail: contract.DeliveryResultDetail{"held": string(held)}}}, nil
	}
	b.intents[spec.DeliveryDir] = ref
	b.refs[ref] = commit
	b.writes++
	if b.cut {
		b.cut, b.down = false, true
		return worker.DeliverOutcome{Failure: contract.FailureClassUnreconciled}, nil
	}
	return worker.DeliverOutcome{Delivered: &worker.Delivered{Ref: ref, Commit: commit}}, nil
}

// Aim makes req carry a passed check of a commit derived from the task id.
func (b *Branch) Aim(req worker.DeliverRequest) worker.DeliverRequest {
	req.Spec.Target, req.Spec.RepoID, req.Spec.Remote = "branch", "work", "memory:work"
	req.Repo = contract.JobReposElem{RepoID: "work", Kind: contract.RepoKindPrimary, ClonePath: "/nonexistent/work", MainBranch: "main"}
	req.Spec.Result = contract.DeliverSpecResult{Schema: BranchSource, RoutingKey: contract.StageOutcomePassed,
		Body: contract.DeliverSpecResultBody{"status": "passed", "commit": digest("checked", string(req.Spec.TaskID))}}
	return req
}

func (b *Branch) Writes() int           { b.mu.Lock(); defer b.mu.Unlock(); return b.writes }
func (b *Branch) Holds(ref string) bool { b.mu.Lock(); defer b.mu.Unlock(); return b.refs[ref] != "" }
func (b *Branch) Cut(down bool)         { b.mu.Lock(); defer b.mu.Unlock(); b.down = down }
func (b *Branch) CutAtWrite()           { b.mu.Lock(); defer b.mu.Unlock(); b.cut = true }

func (b *Branch) Occupy(_ *testing.T, req worker.DeliverRequest) contract.Key {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.refs[branchRef(req.Spec)] = contract.GitSHA(digest("someone else's commit"))
	return BranchExists
}

// branchRef is refs/heads/faro/<seq>-<last 8 hex digits of the task id>.
func branchRef(spec contract.DeliverSpec) string {
	id := string(spec.TaskID)
	return "refs/heads/faro/" + strconv.FormatInt(int64(spec.TaskSeq), 10) + "-" + id[len(id)-8:]
}
