package worker

import (
	"context"

	"github.com/Shiftuia/faro/contract"
)

// Deliverer puts one stage result at the target a declaration names (ADR 0030). It is an
// adapter: the place (a note in a notes repo, a branch in a local clone, a branch on a forge), the
// rejection reasons and the detail are its own words; core sees only the typed outcome, which
// the worker stores as delivery.v2. Deliver is idempotent per req.Spec.DeliveryDir: a retry or a
// restart probes before it writes, so one delivery dir lands at most once.
type Deliverer interface {
	// Deliver answers with exactly one of Delivered, Rejected and Failure. A non-nil error
	// means nothing was decided (its ctx ended): the payload records an interrupted exit.
	Deliver(ctx context.Context, req DeliverRequest) (DeliverOutcome, error)
	// CheckStage refuses a deliver stage's declared params or source result schemas this
	// Deliverer cannot carry, checked once at faro serve startup before the database opens.
	CheckStage(params contract.StageDeliverParams, sources []contract.OutputContract) error
	// Rejections declares every reason a Rejected outcome may name, each under the key rule.
	// The worker ends a delivery rejected for any other reason failed(protocol_error).
	Rejections() []contract.Key
}

// RepoChecker is a Deliverer that needs something of a repo it may write to, checked once at
// faro serve startup, before the database opens, for every repo an active deliver stage can
// lease (ADR 0030).
type RepoChecker interface {
	CheckRepo(repo contract.ConfigReposElem) error
}

// DeliverRequest is what a deliver job hands to the Deliverer its stage's
// declaration names.
type DeliverRequest struct {
	// Spec carries the source result verbatim and the task's identity (id, seq,
	// title, creation time) from which an adapter names its place.
	Spec contract.DeliverSpec
	// Repo is the job's one repo, at spec.RepoID: the adapter's own clone and
	// its configured remote and main branch.
	Repo contract.JobReposElem
	// Scratch is the run's own workspace directory (workspace kind "dir").
	Scratch string
}

// DeliverOutcome is what one Deliver call decided: exactly one of Delivered,
// Rejected and Failure is set.
type DeliverOutcome struct {
	Delivered *Delivered
	Rejected  *Rejected
	// Failure is a failed delivery: nothing is known to have landed, and the
	// class's retry ladder decides what happens next.
	Failure contract.FailureClass
}

// Delivered says the result is at Ref, written by Commit: now, or by an
// earlier attempt of the same delivery dir when Recovered.
type Delivered struct {
	Ref       string
	Commit    contract.GitSHA
	Recovered bool
	// Detail is the adapter's own record of the delivery; nil stores null.
	Detail contract.DeliveryResultDetail
}

// Rejected says the target refused the delivery for Reason, one of the
// adapter's declared rejections, and nothing was written.
type Rejected struct {
	Reason contract.Key
	// Detail is the adapter's own account of the refusal; nil stores null.
	Detail contract.DeliveryResultDetail
}
