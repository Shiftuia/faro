package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// maxFailureMessageRunes is task_result's failure.message bound.
const maxFailureMessageRunes = 4000

// TaskResultWith reads what a client polls for one task: its state, a status derived from it and its outcome, the
// validated output on success and the failure otherwise, and the live waits, from one snapshot evaluated at now.
// It reports false for a task that does not exist and refuses (no_client_result) one whose work type has no client
// result, whose outcome and last run mean nothing to a client. The statements it runs do not grow with the task's runs.
func TaskResultWith(
	ctx context.Context,
	db *sql.DB,
	cfg contract.Config,
	now contract.Timestamp,
	taskID contract.UUID,
	live Live,
) (contract.TaskResult, bool, error) {
	var out contract.TaskResult
	found := false
	// The waits come from the scheduler's own evaluation, which judges a run's route by its role: without the
	// roles a client polling its result would never see why its run waits for an account.
	skills, err := live.skills(ctx)
	if err != nil {
		return contract.TaskResult{}, false, err
	}
	err = store.ReadTx(ctx, db, func(tx *sql.Tx) error {
		w := readEngine(cfg).writer(tx).with(skills)
		w.live, w.models = live, live.Catalog
		agg, err := w.loadTaskForRead(ctx, string(taskID))
		if err != nil || agg.state.Task == nil {
			return err
		}
		found = true
		if !agg.view.Intake.ClientResult {
			return refuse(contract.ErrorCodeNoClientResult, "the task's work type has no client result")
		}
		detail, err := w.taskDetail(ctx, agg, now)
		if err != nil {
			return err
		}
		out, err = w.taskResult(ctx, detail)
		return err
	})
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return contract.TaskResult{}, true, refusal
	}
	if err != nil {
		return contract.TaskResult{}, false, fmt.Errorf("engine: result of task %s: %w", taskID, err)
	}
	return out, found, nil
}

func (w *writer) taskResult(ctx context.Context, detail contract.TaskDetail) (contract.TaskResult, error) {
	rec := detail.Task
	out := contract.TaskResult{
		Schema: "faro.api.v1.task_result", TaskID: rec.ID, Seq: rec.Seq, State: rec.State,
		Status: resultStatus(rec), Final: rec.State == contract.TaskStateDone || rec.State == contract.TaskStateCancelled,
		Outcome: rec.Outcome, Waits: detail.Waits, ComputedAt: detail.ComputedAt,
	}
	if out.Final {
		out.Waits = []contract.Wait{}
	}
	for _, g := range detail.Gates {
		if g.State == contract.GateStateOpen && out.Status == contract.TaskResultStatusBlocked {
			id := g.ID
			out.GateID = &id
		}
	}
	if len(detail.StageRuns) == 0 {
		return out, nil
	}
	last := detail.StageRuns[len(detail.StageRuns)-1]
	switch out.Status {
	case contract.TaskResultStatusSucceeded:
		if last.Result == nil {
			return out, nil
		}
		out.Output, _ = (*last.Result)["output"].(map[string]any)
		out.Summary = textOf(*last.Result, "summary")
	case contract.TaskResultStatusFailed:
		failure, summary, err := w.resultFailure(ctx, rec.ID, last)
		if err != nil {
			return out, err
		}
		out.Failure, out.Summary = failure, summary
	case contract.TaskResultStatusQueued, contract.TaskResultStatusRunning, contract.TaskResultStatusBlocked,
		contract.TaskResultStatusCancelled:
	}
	return out, nil
}

// resultStatus is the client's view of a task: done with the outcome succeeded is succeeded, with any other
// outcome (failed, declined) it is failed.
func resultStatus(rec contract.TaskRecord) contract.TaskResultStatus {
	switch rec.State {
	case contract.TaskStateBacklog, contract.TaskStateQueued:
		return contract.TaskResultStatusQueued
	case contract.TaskStateRunning:
		return contract.TaskResultStatusRunning
	case contract.TaskStateBlocked:
		return contract.TaskResultStatusBlocked
	case contract.TaskStateCancelled:
		return contract.TaskResultStatusCancelled
	case contract.TaskStateDone:
		if rec.Outcome != nil && rec.Outcome.Code == "succeeded" {
			return contract.TaskResultStatusSucceeded
		}
		return contract.TaskResultStatusFailed
	}
	return contract.TaskResultStatusRunning
}

func textOf(body map[string]any, key string) *string {
	s, ok := body[key].(string)
	if !ok || s == "" {
		return nil
	}
	return &s
}

// resultFailure is why a done task did not succeed: the agent's declined reason, or the class its last run failed
// with and, for invalid_output, where the result broke its schema (kept only in that run's stage_run.ended).
func (w *writer) resultFailure(ctx context.Context, taskID contract.UUID, last contract.StageRunRecord) (*contract.TaskResultFailure, *string, error) {
	if last.State == contract.StageRunStateSucceeded && last.Result != nil {
		reason := "the agent declined"
		if declined, ok := (*last.Result)["declined"].(map[string]any); ok {
			if text := textOf(declined, "reason"); text != nil {
				reason = *text
			}
		}
		return &contract.TaskResultFailure{Message: truncateRunes(reason, maxFailureMessageRunes),
			Violations: []contract.TaskResultFailureViolationsElem{}}, textOf(*last.Result, "summary"), nil
	}
	failure := &contract.TaskResultFailure{Class: last.FailureClass, Violations: []contract.TaskResultFailureViolationsElem{}}
	class := "failed"
	if last.FailureClass != nil {
		class = string(*last.FailureClass)
	}
	failure.Message = "the run failed: " + class
	if last.FailureClass == nil || *last.FailureClass != contract.FailureClassInvalidOutput {
		return failure, nil, nil
	}
	events, err := w.q.TaskTimelineEvents(ctx, nullable(&taskID))
	if err != nil {
		return nil, nil, fmt.Errorf("engine: timeline: %w", err)
	}
	for _, e := range events {
		if e.Kind != string(contract.EventKindStageRunEnded) || e.StageRunID.String != string(last.ID) {
			continue
		}
		var ended struct {
			Failure *struct {
				ValidatorErrors []contract.TaskResultFailureViolationsElem `json:"validator_errors"`
			} `json:"failure"`
		}
		if err := json.Unmarshal([]byte(e.PayloadJson), &ended); err != nil {
			return nil, nil, fmt.Errorf("engine: stage_run.ended %d: %w", e.Seq, err)
		}
		if ended.Failure != nil && ended.Failure.ValidatorErrors != nil {
			failure.Violations = ended.Failure.ValidatorErrors
		}
	}
	if len(failure.Violations) > 0 {
		places := make([]string, 0, len(failure.Violations))
		for _, v := range failure.Violations {
			places = append(places, "'"+v.Path+"' ("+v.Keyword+")")
		}
		failure.Message = truncateRunes("the output broke the result schema at "+strings.Join(places, ", "), maxFailureMessageRunes)
	}
	return failure, nil, nil
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
