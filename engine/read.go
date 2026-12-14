package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/store"
)

// TaskDetail reads one task with its runs, gates, live waits, timeline and
// totals from a single snapshot, evaluated at now. It reports false for a task
// that does not exist.
func TaskDetail(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	now contract.Timestamp,
	taskID contract.UUID,
) (contract.TaskDetail, bool, error) {
	return TaskDetailWith(ctx, db, cfg, now, taskID, Live{})
}

// TaskDetailWith is TaskDetail with the daemon's live facts offered to the waits.
func TaskDetailWith(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	now contract.Timestamp,
	taskID contract.UUID,
	live Live,
) (contract.TaskDetail, bool, error) {
	var detail contract.TaskDetail
	found := false
	skills, err := live.skills(ctx)
	if err != nil {
		return contract.TaskDetail{}, false, err
	}
	err = store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := readEngine(cfg).writer(tx).with(skills)
		w.live = live
		agg, err := w.loadTaskForRead(ctx, string(taskID))
		if err != nil || agg.state.Task == nil {
			return err
		}
		found = true
		detail, err = w.taskDetail(ctx, agg, now)
		return err
	})
	if err != nil {
		return contract.TaskDetail{}, false, fmt.Errorf("engine: task %s: %w", taskID, err)
	}
	return detail, found, nil
}

// StageRunRead reads one run's document, with its usage, from a single snapshot.
// It reports false for a run that does not exist.
func StageRunRead(ctx context.Context, db *sql.DB, cfg contract.Config, runID contract.UUID) (contract.StageRunRecord, bool, error) {
	var found contract.StageRunRecord
	ok := false
	err := store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := readEngine(cfg).writer(tx)
		row, err := w.q.GetStageRun(ctx, string(runID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		agg, err := w.loadTask(ctx, row.TaskID)
		if err != nil {
			return err
		}
		for _, run := range agg.state.Runs {
			if run.Record.ID == runID {
				found, err = withUsage(run.Record)
				ok = err == nil
				return err
			}
		}
		return errors.New("engine: the run is not of its task")
	})
	if err != nil {
		return contract.StageRunRecord{}, false, fmt.Errorf("engine: stage run %s: %w", runID, err)
	}
	return found, ok, nil
}

// StageRun reads the read model of one run from a single snapshot.
func (e *Engine) StageRun(ctx context.Context, runID contract.UUID) (contract.StageRunRecord, error) {
	var found contract.StageRunRecord
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		w := e.writer(tx)
		row, err := w.q.BrokerRun(ctx, string(runID))
		if err != nil {
			return err
		}
		agg, err := w.loadTask(ctx, row.TaskID)
		if err != nil {
			return err
		}
		for _, run := range agg.state.Runs {
			if run.Record.ID == runID {
				found, err = withUsage(run.Record)
				return err
			}
		}
		return errors.New("engine: the run is not of its task")
	})
	if err != nil {
		return contract.StageRunRecord{}, fmt.Errorf("engine: stage run %s: %w", runID, err)
	}
	return found, nil
}

// withUsage fills a run's derived usage, null while it has no invocation.
func withUsage(rec contract.StageRunRecord) (contract.StageRunRecord, error) {
	if len(rec.Invocations) == 0 {
		return rec, nil
	}
	var sum usageSum
	for _, inv := range rec.Invocations {
		if err := sum.add(inv.Usage); err != nil {
			return rec, err
		}
	}
	usage, err := sum.usage()
	if err != nil {
		return rec, err
	}
	rec.Usage = &usage
	return rec, nil
}

