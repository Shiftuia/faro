package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// This file carries a landing batch across its members' aggregates (core/landing): an admission takes the riders in,
// and the end of the carrier's run settles them, each in the transaction of the carrier's input.

// queueLandings is every repo's landing queue as the queue read shows it. A batch still forming shows as current,
// as its members already wait on its carrier.
func (w *writer) queueLandings(ctx context.Context, snapshot queue.Snapshot) ([]contract.QueueLanding, error) {
	out := []contract.QueueLanding{}
	seq := func(taskID contract.UUID) (contract.Seq, error) {
		agg, err := w.loadTask(ctx, string(taskID))
		if err != nil {
			return 0, err
		}
		return agg.state.Task.Record.Seq, nil
	}
	for _, q := range queue.Landings(snapshot) {
		row := contract.QueueLanding{RepoID: q.Repo, Queued: []contract.QueueLandingMember{}}
		if len(q.Current) > 0 {
			carrier := q.Current[0]
			row.Current = &contract.QueueLandingBatch{
				BatchID: q.BatchID(), CarrierRunID: carrier.ID, Stage: snapshot.Runs[carrier.ID].Task.Stage, Tasks: []contract.Seq{},
			}
			for _, m := range q.Current {
				n, err := seq(m.TaskID)
				if err != nil {
					return nil, err
				}
				row.Current.Tasks = append(row.Current.Tasks, n)
			}
		}
		for _, m := range q.Queued {
			if !m.Waiting {
				continue
			}
			n, err := seq(m.TaskID)
			if err != nil {
				return nil, err
			}
			row.Queued = append(row.Queued, contract.QueueLandingMember{
				Position: len(row.Queued) + 1, StageRunID: m.ID, TaskID: m.TaskID, TaskSeq: n,
			})
		}
		out = append(out, row)
	}
	return out, nil
}

// applyAdmission applies a scheduler decision. An admission that names a batch builds the carrier's job from every
// member's aggregate and marks the riders as taken in.
func (w *writer) applyAdmission(
	ctx context.Context, ev contract.EventRecord, payload any, agg aggregate, batch *contract.LandingBatch,
) (outcome, error) {
	if batch == nil {
		return w.applyTask(ctx, ev, payload, agg)
	}
	riders, err := w.batchRuns(ctx, batch.Runs)
	if err != nil {
		return outcome{}, err
	}
	for _, id := range batch.Runs {
		member, ok := riders[id]
		if !ok {
			return outcome{}, fmt.Errorf("engine: batch run %s is not active", id)
		}
		of, err := w.loadTask(ctx, member.TaskID)
		if err != nil {
			return outcome{}, err
		}
		env, err := w.taskEnv(ctx, of)
		if err != nil {
			return outcome{}, err
		}
		spec, err := task.MemberSpec(of.state, id, env)
		if err != nil {
			return outcome{}, err
		}
		agg.members = append(agg.members, spec)
	}
	out, err := w.applyTask(ctx, ev, payload, agg)
	if err != nil || out.rejected != nil {
		return out, err
	}
	for _, id := range batch.Runs {
		member := riders[id]
		if id == *ev.StageRunID || contract.UUID(member.LandingBatch.String) == batch.ID {
			continue
		}
		change := contract.EventPayloadStageRunBatched{Change: contract.LandingBatchChangeJoined, BatchID: batch.ID}
		if err := w.applyBatched(ctx, ev, member.TaskID, id, change); err != nil {
			return outcome{}, err
		}
	}
	return out, nil
}

// batchRuns are the active runs among ids, by id.
func (w *writer) batchRuns(ctx context.Context, ids []contract.UUID) (map[contract.UUID]store.ActiveStageRunsRow, error) {
	rows, err := w.q.ActiveStageRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("engine: active stage runs: %w", err)
	}
	out := map[contract.UUID]store.ActiveStageRunsRow{}
	for _, row := range rows {
		if slices.Contains(ids, contract.UUID(row.ID)) {
			out[contract.UUID(row.ID)] = row
		}
	}
	return out, nil
}

// applyBatched records what the batch did to the waiting run of another task, caused by the input cause. A settled
// run files what its result asks for, as a run that ended on its own would.
func (w *writer) applyBatched(
	ctx context.Context, cause contract.EventRecord, taskID string, run contract.UUID, change contract.EventPayloadStageRunBatched,
) error {
	agg, err := w.loadTask(ctx, taskID)
	if err != nil {
		return err
	}
	id, causation := contract.UUID(taskID), contract.EventRecordCausationKindEvent
	ev := contract.EventRecord{
		ID: w.e.newID(), Ts: cause.Ts, Kind: contract.EventKindStageRunBatched, TaskID: &id, StageRunID: &run,
		Actor: systemActor, CausationID: &cause.ID, CausationKind: &causation,
	}
	var result *contract.EventPayloadStageRunEndedResult
	if r := change.Result; r != nil {
		result = &contract.EventPayloadStageRunEndedResult{
			Schema: r.Schema, RoutingKey: r.RoutingKey, Body: contract.EventPayloadStageRunEndedResultBody(r.Body),
		}
	}
	specs := w.filingSpecs(agg, run, result)
	out, err := w.applyTask(ctx, ev, change, agg)
	if err != nil {
		return err
	}
	if out.rejected != nil {
		return fmt.Errorf("engine: batch change %s of run %s rejected: %s", change.Change, run, *out.rejected)
	}
	return w.fileSpecs(ctx, runReport{ev: ev, agg: agg}, run, specs)
}

