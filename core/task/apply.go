package task

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/core/pricing"
)

const (
	extendBudgetMinS   = 60
	extendBudgetMaxS   = 86400
	maxDurationStepS   = 1_000_000_000 // 1e9 s = 1e18 ns, strictly below math.MaxInt64 ns
	canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"
)

var (
	systemActor   = contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	minContractTS = time.Date(1, time.January, 1, 0, 0, 0, 0, time.UTC)
	maxContractTS = time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)
)

// Apply applies one task-aggregate input event purely and deterministically.
// gateKindTable is the generated gate policy; a test swaps in a regenerated row to prove core follows it.
var gateKindTable = contract.GateKindTable

func Apply(s State, in Input, env Env, ids IDSource) (Output, error) {
	inTS, err := validateApplyArgs(s, in, env, ids)
	if err != nil {
		return Output{}, err
	}
	in.Event.Ts = formatUTC(inTS)
	next := cloneState(s)
	switch in.Event.Kind {
	case contract.EventKindTaskSubmitted:
		p, ok := in.Payload.(contract.EventPayloadTaskSubmitted)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for task.submitted")
		}
		return applySubmitted(next, in, p, env, ids)
	case contract.EventKindTaskCancelled:
		p, ok := in.Payload.(contract.EventPayloadTaskCancelled)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for task.cancelled")
		}
		return applyCancelled(next, in, p, env, ids)
	case contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet,
		contract.EventKindTaskArchived:
		return applyBacklogInput(next, in, env, ids)
	case contract.EventKindTaskClaimed:
		p, ok := in.Payload.(contract.EventPayloadTaskClaimed)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for task.claimed")
		}
		return applyClaimed(next, in, p, env, ids)
	case contract.EventKindGateAnswered:
		p, ok := in.Payload.(contract.EventPayloadGateAnswered)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for gate.answered")
		}
		return applyGateAnswered(next, in, inTS, p, env, ids)
	case contract.EventKindStageRunAdmitted:
		p, ok := in.Payload.(contract.EventPayloadStageRunAdmitted)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for stage_run.admitted")
		}
		return applyAdmitted(next, in, inTS, p, env, ids)
	case contract.EventKindStageRunStarted:
		p, ok := in.Payload.(contract.EventPayloadStageRunStarted)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for stage_run.started")
		}
		return applyStarted(next, in, p, ids)
	case contract.EventKindStageRunEnded:
		p, ok := in.Payload.(contract.EventPayloadStageRunEnded)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for stage_run.ended")
		}
		return applyEnded(next, in, inTS, p, env, ids)
	case contract.EventKindStageRunBatched:
		p, ok := in.Payload.(contract.EventPayloadStageRunBatched)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for stage_run.batched")
		}
		return applyBatched(next, in, in.Event.Ts, p, env, ids)
	case contract.EventKindStageRunCapacityObserved:
		p, ok := in.Payload.(contract.EventPayloadStageRunCapacityObserved)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for stage_run.capacity_observed")
		}
		return applyCapacityObserved(next, in, p, env, ids)
	case contract.EventKindSwitchSet, contract.EventKindCommandFinished, contract.EventKindConfigApplied,
		contract.EventKindStageRunUnitQuiesced, contract.EventKindAlertRaised, contract.EventKindAlertCleared, contract.EventKindBrokerEventImported, contract.EventKindDigestComposed, contract.EventKindQuotaProbed,
		contract.EventKindTaskStateChanged, contract.EventKindStageRunCreated, contract.EventKindGateOpened,
		contract.EventKindGateClosed, contract.EventKindEventRejected:
		return Output{}, errors.New("task: event kind " + string(in.Event.Kind) + " is not a core/task input")
	default:
		return Output{}, errors.New("task: unknown event kind " + string(in.Event.Kind))
	}
}

func validateApplyArgs(s State, in Input, env Env, ids IDSource) (time.Time, error) {
	if env.Graph == nil && needsGraph(s, in.Event.Kind) {
		return time.Time{}, errors.New("task: nil graph")
	}
	if ids == nil {
		return time.Time{}, errors.New("task: nil IDSource")
	}
	if in.Event.TaskID == nil || *in.Event.TaskID == "" {
		return time.Time{}, errors.New("task: missing task_id")
	}
	if !validActorKind(in.Event.Actor.Kind) {
		return time.Time{}, errors.New("task: unknown actor kind " + string(in.Event.Actor.Kind))
	}
	if in.Event.CausationKind != nil && !validCausationKind(*in.Event.CausationKind) {
		return time.Time{}, errors.New("task: unknown causation kind " + string(*in.Event.CausationKind))
	}
	inTS, err := parseUTC(in.Event.Ts)
	if err != nil {
		return time.Time{}, err
	}
	if err := validateState(s, env); err != nil {
		return time.Time{}, err
	}
	if s.Task != nil && *in.Event.TaskID != s.Task.Record.ID {
		return time.Time{}, errors.New("task: input task_id does not match state task")
	}
	return inTS, nil
}

func applySubmitted(s State, in Input, p contract.EventPayloadTaskSubmitted, env Env, ids IDSource) (Output, error) {
	if err := validateTaskSpecEnums(p.Spec); err != nil {
		return Output{}, err
	}
	if s.Task != nil {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task already exists"), nil
	}
	taskID := *in.Event.TaskID
	// A held task is recorded, not admitted: the scheduler reads only queued tasks, and task.released queues it later.
	state, labels := initialState(p.Spec), append([]contract.TaskLabel{}, p.Spec.Labels...)
	slices.Sort(labels)
	var resume *contract.TaskResume
	var current *contract.Key
	if p.Resume != nil {
		resume, current = ptr(*p.Resume), ptr(p.Resume.FromStage)
	}
	s.Task = &Task{
		EnqueueSeq: in.Event.Seq,
		Record: contract.TaskRecord{
			ID:                     taskID,
			Seq:                    in.Event.Seq,
			Spec:                   cloneTaskSpec(p.Spec),
			WorkType:               p.WorkType,
			SubmitSHA256:           p.SubmitSHA256,
			Source:                 in.Event.Actor,
			RerunOfTaskID:          copyPtr(p.Spec.RerunOfTaskID),
			Resume:                 resume,
			CurrentStage:           current,
			State:                  state,
			Labels:                 labels,
			ModelDataUse:           copyPtr(p.ModelDataUse),
			EffectivePriorityClass: p.Spec.PriorityClass,
			CreatedAt:              in.Event.Ts,
			UpdatedAt:              in.Event.Ts,
		},
	}
	ev := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:  nil,
		To:    state,
		Cause: contract.StateCauseSubmitted,
	})
	if state != contract.TaskStateQueued {
		return Output{State: s, Derived: []Derived{ev}}, nil
	}
	return enterEntry(s, in, env, ids, ev)
}

func applyClaimed(s State, in Input, p contract.EventPayloadTaskClaimed, env Env, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	if s.Task.Record.State != contract.TaskStateQueued {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is not queued"), nil
	}
	expectedStage := env.Graph.EntryFor(s.Task.Record.Spec.Tier)
	if s.Task.Record.CurrentStage != nil {
		expectedStage = *s.Task.Record.CurrentStage
	}
	if p.Stage != expectedStage {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "claim stage does not match current_stage"), nil
	}
	stageDef, ok := env.Graph.Stage(p.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(p.Stage) + " not in graph")
	}
	if stageDef.Kind == contract.StageKindHuman {
		return Output{}, errors.New("task: human stage " + string(p.Stage) + " takes no run")
	}

	inputs := gateResumeInputs(s, p.Stage)
	from := s.Task.Record.State
	s.Task.Record.State = contract.TaskStateRunning
	s.Task.Record.CurrentStage = ptr(p.Stage)
	s.Task.Record.UpdatedAt = in.Event.Ts

	run, createdEv := newStageRun(&s, in, stageDef, inputs, nil, nil, ids)
	s.Runs = append(s.Runs, run)

	stateEv := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:  &from,
		To:    contract.TaskStateRunning,
		Cause: contract.StateCauseClaimed,
	})
	return Output{State: s, Derived: []Derived{stateEv, createdEv}}, nil
}

func applyCancelled(s State, in Input, _ contract.EventPayloadTaskCancelled, env Env, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	switch s.Task.Record.State {
	case contract.TaskStateDone, contract.TaskStateCancelled:
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is already terminal"), nil
	case contract.TaskStateBacklog, contract.TaskStateQueued:
		ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
		return Output{State: s, Derived: []Derived{ev}}, nil
	case contract.TaskStateBlocked:
		idx := findOpenGateIndex(s.Gates)
		if idx < 0 {
			return Output{}, errors.New("task: blocked task has no open gate")
		}
		g := &s.Gates[idx]
		g.State = contract.GateStateCancelled
		g.ClosedAt = ptr(in.Event.Ts)
		gateEv := makeDerived(in, ids, contract.EventKindGateClosed, nil, contract.EventPayloadGateClosed{
			GateID: g.ID,
			State:  contract.EventPayloadGateClosedStateCancelled,
		})
		taskEv := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
		return Output{State: s, Derived: []Derived{gateEv, taskEv}}, nil
	case contract.TaskStateRunning:
		return cancelRunningTask(s, in, env, ids)
	default:
		return Output{}, errors.New("task: unknown task state " + string(s.Task.Record.State))
	}
}

// Halt stops the task's active run for the emergency stop (pause 2): a starting run, of any kind, or a
// running interruptible one that has no stop recorded gets a stop_job with cause halted, through the stop
// path a cancel uses. A starting delivery must be stopped too: its start_job may still be pending and would
// push after the halt. in is the switch.set that turned the halt on, naming this task. A run that is waiting
// or already stopping is left as it is, and so is a running delivery: a push is never cut off.
func Halt(s State, in Input, env Env, ids IDSource) (Output, error) {
	s = cloneState(s)
	idx := findActiveRunIndex(s.Runs)
	if s.Task == nil || idx < 0 {
		return Output{State: s}, nil
	}
	cur := &s.Runs[idx]
	stoppable := cur.Record.State == contract.StageRunStateStarting ||
		(cur.Record.State == contract.StageRunStateRunning && graph.Interruptible(cur.Record.Kind))
	if cur.Record.StopCause != nil || !stoppable {
		return Output{State: s}, nil
	}
	cmd, err := makeStopJobCommand(in, cur.Record.ID, contract.StopCauseHalted, env.Config.Limits.StopGraceS, ids)
	if err != nil {
		return Output{}, err
	}
	cur.Record.State = contract.StageRunStateStopping
	cur.Record.StopCause = ptr(contract.StopCauseHalted)
	s.Task.Record.UpdatedAt = in.Event.Ts
	return Output{State: s, Commands: []Command{cmd}}, nil
}

