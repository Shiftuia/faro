package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/store"
)

// archiveAfter is how long a task stays listed once it closed: past it the writer archives it, as an operator
// could have.
const archiveAfter = 30 * 24 * time.Hour

// ResolveTask names a task by its id, or by its seq in decimal (the CLI's #seq). A reference that is no seq is
// returned as it is, for the task read to find or not; found is false for a seq no task has.
func ResolveTask(ctx context.Context, db store.DBTX, ref string) (id contract.UUID, found bool, err error) {
	seq, isSeq := parseSeq(ref)
	if !isSeq {
		return contract.UUID(ref), true, nil
	}
	taskID, err := store.New(db).TaskIDBySeq(ctx, seq)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("engine: task #%s: %w", ref, err)
	}
	return contract.UUID(taskID), true, nil
}

// parseSeq reads a reference made only of ASCII digits as a seq; a number too large for one names no task.
func parseSeq(ref string) (int64, bool) {
	if ref == "" {
		return 0, false
	}
	for i := range len(ref) {
		if ref[i] < '0' || ref[i] > '9' {
			return 0, false
		}
	}
	seq, err := strconv.ParseInt(ref, 10, 64)
	if err != nil {
		return 0, true
	}
	return seq, true
}

// ResolveTask is the package function for a write: a seq no task has is the unknown_task refusal.
func (e *Engine) ResolveTask(ctx context.Context, ref string) (contract.UUID, error) {
	id, found, err := ResolveTask(ctx, e.db, ref)
	if err != nil {
		return "", err
	}
	if !found {
		return "", refuse(contract.ErrorCodeUnknownTask, "unknown task")
	}
	return id, nil
}

// ReleaseTask moves a backlog task to queued. The spec is checked again against the current config, the pause
// and the repos' contracts at their main branches included, and the work type re-pinned, as at intake; a refusal
// records nothing and leaves the task in backlog on its old pin.
func (e *Engine) ReleaseTask(
	ctx context.Context,
	actor contract.Actor,
	taskID contract.UUID,
	req contract.ReleaseRequest,
) (contract.Accepted, error) {
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		return prior.TaskID.String == string(taskID), nil
	}
	guarded, err := e.guardBacklogRepos(ctx, taskID)
	if err != nil {
		return contract.Accepted{}, err
	}
	return e.taskInput(ctx, actor, taskID, contract.EventKindTaskReleased, req.IdempotencyKey, same, unknownRelease,
		func(w *writer, agg *aggregate) (any, *Refusal, error) {
			current := agg.state.Task.Record.WorkType
			if agg.state.Task.Record.State == contract.TaskStateBacklog {
				spec := agg.state.Task.Record.Spec
				ref, decl, refusal, err := w.admitSpec(ctx, spec, agg.state.Task.Record.Source)
				if err != nil || refusal != nil {
					return nil, refusal, err
				}
				if refusal, err := w.refuseIfPaused(ctx, spec); err != nil || refusal != nil {
					return nil, refusal, err
				}
				if guarded.refusal != nil {
					return nil, guarded.refusal, nil
				}
				if refusal := w.refuseModel(spec, decl.decl, guarded.ceiling); refusal != nil {
					return nil, refusal, nil
				}
				current = ref
				// The release enters the entry stage of the pin it takes: the old one may no longer build a graph.
				agg.graph, agg.decl = decl.graph, decl.decl
			}
			return contract.EventPayloadTaskReleased{WorkType: current, ModelDataUse: guarded.ceiling}, nil, nil
		})
}

// guardBacklogRepos is guardRepos for the spec of taskID when it waits in backlog: the zero guard for any other task,
// which a release only reports on. It reads the spec outside the writer's transaction, as the guard's git reads need.
func (e *Engine) guardBacklogRepos(ctx context.Context, taskID contract.UUID) (repoGuard, error) {
	if e.intakeGuard == nil {
		return repoGuard{}, nil
	}
	var spec contract.TaskSpec
	var backlog bool
	err := store.ReadTx(ctx, e.db, func(tx *sql.Tx) error {
		agg, err := e.writer(tx).loadTaskForRead(ctx, string(taskID))
		if err == nil && agg.state.Task != nil {
			spec, backlog = agg.state.Task.Record.Spec, agg.state.Task.Record.State == contract.TaskStateBacklog
		}
		return err
	})
	if err != nil || !backlog {
		return repoGuard{}, err
	}
	return e.guardRepos(ctx, spec)
}

// unknownRelease is the payload recorded with the rejection of a release aimed at no task: a release carries no
// caller field, so any well-formed one replays the same.
var unknownRelease = contract.EventPayloadTaskReleased{WorkType: contract.WorkTypeRef{
	Name: "unknown", SHA256: contract.SHA256(strings.Repeat("0", 64)), Version: 1,
}}

// LabelTask adds and removes labels of a task in any state.
func (e *Engine) LabelTask(
	ctx context.Context,
	actor contract.Actor,
	taskID contract.UUID,
	req contract.LabelsRequest,
) (contract.Accepted, error) {
	payload := contract.EventPayloadTaskLabelled{Add: req.Add, Remove: req.Remove}
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		p, err := decodeStored[contract.EventPayloadTaskLabelled](
			"faro/event.v1#/$defs/payload/task_labelled", []byte(prior.PayloadJson))
		return prior.TaskID.String == string(taskID) && slices.Equal(p.Add, req.Add) && slices.Equal(p.Remove, req.Remove), err
	}
	return e.taskInput(ctx, actor, taskID, contract.EventKindTaskLabelled, req.IdempotencyKey, same, payload,
		func(*writer, *aggregate) (any, *Refusal, error) { return payload, nil, nil })
}

