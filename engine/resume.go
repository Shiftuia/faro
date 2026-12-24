package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/store"
)

// ResumeTask creates a task that continues an ended task from its newest recorded output: the ended task's spec,
// rerun_of_task_id naming it and a resume record of that output, entering at the request's stage or the work type's
// entry. It is intake's own path, so a repeat of the same request answers the first task and a refusal stores
// nothing and consumes no key. The checks run in the order api-write.v1 names: the task has ended without landing, it
// recorded an output, the stage can start from it.
func (e *Engine) ResumeTask(
	ctx context.Context,
	actor contract.Actor,
	taskID contract.UUID,
	req contract.ResumeRequest,
) (contract.IntakeResponse, error) {
	if err := checkID(taskID); err != nil {
		return contract.IntakeResponse{}, err
	}
	submit, err := resumeSubmitSHA(taskID, req)
	if err != nil {
		return contract.IntakeResponse{}, err
	}
	ended, err := e.endedSpec(ctx, taskID)
	if err != nil {
		return contract.IntakeResponse{}, err
	}
	return e.createTask(ctx, actor, intake{key: req.IdempotencyKey, submit: submit, spec: ended,
		admit: func(ctx context.Context, w *writer, source contract.Actor) (contract.EventPayloadTaskSubmitted, declaration, *Refusal, error) {
			return w.admitResume(ctx, taskID, req, submit, source)
		}}, nil)
}

// resumeSubmitSHA hashes the resume request with the ended task's id: the same key naming another task, stage or
// note is another request. The engine alone writes and compares it, so a struct's fixed field order is canonical enough.
func resumeSubmitSHA(taskID contract.UUID, req contract.ResumeRequest) (contract.SHA256, error) {
	raw, err := json.Marshal(struct {
		Request contract.ResumeRequest `json:"request"`
		TaskID  contract.UUID          `json:"task_id"`
	}{req, taskID})
	if err != nil {
		return "", fmt.Errorf("engine: encode resume request: %w", err)
	}
	sum := sha256.Sum256(raw)
	return contract.SHA256(hex.EncodeToString(sum[:])), nil
}

// endedSpec is the spec of a task, for the intake guard that reads its work type and repos outside the writer's
// transaction; the zero spec for a task that does not exist, which the transaction refuses.
func (e *Engine) endedSpec(ctx context.Context, id contract.UUID) (contract.TaskSpec, error) {
	row, err := store.New(e.db).GetTask(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return contract.TaskSpec{}, nil
	}
	if err != nil {
		return contract.TaskSpec{}, fmt.Errorf("engine: task %s: %w", id, err)
	}
	return decodeHistory[contract.TaskSpec]("faro/task-spec.v1", []byte(row.SpecJson))
}

// admitResume reads the ended task and builds the task.submitted payload of its resume, or names why it is refused.
func (w *writer) admitResume(
	ctx context.Context,
	taskID contract.UUID,
	req contract.ResumeRequest,
	submit contract.SHA256,
	source contract.Actor,
) (contract.EventPayloadTaskSubmitted, declaration, *Refusal, error) {
	var none contract.EventPayloadTaskSubmitted
	agg, err := w.loadTaskForRead(ctx, string(taskID))
	if err != nil {
		return none, declaration{}, nil, err
	}
	if agg.state.Task == nil {
		return none, declaration{}, refuse(contract.ErrorCodeUnknownTask, "unknown task"), nil
	}
	resume, err := task.ResumeFrom(agg.state)
	switch {
	case errors.Is(err, task.ErrResumeNotEnded):
		return none, declaration{}, refuse(contract.ErrorCodeInvalidTransition, err.Error()), nil
	case errors.Is(err, task.ErrResumeNoOutput):
		return none, declaration{}, refuse(contract.ErrorCodeNoOutput, err.Error()), nil
	case err != nil:
		return none, declaration{}, nil, err
	}
	old := agg.state.Task.Record
	if len(old.Spec.Inputs) > 0 || suppliedMCPToken(old.Spec) {
		// The input files live in the ended task's own directory, which no other task reads; a token the task
		// supplied is gone with its end and its stored spec holds only the redaction.
		return none, declaration{}, refuse(contract.ErrorCodeSchemaInvalid, "a task with input files or its own MCP server tokens cannot be resumed"), nil
	}
	spec := old.Spec
	spec.IdempotencyKey = req.IdempotencyKey
	spec.BriefMD = task.ResumeBrief(old, req.Note)
	spec.RerunOfTaskID = &taskID
	spec.Release = nil
	if req.NotifyRef != nil {
		spec.NotifyRef = req.NotifyRef
	}
	ref, decl, refusal, err := w.admitSpec(ctx, spec, source)
	if err != nil || refusal != nil {
		return none, decl, refusal, err
	}
	resume.FromStage = decl.graph.Entry()
	if req.FromStage != nil {
		resume.FromStage = *req.FromStage
	}
	if stage, found := decl.graph.Stage(resume.FromStage); !found || !task.ResumableAt(stage) {
		return none, decl, resumeStageRefusal(resume.FromStage), nil
	}
	if refusal, err := w.refuseIfPaused(ctx, spec); err != nil || refusal != nil {
		return none, decl, refusal, err
	}
	return contract.EventPayloadTaskSubmitted{Spec: spec, WorkType: ref, SubmitSHA256: submit, Resume: &resume}, decl, nil, nil
}

// resumeStageRefusal is the 422 of a from_stage the work type lacks or whose run checks out no output.
func resumeStageRefusal(stage contract.Key) *Refusal {
	detail := "stage " + string(stage) + " is not a stage of the work type that starts from a task's output"
	r := refuse(contract.ErrorCodeSchemaInvalid, detail)
	r.Details = []contract.ErrorDetailsElem{{Path: "/from_stage", Keyword: "stage", Message: detail}}
	return r
}
