package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// applyEndFiling applies a run's end, folds what it reports about its account's quota, files the backlog tasks its
// result asks for and settles the runs that rode its batch, all in the same transaction, so a run that was refused,
// failed or rejected files and settles nothing and a retried report does neither twice.
func (w *writer) applyEndFiling(ctx context.Context, r runReport, ended contract.EventPayloadStageRunEnded) (outcome, error) {
	var specs []task.FoundSpec
	if ended.State == contract.TerminalStageRunStateSucceeded {
		specs = w.filingSpecs(r.agg, r.record.ID, ended.Result)
	}
	out, err := w.applyTask(ctx, r.ev, ended, r.agg)
	if err != nil || out.rejected != nil {
		return out, err
	}
	if err := w.observeQuota(ctx, r, ended); err != nil {
		return outcome{}, err
	}
	if err := w.watchRoute(ctx, r.record.Route, ended); err != nil {
		return outcome{}, err
	}
	if err := w.fileSpecs(ctx, r, r.record.ID, specs); err != nil {
		return outcome{}, err
	}
	if err := w.settleRiders(ctx, r); err != nil {
		return outcome{}, err
	}
	return out, nil
}

// filingSpecs are the backlog tasks an accepted success of run would file (found items, non-blocking review findings
// and, on a landing, the flaky tests a recheck named), none for no result.
func (w *writer) filingSpecs(agg aggregate, run contract.UUID, result *contract.EventPayloadStageRunEndedResult) []task.FoundSpec {
	if result == nil {
		return nil
	}
	specs := task.FoundSpecs(agg.state.Task.Record, run, *result, w.repoConfigured)
	return append(specs, task.FlakySpecs(agg.state.Task.Record, agg.state.Runs, *result)...)
}

// fileSpecs files specs once run has ended succeeded: a success whose result does not fit its stage, or whose metadata
// is refused, ends the run failed.
func (w *writer) fileSpecs(ctx context.Context, r runReport, run contract.UUID, specs []task.FoundSpec) error {
	if len(specs) == 0 {
		return nil
	}
	after, err := w.loadTask(ctx, string(r.agg.state.Task.Record.ID))
	if err != nil {
		return err
	}
	i := slices.IndexFunc(after.state.Runs, func(x task.Run) bool { return x.Record.ID == run })
	if i < 0 || after.state.Runs[i].Record.State != contract.StageRunStateSucceeded {
		return nil
	}
	for _, found := range specs {
		if err := w.fileFound(ctx, r, found); err != nil {
			return err
		}
	}
	return nil
}

func (w *writer) repoConfigured(id contract.Key) bool {
	return slices.ContainsFunc(w.cfg.Repos, func(r contract.ConfigReposElem) bool { return r.ID == id })
}

// fileFound records one found item as a backlog task of the parent's pinned work type, caused by the run's end. The
// spec's key (parent and item identity) names it for the system actor, so an item already filed is not filed again.
func (w *writer) fileFound(ctx context.Context, r runReport, found task.FoundSpec) error {
	spec := found.Spec
	identity := sha256.Sum256([]byte(found.Identity))
	spec.IdempotencyKey = contract.IdempotencyKey("found-" + string(r.agg.state.Task.Record.ID) + "-" + hex.EncodeToString(identity[:]))
	if _, filed, err := w.prior(ctx, systemActor, spec.IdempotencyKey); err != nil || filed {
		return err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("engine: encode found spec: %w", err)
	}
	// No caller sent this spec, so its hash is over the encoding faro itself recorded.
	sum := sha256.Sum256(raw)
	parent := r.agg.state.Task.Record
	taskID := w.e.newID()
	causation := contract.EventRecordCausationKindEvent
	ev := contract.EventRecord{
		ID:             w.e.newID(),
		Ts:             r.ev.Ts,
		Kind:           contract.EventKindTaskSubmitted,
		TaskID:         &taskID,
		Actor:          systemActor,
		IdempotencyKey: &spec.IdempotencyKey,
		CausationID:    &r.ev.ID,
		CausationKind:  &causation,
	}
	payload := contract.EventPayloadTaskSubmitted{Spec: spec, WorkType: parent.WorkType, SubmitSHA256: contract.SHA256(hex.EncodeToString(sum[:]))}
	result, err := w.applyTask(ctx, ev, payload, aggregate{graph: r.agg.graph, notifyOnEnd: effectiveNotifyOnEnd(spec, r.agg.decl)})
	if err != nil {
		return err
	}
	if result.rejected != nil {
		return fmt.Errorf("engine: found task rejected: %s", *result.rejected)
	}
	return nil
}
