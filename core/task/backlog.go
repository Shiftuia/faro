package task

import (
	"errors"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

// initialState is the state a submitted spec is recorded in: backlog when it asks not to be released, else queued.
func initialState(spec contract.TaskSpec) contract.TaskState {
	if spec.Release != nil && !*spec.Release {
		return contract.TaskStateBacklog
	}
	return contract.TaskStateQueued
}

// applyBacklogInput routes the inputs of the backlog and its housekeeping by their kind: release, labels, priority
// and archive. A payload of another kind's type is refused, never applied as the input its type names.
func applyBacklogInput(s State, in Input, env Env, ids IDSource) (Output, error) {
	kind := in.Event.Kind
	switch kind {
	case contract.EventKindTaskReleased:
		if p, ok := in.Payload.(contract.EventPayloadTaskReleased); ok {
			return applyReleased(s, in, p, env, ids)
		}
	case contract.EventKindTaskLabelled:
		if p, ok := in.Payload.(contract.EventPayloadTaskLabelled); ok {
			return applyLabelled(s, in, p, ids)
		}
	case contract.EventKindTaskPrioritySet:
		if p, ok := in.Payload.(contract.EventPayloadTaskPrioritySet); ok {
			return applyPrioritySet(s, in, p, ids)
		}
	case contract.EventKindTaskArchived:
		if _, ok := in.Payload.(contract.EventPayloadTaskArchived); ok {
			return applyArchived(s, in, ids)
		}
	case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindTaskClaimed,
		contract.EventKindGateAnswered, contract.EventKindStageRunAdmitted, contract.EventKindStageRunStarted,
		contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved, contract.EventKindSwitchSet,
		contract.EventKindCommandFinished, contract.EventKindConfigApplied, contract.EventKindStageRunUnitQuiesced,
		contract.EventKindAlertRaised, contract.EventKindAlertCleared, contract.EventKindBrokerEventImported, contract.EventKindDigestComposed, contract.EventKindQuotaProbed,
		contract.EventKindTaskStateChanged, contract.EventKindStageRunCreated, contract.EventKindGateOpened,
		contract.EventKindGateClosed, contract.EventKindEventRejected, contract.EventKindStageRunBatched:
		return Output{}, errors.New("task: event kind " + string(kind) + " is not a backlog input")
	default:
		return Output{}, errors.New("task: unknown event kind " + string(kind))
	}
	return Output{}, errors.New("task: payload type mismatch for " + string(kind))
}

// applyReleased moves a backlog task to queued on the declaration the release re-pinned; the release's own seq
// becomes its queue position, so it queues behind every task submitted before the release.
func applyReleased(s State, in Input, p contract.EventPayloadTaskReleased, env Env, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	if s.Task.Record.State != contract.TaskStateBacklog {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is not in backlog"), nil
	}
	from := s.Task.Record.State
	s.Task.Record.State = contract.TaskStateQueued
	s.Task.Record.WorkType = p.WorkType
	s.Task.Record.ModelDataUse = copyPtr(p.ModelDataUse)
	s.Task.Record.UpdatedAt = in.Event.Ts
	s.Task.EnqueueSeq = in.Event.Seq
	ev := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:  &from,
		To:    contract.TaskStateQueued,
		Cause: contract.StateCauseReleased,
	})
	return enterEntry(s, in, env, ids, ev)
}

// applyLabelled adds and removes labels in any state. Adding a label the task has or removing one it lacks is
// no change; the edit still names at least one label and none twice.
func applyLabelled(s State, in Input, p contract.EventPayloadTaskLabelled, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	if len(p.Add)+len(p.Remove) == 0 {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "the edit names no label"), nil
	}
	for _, label := range slices.Concat(p.Add, p.Remove) {
		if !validKey(string(label)) {
			return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "a label breaks the key rule"), nil
		}
	}
	for _, label := range p.Add {
		if slices.Contains(p.Remove, label) {
			return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "a label is both added and removed"), nil
		}
	}
	labels := slices.Clone(s.Task.Record.Labels)
	for _, label := range p.Add {
		if !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	labels = slices.DeleteFunc(labels, func(l contract.TaskLabel) bool { return slices.Contains(p.Remove, l) })
	slices.Sort(labels)
	s.Task.Record.Labels = labels
	return Output{State: s}, nil
}

// applyPrioritySet changes the class of a backlog task: once queued, its class is its place in the queue.
func applyPrioritySet(s State, in Input, p contract.EventPayloadTaskPrioritySet, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	if s.Task.Record.State != contract.TaskStateBacklog {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is not in backlog"), nil
	}
	if !validPriorityClass(p.PriorityClass) {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "unknown priority class"), nil
	}
	s.Task.Record.EffectivePriorityClass = p.PriorityClass
	return Output{State: s}, nil
}

// applyArchived marks a done or cancelled task archived, once.
func applyArchived(s State, in Input, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	if !isTerminalTask(s.Task.Record.State) || s.Task.Record.ArchivedAt != nil {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is not closed or is already archived"), nil
	}
	s.Task.Record.ArchivedAt = ptr(in.Event.Ts)
	return Output{State: s}, nil
}