func (w *writer) taskDetail(ctx context.Context, agg aggregate, now contract.Timestamp) (contract.TaskDetail, error) {
	record := agg.state.Task.Record
	out := contract.TaskDetail{
		Schema:     "faro.api.v1.task_detail",
		StageRuns:  []contract.StageRunRecord{},
		Gates:      append([]contract.GateRecord{}, agg.state.Gates...),
		Waits:      []contract.Wait{},
		Timeline:   []contract.TimelineRow{},
		ComputedAt: now,
	}
	waited, rows, err := w.waitFacts(ctx, record.ID)
	if err != nil {
		return out, err
	}
	facts := make([]pipelineFact, 0, len(agg.state.Runs))
	var total usageSum
	for _, run := range agg.state.Runs {
		rec, err := withUsage(run.Record)
		if err != nil {
			return out, err
		}
		facts = append(facts, pipelineFact{stage: rec.Stage, attempt: rec.Attempt, state: rec.State, failure: rec.FailureClass})
		for _, inv := range rec.Invocations {
			if err := total.add(inv.Usage); err != nil {
				return out, err
			}
		}
		out.StageRuns = append(out.StageRuns, rec)
		admitted := rows[rec.ID]
		runningS := runSeconds(rec.RunningS, rec.StartedAt, rec.EndedAt, len(rec.Invocations) > 0, now)
		out.Timeline = append(out.Timeline, contract.TimelineRow{
			Stage: rec.Stage, StageRunID: rec.ID, Attempt: rec.Attempt, State: rec.State,
			CreatedAt: rec.CreatedAt, StartedAt: rec.StartedAt, EndedAt: rec.EndedAt,
			WaitedS: admitted.waitedS, Wait: admitted.wait, RunningS: runningS,
			RoutingKey: rec.RoutingKey, FailureClass: rec.FailureClass, Usage: rec.Usage,
		})
		out.Totals.RunningS += runningS
	}
	out.Totals.WaitedS = waited
	if out.Totals.Usage, err = total.usage(); err != nil {
		return out, err
	}
	out.Pipeline, out.PipelineUnavailable = []contract.PipelineNode{}, agg.unavailable
	if agg.unavailable == nil {
		out.Pipeline = pipelineNodes(agg.view, facts)
	}

	if record.State == contract.TaskStateQueued {
		record.EffectivePriorityClass, err = queue.EffectivePriority(record.EffectivePriorityClass,
			contract.Timestamp(agg.enqueuedAt), now, w.cfg.Limits.AgingS)
		if err != nil {
			return out, err
		}
	}
	out.Task = record

	snapshot, err := w.snapshot(ctx, now)
	if err != nil {
		return out, err
	}
	_, waits, err := queue.Evaluate(snapshot)
	if err != nil {
		return out, err
	}
	out.Waits = append(out.Waits, waits[record.ID]...)
	for _, run := range agg.state.Runs {
		out.Waits = append(out.Waits, w.liveWaits(ctx, waits[run.Record.ID], run.Record)...)
	}
	return out, nil
}

type admission struct {
	waitedS int
	wait    *contract.WaitSplit
}

// waitFacts sums what the claim and admit decisions of a task recorded, and keeps
// each run's own admission.
func (w *writer) waitFacts(
	ctx context.Context,
	taskID contract.UUID,
) (int, map[contract.UUID]admission, error) {
	events, err := w.q.TaskTimelineEvents(ctx, nullable(&taskID))
	if err != nil {
		return 0, nil, fmt.Errorf("engine: timeline: %w", err)
	}
	total := 0
	runs := map[contract.UUID]admission{}
	for _, event := range events {
		kind := contract.EventKind(event.Kind)
		if kind != contract.EventKindTaskClaimed && kind != contract.EventKindStageRunAdmitted {
			continue
		}
		var decision struct {
			WaitedS int                `json:"waited_s"`
			Wait    contract.WaitSplit `json:"wait"`
		}
		if err := json.Unmarshal([]byte(event.PayloadJson), &decision); err != nil {
			return 0, nil, fmt.Errorf("engine: timeline event %d: %w", event.Seq, err)
		}
		total += decision.WaitedS
		if kind == contract.EventKindStageRunAdmitted {
			if !event.StageRunID.Valid {
				return 0, nil, errors.New("engine: an admission names no run")
			}
			runs[contract.UUID(event.StageRunID.String)] = admission{waitedS: decision.WaitedS, wait: &decision.Wait}
		}
	}
	return total, runs, nil
}
