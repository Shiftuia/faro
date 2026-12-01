package task

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

const (
	extendBudgetMinS   = 60
	extendBudgetMaxS   = 86400
	maxDurationStepS   = 1_000_000_000 // 1e9 s = 1e18 ns, strictly below math.MaxInt64 ns
	vaultRepoID        = contract.Key("second-brain")
	canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"
)

var (
	systemActor   = contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	minContractTS = time.Date(1, time.January, 1, 0, 0, 0, 0, time.UTC)
	maxContractTS = time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)
)

// Apply applies one task-aggregate input event purely and deterministically.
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
		return applySubmitted(next, in, p, ids)
	case contract.EventKindTaskCancelled:
		p, ok := in.Payload.(contract.EventPayloadTaskCancelled)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for task.cancelled")
		}
		return applyCancelled(next, in, p, env, ids)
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
	case contract.EventKindStageRunCapacityObserved:
		p, ok := in.Payload.(contract.EventPayloadStageRunCapacityObserved)
		if !ok {
			return Output{}, errors.New("task: payload type mismatch for stage_run.capacity_observed")
		}
		return applyCapacityObserved(next, in, p, env, ids)
	case contract.EventKindSwitchSet, contract.EventKindCommandFinished, contract.EventKindConfigApplied,
		contract.EventKindStageRunUnitQuiesced, contract.EventKindAlertRaised, contract.EventKindAlertCleared, contract.EventKindBrokerEventImported,
		contract.EventKindTaskStateChanged, contract.EventKindStageRunCreated, contract.EventKindGateOpened,
		contract.EventKindGateClosed, contract.EventKindEventRejected:
		return Output{}, errors.New("task: event kind " + string(in.Event.Kind) + " is not a core/task input")
	default:
		return Output{}, errors.New("task: unknown event kind " + string(in.Event.Kind))
	}
}

func validateApplyArgs(s State, in Input, env Env, ids IDSource) (time.Time, error) {
	if env.Graph == nil {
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

func applySubmitted(s State, in Input, p contract.EventPayloadTaskSubmitted, ids IDSource) (Output, error) {
	if err := validateTaskSpecEnums(p.Spec); err != nil {
		return Output{}, err
	}
	if s.Task != nil {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task already exists"), nil
	}
	taskID := *in.Event.TaskID
	s.Task = &Task{
		EnqueueSeq: in.Event.Seq,
		Record: contract.TaskRecord{
			ID:                     taskID,
			Seq:                    in.Event.Seq,
			Spec:                   cloneTaskSpec(p.Spec),
			WorkType:               p.WorkType,
			SubmitSHA256:           p.SubmitSHA256,
			Source:                 in.Event.Actor,
			ParentTaskID:           copyPtr(p.Spec.ParentTaskID),
			RerunOfTaskID:          copyPtr(p.Spec.RerunOfTaskID),
			State:                  contract.TaskStateQueued,
			EffectivePriorityClass: p.Spec.PriorityClass,
			CreatedAt:              in.Event.Ts,
			UpdatedAt:              in.Event.Ts,
		},
	}
	ev := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:  nil,
		To:    contract.TaskStateQueued,
		Cause: contract.StateCauseSubmitted,
	})
	return Output{State: s, Derived: []Derived{ev}}, nil
}

func applyClaimed(s State, in Input, p contract.EventPayloadTaskClaimed, env Env, ids IDSource) (Output, error) {
	if s.Task == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "task does not exist"), nil
	}
	if s.Task.Record.State != contract.TaskStateQueued {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is not queued"), nil
	}
	expectedStage := env.Graph.Entry()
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

	inputs := gateResumeInputs(s)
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
	case contract.TaskStateDone, contract.TaskStateCancelled, contract.TaskStateEscalated:
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "task is already terminal"), nil
	case contract.TaskStateQueued:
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
	needsExt, err := gateOptionNeedsExtendBudget(g.Kind, p.Option)
	if err != nil {
		return Output{}, err
	}
	hasExt := p.ExtendBudgetS != nil
	if needsExt != hasExt {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "extend_budget_s pairing mismatch for gate option"), nil
	}
	if hasExt && (*p.ExtendBudgetS < extendBudgetMinS || *p.ExtendBudgetS > extendBudgetMaxS) {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "extend_budget_s out of range"), nil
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
	case contract.GateEffectResume:
		stage := gateResumeStage(s, *g, env)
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
	default:
		return Output{}, errors.New("task: unknown gate effect " + string(opt.Effect))
	}
}