func cancelRunningTask(s State, in Input, env Env, ids IDSource) (Output, error) {
	idx := findActiveRunIndex(s.Runs)
	if idx < 0 {
		return Output{}, errors.New("task: running task has no active run")
	}
	cur := &s.Runs[idx]
	alreadyCancelling := (cur.Record.StopCause != nil && *cur.Record.StopCause == contract.StopCauseCancel) ||
		(s.Task.Record.PendingIntent != nil && *s.Task.Record.PendingIntent == contract.PendingIntentCancel)
	if alreadyCancelling {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is already cancelling"), nil
	}
	switch cur.Record.State {
	case contract.StageRunStateWaiting:
		cur.Record.State = contract.StageRunStateStopped
		cur.Record.StopCause = ptr(contract.StopCauseCancel)
		cur.Record.EndedAt = ptr(in.Event.Ts)
		ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
		return Output{State: s, Derived: []Derived{ev}}, nil
	case contract.StageRunStateStarting:
		cmd, err := makeStopJobCommand(in, cur.Record.ID, contract.StopCauseCancel, env.Config.Limits.StopGraceS, ids)
		if err != nil {
			return Output{}, err
		}
		cur.Record.State = contract.StageRunStateStopping
		cur.Record.StopCause = ptr(contract.StopCauseCancel)
		s.Task.Record.UpdatedAt = in.Event.Ts
		return Output{State: s, Commands: []Command{cmd}}, nil
	case contract.StageRunStateRunning:
		if graph.Interruptible(cur.Record.Kind) {
			cmd, err := makeStopJobCommand(in, cur.Record.ID, contract.StopCauseCancel, env.Config.Limits.StopGraceS, ids)
			if err != nil {
				return Output{}, err
			}
			cur.Record.State = contract.StageRunStateStopping
			cur.Record.StopCause = ptr(contract.StopCauseCancel)
			s.Task.Record.UpdatedAt = in.Event.Ts
			return Output{State: s, Commands: []Command{cmd}}, nil
		}
		s.Task.Record.PendingIntent = ptr(contract.PendingIntentCancel)
		s.Task.Record.UpdatedAt = in.Event.Ts
		return Output{State: s}, nil
	case contract.StageRunStateStopping:
		if graph.Interruptible(cur.Record.Kind) {
			cur.Record.StopCause = ptr(contract.StopCauseCancel)
		} else {
			s.Task.Record.PendingIntent = ptr(contract.PendingIntentCancel)
		}
		s.Task.Record.UpdatedAt = in.Event.Ts
		return Output{State: s}, nil
	case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return Output{}, errors.New("task: active run is terminal")
	default:
		return Output{}, errors.New("task: unknown run state " + string(cur.Record.State))
	}
}

func applyGateAnswered(s State, in Input, inTS time.Time, p contract.EventPayloadGateAnswered, env Env, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	if isTerminalTask(s.Task.Record.State) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is terminal"), nil
	}
	gIdx := findGateIndex(s.Gates, p.GateID)
	if gIdx < 0 {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown gate"), nil
	}
	g := &s.Gates[gIdx]
	if g.State != contract.GateStateOpen {
		return reject(s, in, ids, contract.RejectReasonGateClosed, "gate is closed"), nil
	}
	opt, found := findGateOption(g.Options, p.Option)
	if !found {
		return reject(s, in, ids, contract.RejectReasonUnknownOption, "option not offered by gate"), nil
	}
	fixed, err := fixedGateOption(g.Kind, p.Option)
	if err != nil {
		return Output{}, err
	}
	hasExt := p.ExtendBudgetS != nil
	if fixed.NeedsExtendBudgetS != hasExt {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "extend_budget_s pairing mismatch for gate option"), nil
	}
	if hasExt && (*p.ExtendBudgetS < extendBudgetMinS || *p.ExtendBudgetS > extendBudgetMaxS) {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "extend_budget_s out of range"), nil
	}
	// A note records its reason, so it needs one whatever the table's row requires.
	if (fixed.NeedsReason || opt.Effect == contract.GateEffectNote) &&
		(p.Reason == nil || strings.TrimSpace(string(*p.Reason)) == "") {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "gate option needs a reason"), nil
	}
	allowed, err := actorAllowedForGate(in.Event.Actor, g, p.Option, inTS)
	if err != nil {
		return Output{}, err
	}
	if !allowed {
		return reject(s, in, ids, contract.RejectReasonNotAllowedActor, "actor not allowed for gate"), nil
	}
	if s.Task.Record.State != contract.TaskStateBlocked {
		return Output{}, errors.New("task: open gate exists on non-blocked task")
	}

	if opt.Effect == contract.GateEffectNote {
		// The gate stays open under the same id and nothing is derived: gate.answered itself is the log record.
		g.Notes = append(g.Notes, contract.Note{Actor: in.Event.Actor, Reason: *p.Reason, At: in.Event.Ts, EventID: in.Event.ID})
		s.Task.Record.UpdatedAt = in.Event.Ts
		return Output{State: s}, nil
	}

	g.State = contract.GateStateResolved
	g.ClosedAt = ptr(in.Event.Ts)
	g.Answer = &contract.Answer{
		Option:        p.Option,
		Actor:         in.Event.Actor,
		Reason:        copyPtr(p.Reason),
		ExtendBudgetS: copyPtr(p.ExtendBudgetS),
		AnsweredAt:    in.Event.Ts,
		EventID:       in.Event.ID,
	}
	gateEv := makeDerived(in, ids, contract.EventKindGateClosed, nil, contract.EventPayloadGateClosed{
		GateID:        g.ID,
		State:         contract.EventPayloadGateClosedStateResolved,
		Option:        ptr(p.Option),
		ByTimeout:     in.Event.Actor.Kind == contract.ActorKindSystem,
		AnswerEventID: ptr(in.Event.ID),
	})

	switch opt.Effect {
	case contract.GateEffectResume, contract.GateEffectRebaseResume, contract.GateEffectEdgeResume:
		stage := gateResumeStage(s, *g, env)
		if opt.Effect == contract.GateEffectEdgeResume {
			stage = edgeResumeStage(s, *g, stage, env)
		}
		from := s.Task.Record.State
		s.Task.EnqueueSeq = in.Event.Seq
		s.Task.Record.State = contract.TaskStateQueued
		s.Task.Record.CurrentStage = ptr(stage)
		s.Task.Record.UpdatedAt = in.Event.Ts
		taskEv := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
			From:   &from,
			To:     contract.TaskStateQueued,
			Cause:  contract.StateCauseGateResolved,
			GateID: ptr(g.ID),
		})
		return Output{State: s, Derived: []Derived{gateEv, taskEv}}, nil
	case contract.GateEffectCancel:
		taskEv := cancelTask(&s, in, contract.StateCauseGateResolved, ptr(g.ID), ids)
		return Output{State: s, Derived: []Derived{gateEv, taskEv}}, nil
	case contract.GateEffectAdvance:
		stage := gateResumeStage(s, *g, env)
		to, ok := env.Graph.Next(stage, contract.StageOutcome(p.Option))
		if !ok || to.End == nil {
			return Output{}, errors.New("task: no end edge for " + string(stage) + "/" + string(p.Option))
		}
		taskEv := endTask(&s, in, *to.End, nil, ids)
		return Output{State: s, Derived: []Derived{gateEv, taskEv}}, nil
	case contract.GateEffectNote:
		return Output{}, errors.New("task: a note leaves its gate open")
	default:
		return Output{}, errors.New("task: unknown gate effect " + string(opt.Effect))
	}
}

// fixedGateOption is the table row of kind's fixed option id, zero for an option the table does not fix.
func fixedGateOption(kind contract.GateKind, optionID contract.Key) (contract.GateKindOptionSpec, error) {
	spec, ok := gateKindTable(kind)
	if !ok {
		return contract.GateKindOptionSpec{}, errors.New("task: unknown gate kind " + string(kind))
	}
	for _, fo := range spec.FixedOptions {
		if fo.ID == optionID {
			return fo, nil
		}
	}
	return contract.GateKindOptionSpec{}, nil
}

func applyAdmitted(s State, in Input, inTS time.Time, p contract.EventPayloadStageRunAdmitted, env Env, ids IDSource) (Output, error) {
	if p.Route != nil {
		if err := validateRouteEnums(*p.Route); err != nil {
			return Output{}, err
		}
	}
	if s.Task == nil || in.Event.StageRunID == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown task or run"), nil
	}
	rIdx := findRunIndex(s.Runs, *in.Event.StageRunID)
	if rIdx < 0 {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown run"), nil
	}
	if isTerminalTask(s.Task.Record.State) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is terminal"), nil
	}
	r := &s.Runs[rIdx]
	if r.Record.State != contract.StageRunStateWaiting {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "run is not waiting"), nil
	}
	if r.Record.RetryAfter != nil {
		ra, err := parseUTC(*r.Record.RetryAfter)
		if err != nil {
			return Output{}, err
		}
		if inTS.Before(ra) {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "retry_after not yet reached"), nil
		}
	}
	// Validate pinned predecessor identity first so an inconsistent aggregate fails closed
	// with an error regardless of the proposed route.
	pinned, reqRoute, err := requiredRetryRoute(s, rIdx)
	if err != nil {
		return Output{}, err
	}
	stageDef, ok := env.Graph.Stage(r.Record.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(r.Record.Stage) + " not in graph")
	}
	switch r.Record.Kind {
	case contract.StageKindExecute, contract.StageKindDeliver, contract.StageKindCheck, contract.StageKindIntegrate:
	case contract.StageKindHuman:
		return Output{}, errors.New("task: a human stage has no run")
	default:
		return Output{}, errors.New("task: unknown stage kind " + string(r.Record.Kind))
	}
	if stageDef.Agent != nil {
		if p.Route == nil {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "stage requires route"), nil
		}
	} else if p.Route != nil {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "stage forbids route"), nil
	}
	wantRepo, leaseNeeded, err := requiredRepoLease(stageDef, s.Task.Record.Spec.Repos)
	if err != nil {
		return Output{}, err
	}
	switch {
	case leaseNeeded && (p.RepoLease == nil || p.RepoLease.RepoID != wantRepo):
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "stage requires its declared repo_lease"), nil
	case !leaseNeeded && p.RepoLease != nil:
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "stage forbids repo_lease"), nil
	}
	if pinned && !sameRouteIdentity(p.Route, atCatalogEffort(env.Models, reqRoute)) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "retry admission must keep predecessor route"), nil
	}
	if !validPlacement(p.Placement, r.Record.Kind, env.Config.Nodes) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "placement names no configured node, or the run is no check"), nil
	}

	if p.Batch != nil {
		if r.Record.Kind != contract.StageKindIntegrate || !slices.Contains(p.Batch.Runs, r.Record.ID) {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "batch does not hold the admitted integrate run"), nil
		}
		r.Batch = p.Batch.ID
	}

	var fencingToken *contract.Seq
	if p.RepoLease != nil {
		fencingToken = ptr(in.Event.Seq)
	}
	r.Record.State = contract.StageRunStateStarting
	r.Record.Route = copyPtr(p.Route)
	r.Record.RepoLeaseFencingToken = fencingToken
	s.Task.Record.UpdatedAt = in.Event.Ts

	cmd, err := makeStartJobCommand(in, s, rIdx, stageDef, p.RepoLease, p.Placement, env, ids)
	if err != nil {
		return Output{}, err
	}
	return Output{State: s, Commands: []Command{cmd}}, nil
}