// PrioritizeTask sets the class of a backlog task.
func (e *Engine) PrioritizeTask(
	ctx context.Context,
	actor contract.Actor,
	taskID contract.UUID,
	req contract.PriorityRequest,
) (contract.Accepted, error) {
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		p, err := decodeStored[contract.EventPayloadTaskPrioritySet](
			"faro/event.v1#/$defs/payload/task_priority_set", []byte(prior.PayloadJson))
		return prior.TaskID.String == string(taskID) && p.PriorityClass == req.PriorityClass, err
	}
	payload := contract.EventPayloadTaskPrioritySet{PriorityClass: req.PriorityClass}
	return e.taskInput(ctx, actor, taskID, contract.EventKindTaskPrioritySet, req.IdempotencyKey, same, payload,
		func(*writer, *aggregate) (any, *Refusal, error) { return payload, nil, nil })
}

// ArchiveTask archives a done or cancelled task.
func (e *Engine) ArchiveTask(
	ctx context.Context,
	actor contract.Actor,
	taskID contract.UUID,
	req contract.ArchiveRequest,
) (contract.Accepted, error) {
	same := func(prior store.EventByIdempotencyKeyRow) (bool, error) {
		return prior.TaskID.String == string(taskID), nil
	}
	payload := contract.EventPayloadTaskArchived{}
	return e.taskInput(ctx, actor, taskID, contract.EventKindTaskArchived, req.IdempotencyKey, same, payload,
		func(*writer, *aggregate) (any, *Refusal, error) { return payload, nil, nil })
}

// taskInput is the one shape of the backlog's caller writes: a keyed input to one existing task, whose payload
// the build step may refuse before anything is recorded, and which may give the aggregate the graph it is applied on. The task loads as a read does, so a pin that no longer
// builds a graph never blocks the housekeeping of its task. unknown is the payload recorded with the rejection of
// an input aimed at no task: the caller's own wherever it carries fields, so an identical retry matches it.
func (e *Engine) taskInput(
	ctx context.Context,
	actor contract.Actor,
	taskID contract.UUID,
	kind contract.EventKind,
	key contract.IdempotencyKey,
	same func(store.EventByIdempotencyKeyRow) (bool, error),
	unknown any,
	build func(*writer, *aggregate) (any, *Refusal, error),
) (contract.Accepted, error) {
	if err := checkID(taskID); err != nil {
		return contract.Accepted{}, err
	}
	ev := contract.EventRecord{Kind: kind, TaskID: &taskID, Actor: actor, IdempotencyKey: &key}
	return e.keyed(ctx, ev, contract.ErrorCodeUnknownTask, same, func(w *writer, ev contract.EventRecord) (func() (outcome, error), error) {
		agg, err := w.loadTaskForRead(ctx, string(taskID))
		if err != nil {
			return nil, err
		}
		if agg.state.Task == nil {
			return func() (outcome, error) {
				return w.rejectInput(ctx, ev, unknown, contract.RejectReasonUnknownEntity)
			}, nil
		}
		payload, refusal, err := build(w, &agg)
		if err != nil {
			return nil, err
		}
		if refusal != nil {
			return nil, refusal
		}
		return func() (outcome, error) { return w.applyTask(ctx, ev, payload, agg) }, nil
	})
}

// archiveDue applies the 30-day rule: the oldest closed task past it is archived by the system, one per
// transaction like every scheduling decision. It reports whether it archived one.
func (w *writer) archiveDue(ctx context.Context, now contract.Timestamp) (bool, error) {
	at, err := time.Parse(time.RFC3339Nano, string(now))
	if err != nil {
		return false, fmt.Errorf("engine: archive time: %w", err)
	}
	id, err := w.q.NextArchivableTask(ctx, at.Add(-archiveAfter).UTC().Format(canonicalUTCLayout))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("engine: next archivable task: %w", err)
	}
	agg, err := w.loadTaskForRead(ctx, id)
	if err != nil {
		return false, err
	}
	taskID := contract.UUID(id)
	ev := contract.EventRecord{ID: w.e.newID(), Ts: now, Kind: contract.EventKindTaskArchived, TaskID: &taskID, Actor: systemActor}
	result, err := w.applyTask(ctx, ev, contract.EventPayloadTaskArchived{}, agg)
	if err != nil {
		return false, err
	}
	if result.rejected != nil {
		return false, errors.New("engine: the archive of closed task " + id + " was rejected: " + string(*result.rejected))
	}
	return true, nil
}

// TaskSource is the actor that submitted a task, for a write a caller may make on its own task alone; an id no
// task has is the unknown_task refusal.
func (e *Engine) TaskSource(ctx context.Context, id contract.UUID) (contract.Actor, error) {
	row, err := store.New(e.db).GetTask(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return contract.Actor{}, refuse(contract.ErrorCodeUnknownTask, "unknown task")
	}
	if err != nil {
		return contract.Actor{}, fmt.Errorf("engine: task %s: %w", id, err)
	}
	return contract.Actor{Kind: contract.ActorKind(row.SourceKind), ID: row.SourceID}, nil
}