func gateOptionNeedsExtendBudget(kind contract.GateKind, optionID contract.Key) (bool, error) {
	spec, ok := contract.GateKindTable(kind)
	if !ok {
		return false, errors.New("task: unknown gate kind " + string(kind))
	}
	for _, fo := range spec.FixedOptions {
		if fo.ID == optionID {
			return fo.NeedsExtendBudgetS, nil
		}
	}
	return false, nil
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
	// Rule 2 / Rule 7 (R3-6, R4-5, R5-3): validate pinned predecessor identity first so
	// an inconsistent aggregate fails closed with an error regardless of the proposed route.
	pinned, reqRoute, err := requiredRetryRoute(s, rIdx)
	if err != nil {
		return Output{}, err
	}
	stageDef, ok := env.Graph.Stage(r.Record.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(r.Record.Stage) + " not in graph")
	}
	switch r.Record.Kind {
	case contract.StageKindExecute:
		if p.Route == nil {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "execute requires route"), nil
		}
	case contract.StageKindDeliver:
		if p.Route != nil {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "deliver forbids route"), nil
		}
		wantRepo, err := deliveryTargetRepoID(stageDef)
		if err != nil {
			return Output{}, err
		}
		if p.RepoLease == nil || p.RepoLease.RepoID != wantRepo {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "deliver requires target repo_lease"), nil
		}
	default:
		return Output{}, errors.New("task: unknown stage kind " + string(r.Record.Kind))
	}
	if pinned && !sameRouteIdentity(p.Route, reqRoute) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "retry admission must keep predecessor route"), nil
	}

	var fencingToken *contract.Seq
	if p.RepoLease != nil {
		fencingToken = ptr(in.Event.Seq)
	}
	r.Record.State = contract.StageRunStateStarting
	r.Record.Route = copyPtr(p.Route)
	r.Record.RepoLeaseFencingToken = fencingToken
	s.Task.Record.UpdatedAt = in.Event.Ts

	cmd, err := makeStartJobCommand(in, s, rIdx, stageDef, p.RepoLease, env, ids)
	if err != nil {
		return Output{}, err
	}
	return Output{State: s, Commands: []Command{cmd}}, nil
}

// DeliveryRepoID names the repo whose lease a deliver stage needs.
func DeliveryRepoID(stageDef contract.WorkTypeStage) (contract.Key, error) {
	return deliveryTargetRepoID(stageDef)
}