// RequiredRepoLease names the repo whose lease stageDef's run holds, and whether it declares one
// at all: task_primary resolves against the task's own repos, config against the stage's named
// repo. A stage declaring no repo_lease reports ok=false.
func RequiredRepoLease(stageDef contract.WorkTypeStage, taskRepos []contract.TaskRepo) (contract.Key, bool, error) {
	return requiredRepoLease(stageDef, taskRepos)
}

func requiredRepoLease(stageDef contract.WorkTypeStage, taskRepos []contract.TaskRepo) (contract.Key, bool, error) {
	if stageDef.RepoLease == nil {
		return "", false, nil
	}
	switch stageDef.RepoLease.From {
	case contract.StageRepoLeaseFromConfig:
		if stageDef.RepoLease.RepoID == nil {
			return "", false, errors.New("task: stage " + string(stageDef.ID) + " repo_lease from config names no repo")
		}
		return *stageDef.RepoLease.RepoID, true, nil
	case contract.StageRepoLeaseFromTaskPrimary:
		for _, r := range taskRepos {
			if r.Kind == contract.RepoKindPrimary {
				return r.RepoID, true, nil
			}
		}
		return "", false, errors.New("task: stage " + string(stageDef.ID) + " leases the task's primary repo but the task has none")
	default:
		return "", false, errors.New("task: stage " + string(stageDef.ID) + " names unknown repo_lease.from " + string(stageDef.RepoLease.From))
	}
}

// RetryRoute returns the route a waiting execute run must keep, nil when it is not
// route-pinned, and an error when the pinning predecessor is inconsistent. The
// scheduler snapshot uses the same rule as admission.
func RetryRoute(s State, runID contract.UUID) (*contract.Route, error) {
	rIdx := findRunIndex(s.Runs, runID)
	if rIdx < 0 {
		return nil, errors.New("task: unknown run " + string(runID))
	}
	pinned, route, err := requiredRetryRoute(s, rIdx)
	if err != nil || !pinned {
		return nil, err
	}
	return copyPtr(route), nil
}

func requiredRetryRoute(s State, rIdx int) (pinned bool, route *contract.Route, err error) {
	cur := s.Runs[rIdx].Record
	if cur.ResumedFrom != nil {
		predIdx := findRunIndex(s.Runs, *cur.ResumedFrom)
		if predIdx < 0 {
			return true, nil, errors.New("task: resumed_from names unknown run " + string(*cur.ResumedFrom))
		}
		if cur.Kind != contract.StageKindExecute {
			return false, nil, nil
		}
		predRoute := s.Runs[predIdx].Record.Route
		if predRoute == nil {
			return true, nil, errors.New("task: resumed_from predecessor has nil route")
		}
		return true, predRoute, nil
	}
	if cur.Kind != contract.StageKindExecute {
		return false, nil, nil
	}
	// A waiting execute run carrying retry_after with no resumed_from
	// is a backoff retry and requires its immediately preceding attempt (attempt-1) to be present.
	if cur.RetryAfter != nil {
		if rIdx <= 0 {
			return true, nil, errors.New("task: backoff retry is missing its predecessor run")
		}
		prev := s.Runs[rIdx-1].Record
		if prev.Stage != cur.Stage || prev.Attempt != cur.Attempt-1 || prev.State != contract.StageRunStateFailed || prev.FailureClass == nil ||
			hasGateForRun(s.Gates, prev.ID) ||
			(*prev.FailureClass != contract.FailureClassLimit && *prev.FailureClass != contract.FailureClassTransient) {
			return true, nil, errors.New("task: backoff retry predecessor is missing or inconsistent")
		}
		if prev.Route == nil {
			return true, nil, errors.New("task: route-pinned retry predecessor has nil route")
		}
		return true, prev.Route, nil
	}
	if rIdx <= 0 {
		return false, nil, nil
	}
	prev := s.Runs[rIdx-1].Record
	if prev.Stage != cur.Stage || prev.Attempt != cur.Attempt-1 || prev.State != contract.StageRunStateFailed || prev.FailureClass == nil {
		return false, nil, nil
	}
	if hasGateForRun(s.Gates, prev.ID) {
		return false, nil, nil
	}
	// A limit that left another route to try is no pin: its retry starts fresh on the next route.
	if *prev.FailureClass == contract.FailureClassTransient {
		if prev.Route == nil {
			return true, nil, errors.New("task: route-pinned retry predecessor has nil route")
		}
		return true, prev.Route, nil
	}
	return false, nil, nil
}

// atCatalogEffort is the pinned route as it is admitted: at the effort the catalog in force lets its pair run.
func atCatalogEffort(models pricing.Catalog, route *contract.Route) *contract.Route {
	if route == nil {
		return nil
	}
	out := *route
	out.Effort = models.EffortFor(out.CLI, out.Model, out.Effort)
	return &out
}

func sameRouteIdentity(got, want *contract.Route) bool {
	if got == nil || want == nil {
		return false
	}
	return got.CLI == want.CLI &&
		got.Model == want.Model &&
		got.Effort == want.Effort &&
		got.AccountID == want.AccountID
}

func applyStarted(s State, in Input, p contract.EventPayloadStageRunStarted, ids IDSource) (Output, error) {
	if s.Task == nil || in.Event.StageRunID == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown task or run"), nil
	}
	rIdx := findRunIndex(s.Runs, *in.Event.StageRunID)
	if rIdx < 0 {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown run"), nil
	}
	if isTerminalTask(s.Task.Record.State) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is terminal"), nil
	}
	r := &s.Runs[rIdx]
	validState := r.Record.State == contract.StageRunStateStarting || r.Record.State == contract.StageRunStateStopping
	if !validState || r.Record.StartedAt != nil {
		return reject(s, in, ids, contract.RejectReasonStaleRun, "run does not accept stage_run.started"), nil
	}
	// Once a run has an observation or a recorded reference,
	// stage_run.started must name that same reservation.
	if known, ok := knownRunRef(r.Record); ok {
		if p.BrokerRef == nil || !sameRef(*p.BrokerRef, known) {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "started broker reference does not match the run's reservation"), nil
		}
	}

	if r.Record.State == contract.StageRunStateStarting {
		r.Record.State = contract.StageRunStateRunning
	}
	r.Record.StartedAt = ptr(in.Event.Ts)
	r.Record.Unit = ptr(p.Unit)
	r.Record.RunDir = ptr(p.RunDir)
	r.Record.WorkspacePath = copyPtr(p.WorkspacePath)
	r.Record.TempDir = copyPtr(p.TempDir)
	r.Record.BrokerRef = cloneRef(p.BrokerRef)
	r.Record.SessionID = copyPtr(p.SessionID)
	r.Record.CLIVersion = copyPtr(p.CLIVersion)
	r.Record.CLIVersionUntested = p.CLIVersionUntested
	r.Record.FaroBuild = copyPtr(p.FaroBuild)
	r.Record.PromptSHA256 = copyPtr(p.PromptSHA256)
	r.Record.AgentSkillsCommit = copyPtr(p.AgentSkillsCommit)
	s.Task.Record.UpdatedAt = in.Event.Ts
	return Output{State: s}, nil
}

// knownRunRef is the reference of the reservation a run is known to have.
func knownRunRef(rec contract.StageRunRecord) (contract.BrokerRef, bool) {
	if rec.BrokerRef != nil {
		return *rec.BrokerRef, true
	}
	if rec.Capacity != nil {
		return rec.Capacity.Ref, true
	}
	return nil, false
}

func reject(s State, in Input, ids IDSource, reason contract.RejectReason, detail string) Output {
	ev := makeDerived(in, ids, contract.EventKindEventRejected, nil, contract.EventPayloadEventRejected{
		RejectedKind: string(in.Event.Kind),
		ReasonCode:   reason,
		Detail:       ptr(contract.Label(detail)),
	})
	return Output{State: s, Derived: []Derived{ev}}
}

func makeDerived(in Input, ids IDSource, kind contract.EventKind, runID *contract.UUID, payload any) Derived {
	return Derived{
		Event: contract.EventRecord{
			Schema:        "faro.event.v1",
			ID:            ids.Next(),
			Seq:           0,
			Ts:            in.Event.Ts,
			Kind:          kind,
			TaskID:        copyPtr(in.Event.TaskID),
			StageRunID:    copyPtr(runID),
			Actor:         systemActor,
			CausationID:   ptr(in.Event.ID),
			CausationKind: ptr(contract.EventRecordCausationKindEvent),
		},
		Payload: payload,
	}
}