// settleRiders passes the result a carrier's run ended with on to the batch's other waiting runs.
func (w *writer) settleRiders(ctx context.Context, r runReport) error {
	after, err := w.loadTask(ctx, string(r.agg.state.Task.Record.ID))
	if err != nil {
		return err
	}
	i := slices.IndexFunc(after.state.Runs, func(x task.Run) bool { return x.Record.ID == r.record.ID })
	if i < 0 {
		return errors.New("engine: ended run " + string(r.record.ID) + " is gone")
	}
	carrier := after.state.Runs[i]
	if carrier.Batch == "" || carrier.Record.State != contract.StageRunStateSucceeded || carrier.Record.Result == nil {
		return nil
	}
	rows, err := w.q.ActiveStageRuns(ctx)
	if err != nil {
		return fmt.Errorf("engine: active stage runs: %w", err)
	}
	waiting := slices.DeleteFunc(rows, func(row store.ActiveStageRunsRow) bool {
		return contract.UUID(row.LandingBatch.String) != carrier.Batch || contract.Key(row.Stage) != carrier.Record.Stage ||
			row.State != string(contract.StageRunStateWaiting)
	})
	slices.SortFunc(waiting, func(a, b store.ActiveStageRunsRow) int { return int(a.CreatedSeq - b.CreatedSeq) })
	if carrier.Record.Kind == contract.StageKindIntegrate {
		return w.settleIntegrate(ctx, r.ev, carrier, waiting)
	}
	return w.settleCheck(ctx, r.ev, carrier, waiting)
}

// settleCheck gives a merged check's verdict to every waiting run whose change the checked tip holds.
func (w *writer) settleCheck(
	ctx context.Context, cause contract.EventRecord, carrier task.Run, waiting []store.ActiveStageRunsRow,
) error {
	rec := carrier.Record
	checked, _ := (*rec.Result)["commit"].(string)
	for _, row := range waiting {
		agg, err := w.loadTask(ctx, row.TaskID)
		if err != nil {
			return err
		}
		holds := slices.ContainsFunc(agg.state.Runs, func(x task.Run) bool {
			return x.Record.Output != nil && string(x.Record.Output.Commit) == checked
		})
		if !holds {
			continue
		}
		change := contract.EventPayloadStageRunBatched{
			Change: contract.LandingBatchChangeSettled, BatchID: carrier.Batch,
			Result: &contract.EventPayloadStageRunBatchedResult{
				Schema: *rec.ResultSchema, RoutingKey: *rec.RoutingKey, TreeSHA: rec.TreeSHA,
				Body: contract.EventPayloadStageRunBatchedResultBody(*rec.Result),
			},
		}
		if err := w.applyBatched(ctx, cause, row.TaskID, contract.UUID(row.ID), change); err != nil {
			return err
		}
	}
	return nil
}

// settleIntegrate gives each waiting member its own verdict of the carrier's integrate result; a deferred one leaves
// the batch and keeps its place in the queue.
func (w *writer) settleIntegrate(
	ctx context.Context, cause contract.EventRecord, carrier task.Run, waiting []store.ActiveStageRunsRow,
) error {
	raw, err := json.Marshal(carrier.Record.Result)
	if err != nil {
		return fmt.Errorf("engine: encode integrate result: %w", err)
	}
	var result contract.IntegrateResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("engine: integrate result of run %s: %w", carrier.Record.ID, err)
	}
	for _, row := range waiting {
		id := contract.UUID(row.ID)
		i := slices.IndexFunc(result.Members, func(m contract.IntegrateMember) bool { return m.StageRunID == id })
		if i < 0 {
			continue
		}
		change := contract.EventPayloadStageRunBatched{Change: contract.LandingBatchChangeLeft, BatchID: carrier.Batch}
		if m := result.Members[i]; m.Status != contract.IntegrateMemberStatusDeferred {
			settled, err := w.riderResult(ctx, row.TaskID, carrier.Record, result, m)
			if err != nil {
				return err
			}
			change.Change, change.Result = contract.LandingBatchChangeSettled, settled
		}
		if err := w.applyBatched(ctx, cause, row.TaskID, id, change); err != nil {
			return err
		}
	}
	return nil
}

// riderResult is the integrate result of one member of the carrier's: the same shape with the member's own values,
// and the carrier's tree for a member it landed or left unchecked.
func (w *writer) riderResult(
	ctx context.Context, taskID string, carrier contract.StageRunRecord, result contract.IntegrateResult,
	m contract.IntegrateMember,
) (*contract.EventPayloadStageRunBatchedResult, error) {
	own := result
	own.Status, own.Commit = contract.IntegrateStatus(m.Status), m.Commit
	own.Paths, own.CheckedBy = m.Paths, m.CheckedBy
	body, err := payloadMap(own)
	if err != nil {
		return nil, err
	}
	out := &contract.EventPayloadStageRunBatchedResult{
		Schema: contract.OutputContractFaroResultIntegrateV5, RoutingKey: contract.StageOutcome(m.Status), Body: body,
	}
	if m.Status == contract.IntegrateMemberStatusLanded || m.Status == contract.IntegrateMemberStatusUnchecked {
		out.TreeSHA = carrier.TreeSHA
	}
	if m.Status != contract.IntegrateMemberStatusUnchecked {
		return out, nil
	}
	agg, err := w.loadTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	def, ok := agg.graph.Stage(carrier.Stage)
	if !ok || result.Tip == nil || m.OutRef == nil {
		return nil, errors.New("engine: unchecked member of task " + taskID + " has no tip")
	}
	repo, _, err := task.RequiredRepoLease(def, agg.state.Task.Record.Spec.Repos)
	if err != nil {
		return nil, err
	}
	out.Output = &contract.StageOutput{RepoID: repo, Base: result.Main, Commit: *result.Tip, Ref: *m.OutRef}
	return out, nil
}
