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

// applyEndFiling applies a run's end, folds what it reports about its account's quota and, when that end is an accepted success, files the backlog tasks its result
// asks for (found items, non-blocking review findings and, on a landing, the flaky tests a recheck named) in the same transaction, so a run that was refused, failed
// or rejected files nothing and a retried report files nothing twice.
func (w *writer) applyEndFiling(ctx context.Context, r runReport, ended contract.EventPayloadStageRunEnded) (outcome, error) {
	var specs []task.FoundSpec
	if ended.State == contract.TerminalStageRunStateSucceeded && ended.Result != nil {
		specs = task.FoundSpecs(r.agg.state.Task.Record, r.record.ID, *ended.Result, w.repoConfigured)
		specs = append(specs, task.FlakySpecs(r.agg.state.Task.Record, r.agg.state.Runs, *ended.Result)...)
	}
	out, err := w.applyTask(ctx, r.ev, ended, r.agg)
	if err != nil || out.rejected != nil {
		return out, err
	}
	if err := w.observeQuota(ctx, r, ended); err != nil {
		return outcome{}, err
	}
	if len(specs) == 0 {
		return out, nil
	}
	// A success whose result does not fit its stage, or whose metadata is refused, ends the run failed.
	after, err := w.loadTask(ctx, string(r.agg.state.Task.Record.ID))
	if err != nil {
		return outcome{}, err
	}
	i := slices.IndexFunc(after.state.Runs, func(x task.Run) bool { return x.Record.ID == r.record.ID })
	if i < 0 || after.state.Runs[i].Record.State != contract.StageRunStateSucceeded {
		return out, nil
	}
	for _, found := range specs {
		if err := w.fileFound(ctx, r, found); err != nil {
			return outcome{}, err
		}
	}
	return out, nil
}

func (w *writer) repoConfigured(id contract.Key) bool {
	return slices.ContainsFunc(w.e.cfg.Repos, func(r contract.ConfigReposElem) bool { return r.ID == id })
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