func makeStopJobCommand(in Input, runID contract.UUID, cause contract.StopCause, graceS int, ids IDSource) (Command, error) {
	if graceS < 1 {
		return Command{}, errors.New("task: stop_grace_s must be >= 1")
	}
	return Command{
		Record: contract.CommandRecord{
			Schema:        "faro.command.v1",
			ID:            ids.Next(),
			Seq:           0,
			Kind:          contract.CommandKindStopJob,
			CreatedAt:     in.Event.Ts,
			TaskID:        copyPtr(in.Event.TaskID),
			StageRunID:    ptr(runID),
			CausedByEvent: in.Event.ID,
		},
		Payload: contract.CommandPayloadStopJob{
			StageRunID: runID,
			Cause:      cause,
			GraceS:     graceS,
		},
	}, nil
}

func makeStartJobCommand(
	in Input,
	s State,
	rIdx int,
	stageDef contract.WorkTypeStage,
	repoLease *contract.EventPayloadStageRunAdmittedRepoLease,
	placement *contract.Key,
	env Env,
	ids IDSource,
) (Command, error) {
	taskRec := s.Task.Record
	run := s.Runs[rIdx].Record
	timeouts, err := startJobTimeouts(env, taskRec.Spec.Tier, run.Kind, extendedBudgetS(s, rIdx))
	if err != nil {
		return Command{}, err
	}
	if IsProbe(taskRec.Spec) {
		timeouts.WallS = min(timeouts.WallS, ProbeWallS)
	}
	// A check on the host never waits in the broker's queue: its whole need is granted at once or declined.
	if run.Kind == contract.StageKindCheck && placement != nil && *placement == node.Host {
		timeouts.GrantWaitS = ptr(0)
	}
	capacity, err := startJobCapacity(env, stageDef.Capacity, taskRec.Spec.Repos, placement)
	if err != nil {
		return Command{}, err
	}
	cmdID := ids.Next()
	runHex := hex32(run.ID)
	paths := contract.JobPaths{
		RunDir:    joinAbsPath(env.Config.Server.RunRoot, "runs/"+runHex),
		Workspace: joinAbsPath(env.Config.Server.WorkspaceRoot, runHex),
		TempRoot:  env.Config.Server.TempRoot,
	}

	var repos []contract.JobReposElem
	var wsKind contract.WorkspaceKind
	var spec contract.JobSpec
	var dev *contract.DevSpec

	switch run.Kind {
	case contract.StageKindExecute:
		repos, wsKind, spec, dev, err = buildExecuteJob(s, rIdx, stageDef, env, ids)
	case contract.StageKindDeliver:
		repos, wsKind, spec, err = buildDeliverJob(s, stageDef, repoLease, taskRec, env)
	case contract.StageKindCheck:
		repos, wsKind, spec, dev, err = buildCheckJob(s, rIdx, stageDef, env)
	case contract.StageKindIntegrate:
		repos, wsKind, spec, dev, err = buildIntegrateJob(s, rIdx, stageDef, env)
	case contract.StageKindHuman:
		err = errors.New("task: a human stage has no job")
	default:
		err = errors.New("task: unknown stage kind " + string(run.Kind))
	}
	if err != nil {
		return Command{}, err
	}

	paths.Workdir = workdirOf(env.Config, taskRec, wsKind)
	job := contract.Job{
		Schema:        "faro.job.v1",
		StageRunID:    run.ID,
		TaskID:        run.TaskID,
		Stage:         run.Stage,
		Kind:          run.Kind,
		Attempt:       run.Attempt,
		Interruptible: graph.Interruptible(run.Kind),
		FencingToken:  copyPtr(run.RepoLeaseFencingToken),
		Paths:         paths,
		Repos:         repos,
		WorkspaceKind: wsKind,
		Capacity:      capacity,
		Placement:     copyPtr(placement),
		Timeouts:      timeouts,
		Spec:          spec,
		Dev:           dev,
	}
	return Command{
		Record: contract.CommandRecord{
			Schema:        "faro.command.v1",
			ID:            cmdID,
			Seq:           0,
			Kind:          contract.CommandKindStartJob,
			CreatedAt:     in.Event.Ts,
			TaskID:        copyPtr(in.Event.TaskID),
			StageRunID:    ptr(run.ID),
			CausedByEvent: in.Event.ID,
		},
		Payload: contract.CommandPayloadStartJob{Job: job},
	}, nil
}

// checkWallMarginS is what a check run's wall budget adds to the longest [dev.check] timeout_s a repo
// contract may declare (contract.MaxCheckTimeoutS, its one owner) for the run's own start and teardown.
const (
	checkWallMarginS = 600
	checkWallBudgetS = contract.MaxCheckTimeoutS + checkWallMarginS
)

// startJobTimeouts resolves the job's timeouts from the configured limits, refusing any that could
// not bound a real wait. A run that executes the repo's check (a check stage's, the merged check too) holds for what the
// repo contract's check costs, which is the repo's to declare and never the task's size: its wall
// budget is the contract's largest timeout plus a margin whatever the tier, so no repo's check can
// outlast it. The tier bounds only the agent's turns (task 7548), and extendS, the seconds an extend_budget answer
// added for the run, lengthens that bound. The wait for a grant has a limit of its own, never part of the wall budget:
// here only an agent's run gets one, and a check on the host is bounded by its placement (makeStartJobCommand).
func startJobTimeouts(env Env, tier contract.Tier, kind contract.StageKind, extendS int) (contract.JobTimeouts, error) {
	wallS, err := wallBudgetForTier(env.Config.Limits.WallBudgetS, tier)
	if err != nil {
		return contract.JobTimeouts{}, err
	}
	wallS += extendS
	if kind == contract.StageKindCheck {
		wallS = checkWallBudgetS
	}
	timeouts := contract.JobTimeouts{
		WallS:      wallS,
		StallS:     env.Config.Limits.StallS,
		ExitGraceS: env.Config.Limits.ExitGraceS,
		StopGraceS: env.Config.Limits.StopGraceS,
		ResumeMinS: env.Config.Limits.ResumeMinS,
	}
	if wait := env.Config.Limits.GrantWaitS; kind == contract.StageKindExecute && wait > 0 {
		timeouts.GrantWaitS = &wait
	}
	if timeouts.WallS < 1 || timeouts.StallS < 1 || timeouts.ExitGraceS < 1 || timeouts.StopGraceS < 1 || timeouts.ResumeMinS < 1 {
		return contract.JobTimeouts{}, errors.New("task: start_job timeouts must all be >= 1")
	}
	return timeouts, nil
}

// validPlacement reports whether an admission's placement is one core may record: absent, or on a check run the
// host or a configured node.
func validPlacement(placement *contract.Key, kind contract.StageKind, nodes []contract.NodeRow) bool {
	if placement == nil {
		return true
	}
	if kind != contract.StageKindCheck {
		return false
	}
	return *placement == node.Host || slices.ContainsFunc(nodes, func(n contract.NodeRow) bool { return n.ID == *placement })
}

// startJobCapacity resolves a stage's declared capacity key into the job's whole need, config having already
// refused an unconfigured key at load. The container is sized by that need whatever the placement; a check placed
// on a node asks its broker for the remote-check row instead (Host).
func startJobCapacity(env Env, key contract.Key, taskRepos []contract.TaskRepo, placement *contract.Key) (contract.JobCapacity, error) {
	capRow, err := StageCapacity(env.Config, key, taskRepos)
	if err != nil {
		return contract.JobCapacity{}, err
	}
	out := contract.JobCapacity{Key: key, CPUTokens: capRow.CPUTokens, MemMiB: capRow.MemMiB}
	if placement != nil && *placement != node.Host {
		share, ok := env.Config.Capacity[node.RemoteCheckCapacity]
		if !ok {
			return contract.JobCapacity{}, errors.New("task: unknown capacity key " + node.RemoteCheckCapacity)
		}
		out.Host = &contract.JobCapacityHost{CPUTokens: share.CPUTokens, MemMiB: share.MemMiB}
	}
	return out, nil
}

