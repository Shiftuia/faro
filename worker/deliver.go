package worker

import (
	"context"

	"github.com/Shiftuia/faro/contract"
)

// Deliverer puts one stage result at the target a declaration names. Deliver
// is idempotent per req.Spec.DeliveryDir: a retry or a restart probes before
// it writes (ADR 0030).
type Deliverer interface {
	Deliver(ctx context.Context, req DeliverRequest) (DeliverOutcome, error)
	// CheckStage refuses a deliver stage's declared params or source result schemas this
	// Deliverer cannot carry, checked once at faro serve startup before the database opens.
	CheckStage(params contract.StageDeliverParams, sources []contract.OutputContract) error
}

// DeliverRequest is what a deliver job hands to the Deliverer its stage's
// declaration names.
type DeliverRequest struct {
	Spec contract.DeliverSpec
	// Repo is the job's one repo, at spec.RepoID: the adapter's own clone and
	// its configured remote and main branch.
	Repo contract.JobReposElem
	// Scratch is the run's own workspace directory (workspace kind "dir").
	Scratch string
}

// DeliverOutcome is what one Deliver call decided. Exactly one of Result and
// Failure is set. A non-nil error from Deliver means nothing was decided (its
// ctx ended): the payload records an interrupted exit.
type DeliverOutcome struct {
	Result  *contract.DeliveryResult
	Failure contract.FailureClass
}