func deliveryTargetRepoID(stageDef contract.WorkTypeStage) (contract.Key, error) {
	if stageDef.Params.DeliverTarget == nil {
		return vaultRepoID, nil
	}
	switch *stageDef.Params.DeliverTarget {
	case contract.DeliverTargetVault:
		return vaultRepoID, nil
	default:
		return "", errors.New("task: unknown deliver_target " + string(*stageDef.Params.DeliverTarget))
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
	// Step 3j/3k (R5-3): a waiting execute run carrying retry_after with no resumed_from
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
	if *prev.FailureClass == contract.FailureClassLimit || *prev.FailureClass == contract.FailureClassTransient {
		if prev.Route == nil {
			return true, nil, errors.New("task: route-pinned retry predecessor has nil route")
		}
		return true, prev.Route, nil
	}
	return false, nil, nil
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
	// Rule 2 / Rule 7 (R3-2, R5-4): once a run has an observation or a recorded reference,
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
	env Env,
	ids IDSource,
) (Command, error) {
	taskRec := s.Task.Record
	run := s.Runs[rIdx].Record
	wallS, err := wallBudgetForTier(env.Config.Limits.WallBudgetS, taskRec.Spec.Tier)
	if err != nil {
		return Command{}, err
	}
	timeouts := contract.JobTimeouts{
		WallS:      wallS,
		StallS:     env.Config.Limits.StallS,
		ExitGraceS: env.Config.Limits.ExitGraceS,
		StopGraceS: env.Config.Limits.StopGraceS,
		ResumeMinS: env.Config.Limits.ResumeMinS,
	}
	if timeouts.WallS < 1 || timeouts.StallS < 1 || timeouts.ExitGraceS < 1 || timeouts.StopGraceS < 1 || timeouts.ResumeMinS < 1 {
		return Command{}, errors.New("task: start_job timeouts must all be >= 1")
	}
	if _, ok := contract.ResourceProfileTable(stageDef.ResourceProfile); !ok {
		return Command{}, errors.New("task: unknown resource profile " + string(stageDef.ResourceProfile))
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

	switch run.Kind {
	case contract.StageKindExecute:
		repos, err = buildJobRepos(taskRec.Spec.Repos, env.Config.Repos)
		if err != nil {
			return Command{}, err
		}
		var hasWS bool
		wsKind, hasWS = env.Graph.WorkspaceKind(len(taskRec.Spec.Repos))
		if !hasWS {
			return Command{}, errors.New("task: declaration forbids task repo count")
		}
		if run.Route == nil || run.Role == nil {
			return Command{}, errors.New("task: execute run missing route or role")
		}
		accountHome := lookupAccountHome(env.Config.Routing.Accounts, run.Route.AccountID)
		perms, err := buildAgentPermissions(stageDef, taskRec.Spec, *run.Role, env.Config.Roles)
		if err != nil {
			return Command{}, err
		}
		spec = contract.JobSpec{
			Type: contract.JobSpecTypeAgent,
			Agent: &contract.AgentSpec{
				Route:             *run.Route,
				AccountHome:       accountHome,
				Session:           buildAgentSession(s, run, ids),
				OutputContract:    stageDef.OutputContract,
				OutputMode:        contract.OutputModeNative,
				Permissions:       perms,
				Role:              *run.Role,
				AgentSkillsCommit: env.AgentSkillsCommit,
				WorkType:          taskRec.WorkType,
				Task: contract.AgentSpecTask{
					Seq:     taskRec.Seq,
					Title:   taskRec.Spec.Title,
					BriefMD: taskRec.Spec.BriefMD,
					// job.v1 requires an array; a nil slice would marshal as null (K-4).
					Acceptance: append([]contract.AcceptanceItem{}, taskRec.Spec.Acceptance...),
				},
				Inputs: buildAgentInputs(s, rIdx),

				DecisionAutoDefault: ptr(env.Graph.DecisionAutoDefault()),
			},
		}
	case contract.StageKindDeliver:
		targetRepo, err := deliveryTargetRepoID(stageDef)
		if err != nil {
			return Command{}, err
		}
		if repoLease != nil {
			targetRepo = repoLease.RepoID
		}
		repos, err = buildJobRepos([]contract.TaskRepo{{RepoID: targetRepo, Kind: contract.RepoKindPrimary}}, env.Config.Repos)
		if err != nil {
			return Command{}, err
		}
		wsKind = contract.WorkspaceKindWorktree
		target := contract.DeliverTargetVault
		if stageDef.Params.DeliverTarget != nil {
			target = *stageDef.Params.DeliverTarget
		}
		vault, err := buildDeliverVault(s, targetRepo, env)
		if err != nil {
			return Command{}, err
		}
		spec = contract.JobSpec{
			Type: contract.JobSpecTypeDeliver,
			Deliver: &contract.DeliverSpec{
				Target: target,
				Vault:  *vault,
			},
		}
	default:
		return Command{}, errors.New("task: unknown stage kind " + string(run.Kind))
	}

	job := contract.Job{
		Schema:          "faro.job.v1",
		StageRunID:      run.ID,
		TaskID:          run.TaskID,
		Stage:           run.Stage,
		Kind:            run.Kind,
		Attempt:         run.Attempt,
		Interruptible:   graph.Interruptible(run.Kind),
		FencingToken:    copyPtr(run.RepoLeaseFencingToken),
		Paths:           paths,
		Repos:           repos,
		WorkspaceKind:   wsKind,
		ResourceProfile: stageDef.ResourceProfile,
		Timeouts:        timeouts,
		Spec:            spec,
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
		})
	}
	return out, nil
}

// lookupAccountHome resolves the configured credential home for accountID.
// Account existence is enforced by the step-4/5 config and queue boundary;
// unknown account IDs remain permissive here for existing step-3 fixtures (review 0017 Finding 3).
func lookupAccountHome(accounts []contract.Account, accountID contract.Key) contract.AbsPath {
	for _, acct := range accounts {
		if acct.ID == accountID {
			return acct.CredentialHome
		}
	}
	return ""
}