// buildExecuteJob builds the repos, workspace kind, agent spec and (for an rw-main stage) the
// start job's dev block for an execute stage run.
func buildExecuteJob(
	s State, rIdx int, stageDef contract.WorkTypeStage, env Env, ids IDSource,
) ([]contract.JobReposElem, contract.WorkspaceKind, contract.JobSpec, *contract.DevSpec, error) {
	taskRec := s.Task.Record
	run := s.Runs[rIdx].Record
	if stageDef.Agent == nil {
		return nil, "", contract.JobSpec{}, nil, errors.New("task: execute stage " + string(stageDef.ID) + " has no agent sub-object")
	}
	repos, err := buildJobRepos(taskRec.Spec.Repos, env.Config.Repos)
	if err != nil {
		return nil, "", contract.JobSpec{}, nil, err
	}
	wsKind, hasWS := env.Graph.WorkspaceKind(stageDef.ID, len(taskRec.Spec.Repos))
	if !hasWS {
		return nil, "", contract.JobSpec{}, nil, errors.New("task: declaration forbids task repo count")
	}
	if run.Route == nil || run.Role == nil {
		return nil, "", contract.JobSpec{}, nil, errors.New("task: execute run missing route or role")
	}
	bridge, ok := env.Roles[string(*run.Role)]
	if !ok {
		return nil, "", contract.JobSpec{}, nil, unknownRole{string(*run.Role) + " at " + string(env.AgentSkillsCommit)}
	}
	tokenFile := lookupAccountTokenFile(env.Config.Routing.Accounts, run.Route.AccountID)
	imageRef := string(stageDef.Agent.Image)
	var dev *contract.DevSpec
	if stageDef.Agent.Image == graph.ReservedToolchainImageKey {
		if wsKind != contract.WorkspaceKindRwMain {
			return nil, "", contract.JobSpec{}, nil, errors.New("task: image repo-toolchain outside workspace rw-main")
		}
		harvest, err := buildDevHarvest(env.Config)
		if err != nil {
			return nil, "", contract.JobSpec{}, nil, err
		}
		dev = &contract.DevSpec{
			Images:               buildDevImages(env.Config.Images, agentImage),
			CheckArgv:            []string{},
			Protected:            []contract.RelPath{},
			ReadOnly:             []contract.RelPath{},
			Harvest:              harvest,
			ProtectedOutputs:     buildProtectedOutputs(s.Runs, stageDef.Agent.ProtectOutputsOf),
			WritesProtectedPaths: writesProtectedPathsPtr(stageDef.Agent.WritesProtectedPaths),
			GitRead:              buildDevGitRead(env.Config.Dev),
			Toolchains:           buildDevToolchains(env.Config.Images, env.Config.Server.CacheRoot),
			TestReturn:           testReturnOfJob(env.Graph, s.Gates, s.Runs, stageDef.ID),
		}
	} else {
		// A role's own image replaces the stage's declared one for the one work type that allows it, so a role
		// shared with another type keeps that type's image; isolation stays the stage's (config validates the key).
		imageKey := stageDef.Agent.Image
		if bridge.Image != nil && taskRec.WorkType.Name == contract.RoleImageWorkType {
			imageKey = *bridge.Image
		}
		imgRow, ok := env.Config.Images[string(imageKey)]
		if !ok {
			return nil, "", contract.JobSpec{}, nil, errors.New("task: unknown image key " + string(imageKey))
		}
		imageRef = agentImage(imgRow)
	}
	var reviewed, previous *contract.StageRunRecord
	var deltaBase *contract.GitSHA
	if len(repos) == 1 {
		switch wsKind {
		case contract.WorkspaceKindRwMain:
			repos[0].Checkout = rwMainCheckout(s, rIdx, stageDef)
		case contract.WorkspaceKindRoMain:
			if src := roMainOutput(s.Runs, stageDef.InputFrom, taskRec.Resume != nil); src != nil {
				repos[0].Checkout = &contract.JobReposElemCheckout{
					Commit: src.Output.Commit, FromRun: src.ID, DiffBase: diffBaseOf(s.Runs, src.Output.Commit),
				}
				reviewed = src
				previous, deltaBase = earlierRound(s.Runs[:rIdx], stageDef, taskRec.Resume != nil, &src.Output.Commit, repos[0].Checkout.DiffBase)
				repos[0].Checkout.DeltaBase = deltaBase
			}
		case contract.WorkspaceKindDir, contract.WorkspaceKindWorkdir, contract.WorkspaceKindRoMainSet:
			// None ever has exactly one repo (work-type.v2's checkRwPairing and the ro-main-set
			// workspace rule), so this switch never reaches them; listed only to stay exhaustive.
		}
	}
	inputs := withNoTests(buildAgentInputs(s, rIdx, stageDef.InputFrom, reviewed, returnDispute(env.Graph, s.Gates, s.Runs, stageDef.ID)),
		noTestsInput(env.Graph, s.Runs, stageDef.ID))
	if wsKind == contract.WorkspaceKindRoMain {
		inputs.TestWeakening = testWeakeningInput(s.Runs, stageDef.InputFrom)
		if previous != nil {
			inputs.PreviousReview = stageResultOf(previous)
		}
	}
	if dev != nil && wsKind == contract.WorkspaceKindRwMain && len(repos) == 1 {
		var from *contract.GitSHA
		if repos[0].Checkout != nil {
			from = diffBaseOf(s.Runs, repos[0].Checkout.Commit)
		}
		dev.Rebase = rebaseOf(inputs, repos[0].Checkout, from)
	}
	inputs.Context = contextOf(s.Runs[:rIdx], stageDef.ContextFrom)
	result, ok := env.Graph.Result(stageDef.ID)
	if !ok {
		return nil, "", contract.JobSpec{}, nil, errors.New("task: stage " + string(stageDef.ID) + " has no result schema")
	}
	servers := mcpServersOf(env, taskRec)
	spec := contract.JobSpec{
		Type: contract.JobSpecTypeAgent,
		Agent: &contract.AgentSpec{
			Route:     *run.Route,
			TokenFile: tokenFile,
			Session:   buildAgentSession(s, run, ids),
			Result: contract.AgentSpecResult{
				ID: result.ID, SHA256: result.SHA256, Schema: result.Schema, Wire: result.Wire,
				DecisionKeys: decisionKeysOf(env, stageDef.ID, result.RoutingKeys),
				OutputSchema: copyPtr(env.ClientOutputSchema),
			},
			OutputMode:        contract.OutputModeNative,
			Permissions:       slices.Clone(stageDef.Agent.Permissions),
			Role:              *run.Role,
			Image:             imageRef,
			Guidance:          stageDef.Agent.Guidance,
			AgentSkillsCommit: env.AgentSkillsCommit,
			WorkType:          taskRec.WorkType,
			Task: contract.AgentSpecTask{
				Seq:     taskRec.Seq,
				Title:   taskRec.Spec.Title,
				BriefMD: taskRec.Spec.BriefMD,
				// job.v1 requires an array; a nil slice would marshal as null.
				Acceptance: append([]contract.AcceptanceItem{}, taskRec.Spec.Acceptance...),
				Inputs:     slices.Clone(taskRec.Spec.Inputs),
			},
			McpServers: servers,
			McpHome:    mcpHomeOf(env.Config, run.Route.AccountID, servers),
			Inputs:     inputs,
			Outcomes:   resolveOutcomes(env.Graph, stageDef, s.Runs),

			DecisionAutoDefault: ptr(env.Graph.DecisionAutoDefault()),
		},
	}
	return repos, wsKind, spec, dev, nil
}

// mcpServersOf is the job's view of the servers the task names, each as its credential source says a session
// reaches it: never a token's value. Nil when the task names none, so the job's member is absent.
func mcpServersOf(env Env, rec contract.TaskRecord) []contract.AgentSpecMcpServersElem {
	var out []contract.AgentSpecMcpServersElem
	for _, s := range rec.Spec.Mcp {
		// Intake, reload and start keep every named entry in the registry; a server missing here has no url and
		// fails the job rather than running without it.
		server := contract.AgentSpecMcpServersElem{Name: s.Name}
		if entry, ok := env.MCP.Lookup(s.Name); ok {
			session := mcp.Session{Given: s, TokenFile: MCPTokenFile(env.Config.Server.RunRoot, rec.ID, s.Name)}
			server = env.MCP.Source(entry).Access(entry, session)
		}
		out = append(out, server)
	}
	return out
}

// mcpHomeOf is the account's mcp_home when a server uses the account's own sign-in, else nil.
func mcpHomeOf(cfg contract.Config, account contract.Key, servers []contract.AgentSpecMcpServersElem) *contract.AbsPath {
	if !slices.ContainsFunc(servers, func(s contract.AgentSpecMcpServersElem) bool { return s.AccountLogin }) {
		return nil
	}
	if i := slices.IndexFunc(cfg.Routing.Accounts, func(a contract.Account) bool { return a.ID == account }); i >= 0 {
		return copyPtr(cfg.Routing.Accounts[i].McpHome)
	}
	return nil
}

// decisionKeysOf is stage's own routing keys, among keys, whose edge opens a decision gate: the
// worker checks the envelope's question against exactly these (job.v1 agent_spec.result's own
// doc), since it has no graph of its own to ask.
func decisionKeysOf(env Env, stage contract.Key, keys []contract.StageOutcome) []contract.StageOutcome {
	// Never nil: a stage with no decision edge still gets the empty array, distinct from the
	// field's own absence on a job built before it existed.
	out := []contract.StageOutcome{}
	for _, key := range keys {
		if to, ok := env.Graph.Next(stage, key); ok && to.Gate != nil && *to.Gate == contract.GateKindDecision {
			out = append(out, key)
		}
	}
	return out
}

// buildDeliverJob builds the repos, workspace kind and deliver spec for a deliver stage run.
func buildDeliverJob(
	s State, stageDef contract.WorkTypeStage, repoLease *contract.EventPayloadStageRunAdmittedRepoLease,
	taskRec contract.TaskRecord, env Env,
) ([]contract.JobReposElem, contract.WorkspaceKind, contract.JobSpec, error) {
	if stageDef.Deliver == nil {
		return nil, "", contract.JobSpec{}, errors.New("task: deliver stage " + string(stageDef.ID) + " has no deliver sub-object")
	}
	targetRepo, leaseNeeded, err := requiredRepoLease(stageDef, taskRec.Spec.Repos)
	if err != nil {
		return nil, "", contract.JobSpec{}, err
	}
	if !leaseNeeded {
		return nil, "", contract.JobSpec{}, errors.New("task: deliver stage " + string(stageDef.ID) + " declares no repo_lease")
	}
	if repoLease != nil {
		targetRepo = repoLease.RepoID
	}
	repos, err := buildJobRepos([]contract.TaskRepo{{RepoID: targetRepo, Kind: contract.RepoKindPrimary}}, env.Config.Repos)
	if err != nil {
		return nil, "", contract.JobSpec{}, err
	}
	deliver, err := buildDeliverSpec(s, stageDef.Deliver.Target, targetRepo, stageDef.InputFrom, env)
	if err != nil {
		return nil, "", contract.JobSpec{}, err
	}
	return repos, contract.WorkspaceKindDir, contract.JobSpec{Type: contract.JobSpecTypeDeliver, Deliver: deliver}, nil
}

// buildCheckJob builds the repos, workspace kind, check spec and dev block of a check stage run
// (work-types-and-roles: "The check stage"): workspace rw-main, always, with the newest succeeded
// input_from run's output as its checkout, and dev filled the same way an rw-main agent job's is,
// by the reserved toolchain key or the stage's own declared image.
func buildCheckJob(
	s State, rIdx int, stageDef contract.WorkTypeStage, env Env,
) ([]contract.JobReposElem, contract.WorkspaceKind, contract.JobSpec, *contract.DevSpec, error) {
	taskRec := s.Task.Record
	if stageDef.Check == nil {
		return nil, "", contract.JobSpec{}, nil, errors.New("task: check stage " + string(stageDef.ID) + " has no check sub-object")
	}
	repos, err := buildJobRepos(taskRec.Spec.Repos, env.Config.Repos)
	if err != nil {
		return nil, "", contract.JobSpec{}, nil, err
	}
	imageRef, dev, err := buildCheckToolchain(stageDef.Check.Image, env)
	if err != nil {
		return nil, "", contract.JobSpec{}, nil, err
	}
	if len(repos) == 1 {
		// A merged check reads its batch's tip, which latestOutputAmong skips when other tasks' changes are in it.
		if src := latestTreeAmong(s.Runs, stageDef.InputFrom); src != nil {
			repos[0].Checkout = &contract.JobReposElemCheckout{Commit: src.Output.Commit, FromRun: src.ID}
			if rebasingCheck(s, rIdx) {
				repos[0].Checkout.Rebase = ptr(true)
				repos[0].Checkout.DiffBase = diffBaseOf(s.Runs, src.Output.Commit)
			}
		} else {
			repos[0].Checkout = resumeCheckout(taskRec)
		}
	}
	spec := contract.JobSpec{Type: contract.JobSpecTypeCheck, Check: &contract.CheckSpec{Image: imageRef, Env: []contract.CheckSpecEnvElem{}}}
	return repos, contract.WorkspaceKindRwMain, spec, dev, nil
}

// buildCheckToolchain is the image reference and dev block a check run builds: the reserved toolchain key, or the
// stage's own declared image, with dev filled the way an rw-main agent job's is.
func buildCheckToolchain(image contract.Key, env Env) (string, *contract.DevSpec, error) {
	imageRef := string(image)
	if image != graph.ReservedToolchainImageKey {
		imgRow, ok := env.Config.Images[string(image)]
		if !ok {
			return "", nil, errors.New("task: unknown image key " + string(image))
		}
		imageRef = checkImage(imgRow)
	}
	dev, err := buildDevSpec(env, checkImage)
	if err != nil {
		return "", nil, err
	}
	if image != graph.ReservedToolchainImageKey {
		dev.Toolchain = &image
	}
	return imageRef, dev, nil
}

// buildDevSpec is the dev block a check run and an integrate run share, filled the way an rw-main agent job's is,
// with each row's image as imageOf picks it for that run.
func buildDevSpec(env Env, imageOf func(contract.ImageRow) string) (*contract.DevSpec, error) {
	harvest, err := buildDevHarvest(env.Config)
	if err != nil {
		return nil, err
	}
	return &contract.DevSpec{
		Images: buildDevImages(env.Config.Images, imageOf), CheckArgv: []string{},
		Protected: []contract.RelPath{}, ReadOnly: []contract.RelPath{}, Harvest: harvest,
		GitRead:    buildDevGitRead(env.Config.Dev),
		Toolchains: buildDevToolchains(env.Config.Images, env.Config.Server.CacheRoot),
	}, nil
}

// rebasingCheck reports whether the run at rIdx descends, through ladder retries that opened no gate, from a
// failure gate answered with a rebase_resume option: a retry of a rebasing check keeps rebasing.
func rebasingCheck(s State, rIdx int) bool {
	stage := s.Runs[rIdx].Record.Stage
	for j := rIdx; ; {
		p := beforeNoOutcome(s.Runs, j)
		if p < 0 || s.Runs[p].Record.Stage != stage {
			return false
		}
		for _, g := range s.Gates {
			if g.State != contract.GateStateResolved || g.Answer == nil || g.StageRunID == nil || *g.StageRunID != s.Runs[p].Record.ID {
				continue
			}
			for _, o := range g.Options {
				if o.ID == g.Answer.Option {
					return o.Effect == contract.GateEffectRebaseResume
				}
			}
			return false
		}
		j = p
	}
}

// MCPTokenDir is the directory holding the bearer-token files of a task's MCP servers: intake writes them and
// removes the directory when the task ends, and the job names each file (agent_spec.mcp_servers token_file).
func MCPTokenDir(runRoot contract.AbsPath, id contract.UUID) contract.AbsPath {
	return joinAbsPath(runRoot, "mcp/"+hex32(id))
}

// MCPTokenFile is the token file of the task's MCP server name; a server name holds no '/'.
func MCPTokenFile(runRoot contract.AbsPath, id contract.UUID, name contract.McpServerName) contract.AbsPath {
	return joinAbsPath(MCPTokenDir(runRoot, id), string(name))
}

func hex32(id contract.UUID) string {
	return strings.ReplaceAll(string(id), "-", "")
}

func joinAbsPath(root contract.AbsPath, suffix string) contract.AbsPath {
	base := strings.TrimRight(string(root), "/")
	if base == "" {
		return contract.AbsPath("/" + suffix)
	}
	return contract.AbsPath(base + "/" + suffix)
}

func buildJobRepos(taskRepos []contract.TaskRepo, cfgRepos []contract.ConfigReposElem) ([]contract.JobReposElem, error) {
	out := make([]contract.JobReposElem, 0, len(taskRepos))
	for _, tr := range taskRepos {
		var found *contract.ConfigReposElem
		for j := range cfgRepos {
			if cfgRepos[j].ID == tr.RepoID {
				found = &cfgRepos[j]
				break
			}
		}
		if found == nil {
			return nil, errors.New("task: repo " + string(tr.RepoID) + " not in config")
		}
		out = append(out, contract.JobReposElem{
			RepoID:     found.ID,
			Kind:       tr.Kind,
			ClonePath:  found.Path,
			MainBranch: found.MainBranch,
			LivePath:   copyPtr(found.LivePath),
			BaseBranch: copyPtr(tr.BaseBranch),
		})
	}
	return out, nil
}

// lookupAccountTokenFile resolves the configured token file path for accountID.
// Account existence is enforced by the config and queue boundary;
// unknown account IDs remain permissive here for existing core fixtures.
func lookupAccountTokenFile(accounts []contract.Account, accountID contract.Key) contract.AbsPath {
	for _, acct := range accounts {
		if acct.ID == accountID {
			return acct.TokenFile
		}
	}
	return ""
}

// buildAgentSession resumes the session its predecessor's runner confirmed.
// Without one the run starts a new session under a launch hint of faro's.
func buildAgentSession(s State, run contract.StageRunRecord, ids IDSource) contract.AgentSpecSession {
	if run.ResumedFrom != nil {
		if idx := findRunIndex(s.Runs, *run.ResumedFrom); idx >= 0 {
			if sid := s.Runs[idx].Record.SessionID; sid != nil && *sid != "" {
				return contract.AgentSpecSession{
					Mode:                 contract.AgentSpecSessionModeResume,
					SessionID:            *sid,
					PreviousTotalCostUSD: committedTotal(s.Runs, *sid),
				}
			}
		}
	}
	return contract.AgentSpecSession{
		Mode:      contract.AgentSpecSessionModeNew,
		SessionID: string(ids.Next()),
	}
}

// committedTotal is where a session's cumulative cost stands in the records: at
// the greatest total recorded for it (a lower report is evidence, never a new
// baseline), or at zero while a session whose first process
// is recorded has none. A process that left no total is passed over, so what it
// spent is part of the next change and is neither lost nor counted twice. It is
// nil when the records do not say.
func committedTotal(runs []Run, session string) *contract.Decimal {
	var total *contract.Decimal
	first := true
	for _, run := range runs {
		for _, inv := range run.Record.Invocations {
			if inv.SessionID == nil || *inv.SessionID != session {
				continue
			}
			if first && inv.Kind == contract.InvocationKindInitial {
				total = ptr(contract.Decimal("0"))
			}
			first = false
			if inv.ReportedTotalCostUSD != nil && !lowerTotal(*inv.ReportedTotalCostUSD, total) {
				total = inv.ReportedTotalCostUSD
			}
		}
	}
	return copyPtr(total)
}

// lowerTotal reports that report is below the known total; an unreadable one is
// not, so the records keep deciding as they did.
func lowerTotal(report contract.Decimal, known *contract.Decimal) bool {
	if known == nil {
		return false
	}
	a, okA := magnitude(string(report))
	b, okB := magnitude(string(*known))
	return okA && okB && a.less(b)
}

// size is a non-negative decimal as its significant digits and the power of ten
// of the first: no integer arithmetic, so no package the pure core may not use.
type size struct {
	digits string
	point  int
}

// magnitude reads a cost literal the records hold: digits, an optional fraction
// and an optional exponent.
func magnitude(literal string) (size, bool) {
	mantissa, exponent, hasExponent := strings.Cut(strings.ToLower(literal), "e")
	exp := 0
	if hasExponent {
		n, err := strconv.Atoi(exponent)
		if err != nil {
			return size{}, false
		}
		exp = n
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := whole + fraction
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return size{}, false
	}
	trimmed := strings.TrimLeft(digits, "0")
	if trimmed == "" {
		return size{}, true
	}
	lead := len(digits) - len(trimmed)
	return size{digits: strings.TrimRight(trimmed, "0"), point: exp + len(whole) - lead}, true
}

func (a size) less(b size) bool {
	switch {
	case a.digits == "" || b.digits == "":
		return a.digits == "" && b.digits != ""
	case a.point != b.point:
		return a.point < b.point
	}
	return a.digits < b.digits
}

// latestSucceededAmong is the newest succeeded run of a stage inputFrom lists, else nil: the one
// selection rule input_from serves for both an agent stage's stage_result and a deliver stage's
// source.
func latestSucceededAmong(runs []Run, inputFrom []contract.Key) *contract.StageRunRecord {
	if len(inputFrom) == 0 {
		return nil
	}
	for i := len(runs) - 1; i >= 0; i-- {
		rec := &runs[i].Record
		if !slices.Contains(inputFrom, rec.Stage) {
			continue
		}
		if rec.State == contract.StageRunStateSucceeded && rec.ResultSchema != nil && rec.RoutingKey != nil && rec.Result != nil {
			return rec
		}
	}
	return nil
}

// rwMainCheckout is the checkout of a writable-tree run: the stopped run's partial (continuationOf), else the newest
// output of the stage's inputs, else a resumed task's commit.
func rwMainCheckout(s State, rIdx int, stageDef contract.WorkTypeStage) *contract.JobReposElemCheckout {
	if c := continuationOf(s.Runs[:rIdx], s.Gates, stageDef.ID); c != nil {
		return c
	}
	if src := latestOutputAmong(s.Runs, stageDef.InputFrom); src != nil {
		return &contract.JobReposElemCheckout{Commit: src.Output.Commit, FromRun: src.ID}
	}
	return resumeCheckout(s.Task.Record)
}

// latestOutputAmong is latestSucceededAmong's counterpart for an rw-main checkout: the newest
// succeeded run of a stage inputFrom lists that recorded the task's own change, skipping any newer
// succeeded run of that stage which recorded none, and an integrate tip other tasks' changes are in.
func latestOutputAmong(runs []Run, inputFrom []contract.Key) *contract.StageRunRecord {
	return latestTreeAmong(slices.DeleteFunc(slices.Clone(runs), func(r Run) bool { return sharedTip(r.Record) }), inputFrom)
}