func buildAgentPermissions(stageDef contract.WorkTypeStage, spec contract.TaskSpec, role contract.Key, roles contract.ConfigRoles) ([]contract.Permission, error) {
	rb, ok := roles[string(role)]
	if !ok {
		return nil, errors.New("task: role " + string(role) + " not in config")
	}
	requested := make([]contract.Permission, 0, len(stageDef.Permissions)+1)
	for _, p := range stageDef.Permissions {
		if !slices.Contains(requested, p) {
			requested = append(requested, p)
		}
	}
	if spec.Options != nil && spec.Options.Web != nil && *spec.Options.Web &&
		slices.Contains(stageDef.TaskMayAdd, contract.OptionAllowedWeb) &&
		!slices.Contains(requested, contract.PermissionWeb) {
		requested = append(requested, contract.PermissionWeb)
	}
	out := make([]contract.Permission, 0, len(requested))
	for _, p := range requested {
		if slices.Contains(rb.PermissionCeiling, p) {
			out = append(out, p)
		}
	}
	return out, nil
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

func buildAgentInputs(s State, rIdx int) contract.AgentSpecInputs {
	// The worker reads no database, so the job carries what led to this task.
	inputs := contract.AgentSpecInputs{Escalation: cloneEscalation(s.Task.Record.Spec.Escalation)}
	cur := s.Runs[rIdx].Record
	if rIdx > 0 {
		prev := s.Runs[rIdx-1].Record
		if prev.Stage == cur.Stage {
			for i := len(s.Gates) - 1; i >= 0; i-- {
				g := s.Gates[i]
				if g.State == contract.GateStateResolved && g.Answer != nil && g.StageRunID != nil && *g.StageRunID == prev.ID {
					inputs.GateAnswer = &contract.AgentSpecInputsGateAnswer{
						Option: g.Answer.Option,
						Reason: copyPtr(g.Answer.Reason),
					}
					inputs.ExtendBudgetS = copyPtr(g.Answer.ExtendBudgetS)
					break
				}
			}
			if inputs.GateAnswer == nil && prev.FailureClass != nil {
				inputs.PreviousFailure = copyPtr(prev.FailureClass)
			}
		}
	}
	return inputs
}

func buildDeliverVault(s State, repoID contract.Key, env Env) (*contract.DeliverSpecVault, error) {
	var srcRun *contract.StageRunRecord
	for i := len(s.Runs) - 1; i >= 0; i-- {
		rec := &s.Runs[i].Record
		if rec.Kind == contract.StageKindExecute && rec.State == contract.StageRunStateSucceeded &&
			rec.ResultSchema != nil && *rec.ResultSchema == contract.OutputContractFaroResultResearchV1 && rec.Result != nil {
			srcRun = rec
			break
		}
	}
	if srcRun == nil {
		return nil, errors.New("task: deliver stage missing succeeded research result")
	}
	research, err := mapToResultResearch(map[string]any(*srcRun.Result))
	if err != nil {
		return nil, err
	}
	createdTS, err := parseUTC(s.Task.Record.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &contract.DeliverSpecVault{
		RepoID:           repoID,
		SourceStageRunID: srcRun.ID,
		Research:         research,
		DeliveryDir:      joinAbsPath(env.Config.Server.RunRoot, "deliveries/"+hex32(s.Task.Record.ID)),
		TaskSeq:          s.Task.Record.Seq,
		Title:            s.Task.Record.Spec.Title,
		Created:          formatUTC(createdTS),
	}, nil
}

func mapToResultResearch(body map[string]any) (contract.ResultResearch, error) {
	statusStr, ok1 := body["status"].(string)
	title, ok2 := body["title"].(string)
	summary, ok3 := body["summary"].(string)
	docMD, ok4 := body["document_md"].(string)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return contract.ResultResearch{}, errors.New("task: malformed research result header")
	}
	rawSources, ok := extractObjectSlice(body["sources"])
	if !ok {
		return contract.ResultResearch{}, errors.New("task: malformed research result sources")
	}
	sources := make([]contract.ResultResearchSourcesElem, 0, len(rawSources))
	for _, sm := range rawSources {
		kindStr, okK := sm["kind"].(string)
		refStr, okR := sm["ref"].(string)
		noteStr, okN := sm["note"].(string)
		if !okK || !okR || !okN {
			return contract.ResultResearch{}, errors.New("task: malformed research source entry")
		}
		sources = append(sources, contract.ResultResearchSourcesElem{
			Kind: contract.ResultResearchSourcesElemKind(kindStr),
			Ref:  refStr,
			Note: noteStr,
		})
	}
	rawFindings, ok := extractObjectSlice(body["findings"])
	if !ok {
		return contract.ResultResearch{}, errors.New("task: malformed research result findings")
	}
	findings := make([]contract.ResultResearchFindingsElem, 0, len(rawFindings))
	for _, fm := range rawFindings {
		fStr, okF := fm["finding"].(string)
		eStr, okE := fm["evidence"].(string)
		cStr, okC := fm["confidence"].(string)
		if !okF || !okE || !okC {
			return contract.ResultResearch{}, errors.New("task: malformed research finding entry")
		}
		findings = append(findings, contract.ResultResearchFindingsElem{
			Finding:    fStr,
			Evidence:   eStr,
			Confidence: contract.ResultResearchFindingsElemConfidence(cStr),
		})
	}
	openQs, ok := extractStringSlice(body["open_questions"])
	if !ok {
		return contract.ResultResearch{}, errors.New("task: malformed research open_questions")
	}
	if openQs == nil {
		openQs = []string{}
	}
	var question *contract.Question
	if qVal := body["question"]; qVal != nil {
		qMap, ok := qVal.(map[string]any)
		if !ok {
			return contract.ResultResearch{}, errors.New("task: malformed research question")
		}
		qText, okT := qMap["text"].(string)
		defOpt, okD := qMap["default_option"].(string)
		rawOpts, okO := extractObjectSlice(qMap["options"])
		if !okT || !okD || !okO {
			return contract.ResultResearch{}, errors.New("task: malformed research question fields")
		}
		opts := make([]contract.QuestionOptionsElem, 0, len(rawOpts))
		for _, om := range rawOpts {
			id, okI := om["id"].(string)
			label, okL := om["label"].(string)
			if !okI || !okL {
				return contract.ResultResearch{}, errors.New("task: malformed research question option")
			}
			opts = append(opts, contract.QuestionOptionsElem{ID: id, Label: label})
		}
		question = &contract.Question{
			Text:          qText,
			Options:       opts,
			DefaultOption: defOpt,
		}
	}
	return contract.ResultResearch{
		Status:        contract.ResultResearchStatus(statusStr),
		Title:         title,
		Summary:       summary,
		DocumentMD:    docMD,
		Sources:       sources,
		Findings:      findings,
		OpenQuestions: openQs,
		Question:      question,
	}, nil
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

func resolveStageRole(stageDef contract.WorkTypeStage, taskRole *contract.Key) *contract.Key {
	if stageDef.Kind != contract.StageKindExecute {
		return nil
	}
	if stageDef.RoleOverride && taskRole != nil {
		return copyPtr(taskRole)
	}
	return copyPtr(stageDef.Role)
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

func gateResumeInputs(s State) contract.EventPayloadStageRunCreatedInputs {
	if len(s.Gates) == 0 || len(s.Runs) == 0 {
		return contract.EventPayloadStageRunCreatedInputs{}
	}
	g := s.Gates[len(s.Gates)-1]
	lastRun := s.Runs[len(s.Runs)-1]
	if g.State != contract.GateStateResolved || g.Answer == nil || g.StageRunID == nil || *g.StageRunID != lastRun.Record.ID {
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

func gateResumeStage(s State, g contract.GateRecord, env Env) contract.Key {
	if g.StageRunID != nil {
		if idx := findRunIndex(s.Runs, *g.StageRunID); idx >= 0 {
			return s.Runs[idx].Record.Stage
		}
	}
	if s.Task.Record.CurrentStage != nil {
		return *s.Task.Record.CurrentStage
	}
	return env.Graph.Entry()
}

func actorAllowedForGate(actor contract.Actor, g *contract.GateRecord, opt contract.Key, inTS time.Time) (bool, error) {
	switch actor.Kind {
	case contract.ActorKindHuman:
		return slices.Contains(g.AllowedActors, contract.ActorName(actor.ID)), nil
	case contract.ActorKindSystem:
		if g.Deadline == nil || opt != g.DefaultOption || !isAutoApplicableDefault(g.Kind, g.Options, opt) {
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
// and at most 9 fractional digits so wire and typed boundaries share nanosecond precision (R5-9).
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
// and bounded time.Duration steps so arithmetic never overflows or leaves 0001..9999 (R3-14).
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
// '-' (K-5).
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