// latestTreeAmong is the newest succeeded run of a stage inputFrom lists that recorded any output.
func latestTreeAmong(runs []Run, inputFrom []contract.Key) *contract.StageRunRecord {
	if len(inputFrom) == 0 {
		return nil
	}
	for i := len(runs) - 1; i >= 0; i-- {
		rec := &runs[i].Record
		if !slices.Contains(inputFrom, rec.Stage) {
			continue
		}
		if rec.State == contract.StageRunStateSucceeded && rec.Output != nil {
			return rec
		}
	}
	return nil
}

// agentImage is the image an agent container on row runs, and checkImage the one a check container does: the same
// toolchain built without the agent CLIs, when the row has one.
func agentImage(row contract.ImageRow) string { return row.Ref }

func checkImage(row contract.ImageRow) string {
	if row.CheckRef != nil {
		return *row.CheckRef
	}
	return row.Ref
}

// buildDevImages copies every configured [images.<key>] row's image by key, as imageOf picks it, into the start job,
// since the worker reads no config: Prepare resolves the repo contract's toolchain key through it.
func buildDevImages(images contract.ConfigImages, imageOf func(contract.ImageRow) string) contract.DevSpecImages {
	out := make(contract.DevSpecImages, len(images))
	for key, row := range images {
		out[key] = imageOf(row)
	}
	return out
}

// buildDevHarvest copies config's [harvest] limits, free-space floor and [git].author into the
// start job: config.Load already refuses an active rw stage's config without either and applies
// [harvest]'s defaults, so core never defaults or invents a value of its own.
func buildDevHarvest(cfg contract.Config) (contract.HarvestSpec, error) {
	if cfg.Harvest == nil {
		return contract.HarvestSpec{}, errors.New("task: config carries no [harvest] for an active rw stage")
	}
	if cfg.Git == nil || cfg.Git.Author == nil {
		return contract.HarvestSpec{}, errors.New("task: config carries no [git].author for an active rw stage")
	}
	h := cfg.Harvest
	return contract.HarvestSpec{
		Author:          *cfg.Git.Author,
		MaxChangedFiles: h.MaxChangedFiles, MaxChangedBytes: h.MaxChangedBytes,
		MaxFileBytes: h.MaxFileBytes, MinFreeMiB: h.MinFreeMiB,
	}, nil
}

// withNoTests sets the test author's no_tests reasons on inputs.
func withNoTests(inputs contract.AgentSpecInputs, nt *contract.NoTests) contract.AgentSpecInputs {
	inputs.NoTests = nt
	return inputs
}

// buildAgentInputs is the run's inputs: the owner's answer or the previous failure, and the newest result of an
// input_from stage. dispute, when set, is the implementer result an author answering a test return must see: it is
// the input itself, or, after the author's own question, its newest result (the question and option labels the
// owner's answer refers to) carrying the dispute's test_wrong member alongside. reviewed, when set, is the run whose
// output the job checks out: its result is the input, whatever output-less run of the stage came after it.
func buildAgentInputs(s State, rIdx int, inputFrom []contract.Key, reviewed, dispute *contract.StageRunRecord) contract.AgentSpecInputs {
	var inputs contract.AgentSpecInputs
	cur := s.Runs[rIdx].Record
	if rIdx > 0 {
		// The owner's answer outlives a halt and the failed retries of the run it went to; the failure that
		// opened the gate is not repeated as previous_failure, but a ladder retry's own failure is.
		g, answered := inheritedGate(s, rIdx, cur.Stage)
		if g != nil {
			inputs.GateAnswer = &contract.AgentSpecInputsGateAnswer{
				Option: g.Answer.Option,
				Reason: copyPtr(g.Answer.Reason),
			}
			inputs.ExtendBudgetS = copyPtr(g.Answer.ExtendBudgetS)
			inputs.SecretFindings = slices.Clone(g.Context.SecretFindings)
		}
		prev := s.Runs[rIdx-1].Record
		if (g == nil || answered != rIdx-1) && prev.Stage == cur.Stage && prev.FailureClass != nil {
			inputs.PreviousFailure = copyPtr(prev.FailureClass)
			if agentCorrectable(*prev.FailureClass) {
				inputs.PreviousFailureDetail = copyPtr(prev.FailureDetail)
			}
		}
	}
	src := latestSucceededAmong(s.Runs, inputFrom)
	if reviewed != nil && reviewed.ResultSchema != nil && reviewed.RoutingKey != nil && reviewed.Result != nil {
		// A later output-less run of the same stage (a recheck) must not replace the result of the run whose
		// tree this stage reads: that run's summary is what explains the tree.
		src = reviewed
	}
	var disputed any
	if dispute != nil {
		if src == nil || src.ID == dispute.ID {
			src = dispute
		} else {
			disputed = (*dispute.Result)["test_wrong"]
		}
	}
	if src != nil {
		inputs.StageResult = stageResultOf(src)
		if disputed != nil {
			inputs.StageResult.Body["test_wrong"] = disputed
		}
	}
	return inputs
}

// contextOf is the inputs.context of a job whose stage lists from in context_from: the stored result of the newest
// succeeded run of each listed stage that has one, among the runs before the job's own, in the listed order.
func contextOf(runs []Run, from []contract.Key) []contract.StageResult {
	var out []contract.StageResult
	for _, stage := range from {
		if src := latestSucceededAmong(runs, []contract.Key{stage}); src != nil {
			out = append(out, *stageResultOf(src))
		}
	}
	return out
}

// stageResultOf is the stage_result input a run's stored result becomes.
func stageResultOf(src *contract.StageRunRecord) *contract.StageResult {
	return &contract.StageResult{
		Stage: src.Stage, StageRunID: src.ID, Schema: *src.ResultSchema, RoutingKey: *src.RoutingKey,
		Body: contract.StageResultBody(cloneMap(map[string]any(*src.Result))),
	}
}

// buildDeliverSpec builds the generic deliver job spec: the stored result of the newest succeeded
// run of a stage inputFrom lists, copied verbatim, for target's adapter to put at repoID.
func buildDeliverSpec(s State, target, repoID contract.Key, inputFrom []contract.Key, env Env) (*contract.DeliverSpec, error) {
	srcRun := latestSucceededAmong(s.Runs, inputFrom)
	if srcRun == nil {
		return nil, errors.New("task: deliver stage missing a succeeded input_from result")
	}
	remote, err := repoRemote(env.Config.Repos, repoID)
	if err != nil {
		return nil, err
	}
	createdTS, err := parseUTC(s.Task.Record.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &contract.DeliverSpec{
		Target:           target,
		RepoID:           repoID,
		Remote:           remote,
		SourceStageRunID: srcRun.ID,
		Result: contract.DeliverSpecResult{
			Schema:     *srcRun.ResultSchema,
			RoutingKey: *srcRun.RoutingKey,
			Body:       contract.DeliverSpecResultBody(cloneMap(map[string]any(*srcRun.Result))),
		},
		DeliveryDir: joinAbsPath(env.Config.Server.RunRoot, "deliveries/"+hex32(s.Task.Record.ID)),
		TaskID:      s.Task.Record.ID,
		TaskSeq:     s.Task.Record.Seq,
		Title:       s.Task.Record.Spec.Title,
		Created:     formatUTC(createdTS),
	}, nil
}

// repoRemote is the registry's declared remote of repoID (ADR 0031): the
// unit payload reads no config.
func repoRemote(cfgRepos []contract.ConfigReposElem, repoID contract.Key) (string, error) {
	for _, r := range cfgRepos {
		if r.ID == repoID {
			return r.Remote, nil
		}
	}
	return "", errors.New("task: repo " + string(repoID) + " not in config")
}

// extendedBudgetS is the seconds an extend_budget answer added to the wall budget of the execute run at rIdx: the
// extension its inherited answer carries, the same one its inputs hand the agent (buildAgentInputs).
func extendedBudgetS(s State, rIdx int) int {
	if s.Runs[rIdx].Record.Kind != contract.StageKindExecute {
		return 0
	}
	g, _ := inheritedGate(s, rIdx, s.Runs[rIdx].Record.Stage)
	if g == nil || g.Answer == nil || g.Answer.ExtendBudgetS == nil {
		return 0
	}
	return *g.Answer.ExtendBudgetS
}

func wallBudgetForTier(b contract.ConfigLimitsWallBudgetS, tier contract.Tier) (int, error) {
	switch tier {
	case contract.TierS:
		return b.S, nil
	case contract.TierM:
		return b.M, nil
	case contract.TierL:
		return b.L, nil
	default:
		return 0, errors.New("task: unknown tier " + string(tier))
	}
}

func newStageRun(
	s *State,
	in Input,
	stageDef contract.WorkTypeStage,
	inputs contract.EventPayloadStageRunCreatedInputs,
	retryAfter *contract.Timestamp,
	resumedFrom *contract.UUID,
	ids IDSource,
) (Run, Derived) {
	runID := ids.Next()
	attempt := nextAttempt(s.Runs, stageDef.ID)
	role := resolveStageRole(stageDef, s.Task.Record.Spec.Role)
	run := Run{
		Batch: repeatedBatch(s.Runs, stageDef.ID),
		Record: contract.StageRunRecord{
			ID:          runID,
			TaskID:      s.Task.Record.ID,
			Stage:       stageDef.ID,
			Kind:        stageDef.Kind,
			Attempt:     attempt,
			State:       contract.StageRunStateWaiting,
			Role:        role,
			RetryAfter:  copyPtr(retryAfter),
			ResumedFrom: copyPtr(resumedFrom),
			CreatedAt:   in.Event.Ts,
			Invocations: []contract.Invocation{},
		},
	}
	ev := makeDerived(in, ids, contract.EventKindStageRunCreated, &runID, contract.EventPayloadStageRunCreated{
		Stage:       stageDef.ID,
		Kind:        stageDef.Kind,
		Attempt:     attempt,
		Inputs:      inputs,
		RetryAfter:  copyPtr(retryAfter),
		ResumedFrom: copyPtr(resumedFrom),
	})
	return run, ev
}

// repeatedBatch is the batch a new run of stage stays in: that of the run it repeats after it failed or stopped.
func repeatedBatch(runs []Run, stage contract.Key) contract.UUID {
	if len(runs) == 0 {
		return ""
	}
	prev := runs[len(runs)-1]
	if prev.Record.Stage != stage ||
		(prev.Record.State != contract.StageRunStateFailed && prev.Record.State != contract.StageRunStateStopped) {
		return ""
	}
	return prev.Batch
}

func resolveStageRole(stageDef contract.WorkTypeStage, taskRole *contract.Key) *contract.Key {
	if stageDef.Agent == nil {
		return nil
	}
	if stageDef.Agent.RoleOverride && taskRole != nil {
		return copyPtr(taskRole)
	}
	return ptr(stageDef.Agent.Role)
}

func cancelTask(s *State, in Input, cause contract.StateCause, gateID *contract.UUID, ids IDSource) Derived {
	from := s.Task.Record.State
	outcome := &contract.Outcome{
		Code:   contract.OutcomeCodeCancelled,
		GateID: copyPtr(gateID),
	}
	s.Task.Record.State = contract.TaskStateCancelled
	s.Task.Record.PendingIntent = nil
	s.Task.Record.Outcome = outcome
	s.Task.Record.ClosedAt = ptr(in.Event.Ts)
	s.Task.Record.UpdatedAt = in.Event.Ts
	return makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:    &from,
		To:      contract.TaskStateCancelled,
		Cause:   cause,
		GateID:  copyPtr(gateID),
		Outcome: cloneOutcome(outcome),
	})
}

// noOutcome reports a run that ended stopped by a halt (INV-14) or by a not_placed stop (a declined check): no
// outcome of its own, so it is transparent to what the next run of the stage inherits (the owner's gate answer, the
// previous failure) and to a failure streak.
func noOutcome(rec contract.StageRunRecord) bool {
	return rec.State == contract.StageRunStateStopped && rec.StopCause != nil &&
		(*rec.StopCause == contract.StopCauseHalted || *rec.StopCause == contract.StopCauseNotPlaced)
}

// beforeNoOutcome is the index of the newest run before runs[end] that is not noOutcome, or -1.
func beforeNoOutcome(runs []Run, end int) int {
	i := end - 1
	for i >= 0 && noOutcome(runs[i].Record) {
		i--
	}
	return i
}

// inheritedGate is the resolved gate whose answer the run of stage created at index end inherits, and the index
// of the run it was answered for. It walks back over halted and not_placed stops and over failed runs of the same
// stage that opened no gate (ladder retries); any other run ends the walk without an answer.
func inheritedGate(s State, end int, stage contract.Key) (*contract.GateRecord, int) {
	for p := beforeNoOutcome(s.Runs, end); p >= 0; p = beforeNoOutcome(s.Runs, p) {
		rec := s.Runs[p].Record
		if rec.Stage != stage {
			return nil, -1
		}
		opened := false
		for i := len(s.Gates) - 1; i >= 0; i-- {
			if g := s.Gates[i]; g.StageRunID != nil && *g.StageRunID == rec.ID {
				opened = true
				if inheritsAnswer(g, rec.ID) {
					return &g, p
				}
			}
		}
		if opened || rec.State != contract.StageRunStateFailed {
			return nil, -1
		}
	}
	return nil, -1
}

// gateResumeInputs is the owner's answer the run of stage inherits. An answer to a gate of another stage's run
// is not its input, and one more traversal of an edge hands the target a fresh start (buildAgentInputs agrees).
func gateResumeInputs(s State, stage contract.Key) contract.EventPayloadStageRunCreatedInputs {
	g, _ := inheritedGate(s, len(s.Runs), stage)
	if g == nil {
		return contract.EventPayloadStageRunCreatedInputs{}
	}
	return contract.EventPayloadStageRunCreatedInputs{
		GateAnswer: &contract.EventPayloadStageRunCreatedInputsGateAnswer{
			Option: g.Answer.Option,
			Reason: copyPtr(g.Answer.Reason),
		},
		ExtendBudgetS: copyPtr(g.Answer.ExtendBudgetS),
	}
}

// inheritsAnswer is whether g was answered for run and the answer is one the next run of the same stage reads:
// not one more traversal of an edge, which queues the edge's target.
func inheritsAnswer(g contract.GateRecord, run contract.UUID) bool {
	if g.State != contract.GateStateResolved || g.Answer == nil || g.StageRunID == nil || *g.StageRunID != run {
		return false
	}
	o, ok := findGateOption(g.Options, g.Answer.Option)
	return !ok || o.Effect != contract.GateEffectEdgeResume
}

func gateResumeStage(s State, g contract.GateRecord, env Env) contract.Key {
	if g.StageRunID != nil {
		if idx := findRunIndex(s.Runs, *g.StageRunID); idx >= 0 {
			return s.Runs[idx].Record.Stage
		}
	}
	if s.Task.Record.CurrentStage != nil {
		return *s.Task.Record.CurrentStage
	}
	return env.Graph.EntryFor(s.Task.Record.Spec.Tier)
}

// edgeResumeStage is the target of the bounded edge that opened g: the gate run's own stage on its
// routing key leads there, so one more traversal queues it instead of rerunning the gate run's stage.
func edgeResumeStage(s State, g contract.GateRecord, fallback contract.Key, env Env) contract.Key {
	if g.StageRunID == nil {
		return fallback
	}
	idx := findRunIndex(s.Runs, *g.StageRunID)
	if idx < 0 || s.Runs[idx].Record.RoutingKey == nil {
		return fallback
	}
	rec := s.Runs[idx].Record
	if to, ok := env.Graph.Next(rec.Stage, *rec.RoutingKey); ok && to.Stage != nil {
		return *to.Stage
	}
	return fallback
}

func actorAllowedForGate(actor contract.Actor, g *contract.GateRecord, opt contract.Key, inTS time.Time) (bool, error) {
	switch actor.Kind {
	case contract.ActorKindHuman:
		return slices.Contains(g.AllowedActors, contract.ActorName(actor.ID)), nil
	case contract.ActorKindSystem:
		// R-8: a failure gate waits for an allowed actor; whatever an older
		// binary once stored as its deadline decides nothing here.
		if g.Kind == contract.GateKindFailure ||
			g.Deadline == nil || opt != g.DefaultOption || !isAutoApplicableDefault(g.Kind, g.Options, opt) {
			return false, nil
		}
		dl, err := parseUTC(*g.Deadline)
		if err != nil {
			return false, err
		}
		return !inTS.Before(dl), nil
	case contract.ActorKindAgent, contract.ActorKindExternal:
		return false, nil
	default:
		return false, errors.New("task: unknown actor kind " + string(actor.Kind))
	}
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

// isValidUTCTimestamp checks RFC 3339 UTC syntax with uppercase T/Z, years 0001..9999,
// and at most 9 fractional digits so wire and typed boundaries share nanosecond precision.
func isValidUTCTimestamp(s string) bool {
	if len(s) < 20 || s[4] != '-' || s[7] != '-' || s[10] != 'T' || s[13] != ':' || s[16] != ':' || s[len(s)-1] != 'Z' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9, 11, 12, 14, 15, 17, 18} {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	if s[0] == '0' && s[1] == '0' && s[2] == '0' && s[3] == '0' {
		return false
	}
	fracEnd := len(s) - 1
	if fracEnd > 19 {
		fracLen := fracEnd - 20
		if s[19] != '.' || fracLen < 1 || fracLen > 9 {
			return false
		}
		for i := 20; i < fracEnd; i++ {
			if !isASCIIDigit(s[i]) {
				return false
			}
		}
	}
	return true
}

func parseUTC(ts contract.Timestamp) (time.Time, error) {
	s := string(ts)
	if !isValidUTCTimestamp(s) {
		return time.Time{}, errors.New("task: invalid UTC timestamp " + s)
	}
	t, err := time.ParseInLocation(time.RFC3339Nano, s, time.UTC)
	if err != nil {
		return time.Time{}, errors.New("task: invalid timestamp " + s)
	}
	if t.Year() < 1 || t.Year() > 9999 {
		return time.Time{}, errors.New("task: timestamp out of contract range " + s)
	}
	return t, nil
}

// addSecondsChecked adds non-negative secs to base using checked int64-second bounds
// and bounded time.Duration steps so arithmetic never overflows or leaves the 0001..9999 year range.
func addSecondsChecked(base time.Time, secs int) (contract.Timestamp, error) {
	if secs < 0 {
		return "", errors.New("task: negative duration seconds")
	}
	if base.Before(minContractTS) || base.After(maxContractTS) {
		return "", errors.New("task: base timestamp outside contract range")
	}
	maxDelta := maxContractTS.Unix() - base.Unix()
	delta := int64(secs)
	if delta > maxDelta || (delta == maxDelta && base.Nanosecond() > 0) {
		return "", errors.New("task: computed timestamp exceeds contract range")
	}
	out := base
	rem := delta
	for rem > maxDurationStepS {
		out = out.Add(time.Duration(maxDurationStepS) * time.Second)
		rem -= maxDurationStepS
	}
	out = out.Add(time.Duration(rem) * time.Second)
	if out.Before(minContractTS) || out.After(maxContractTS) {
		return "", errors.New("task: computed timestamp outside contract range")
	}
	return formatUTC(out), nil
}

func formatUTC(t time.Time) contract.Timestamp {
	return contract.Timestamp(t.UTC().Format(canonicalUTCLayout))
}

func canonicalizeTimestamp(ts contract.Timestamp) contract.Timestamp {
	t, err := parseUTC(ts)
	if err != nil {
		return ts
	}
	return formatUTC(t)
}

// canonicalizeCost stores a typed -0 as 0: the cost columns reject a leading
// '-'.
func canonicalizeCost(c *contract.Decimal) *contract.Decimal {
	if c != nil && strings.HasPrefix(string(*c), "-") && validNonNegativeDecimal(*c) {
		return ptr(contract.Decimal("0"))
	}
	return c
}

func canonicalizeInvocations(in []contract.Invocation) []contract.Invocation {
	out := cloneInvocations(in)
	for i := range out {
		out[i].Usage.CostUSD = canonicalizeCost(out[i].Usage.CostUSD)
		out[i].ReportedTotalCostUSD = canonicalizeCost(out[i].ReportedTotalCostUSD)
		out[i].StartedAt = canonicalizeTimestamp(out[i].StartedAt)
		if out[i].EndedAt != nil {
			c := canonicalizeTimestamp(*out[i].EndedAt)
			out[i].EndedAt = &c
		}
	}
	return out
}
