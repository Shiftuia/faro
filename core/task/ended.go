package task

import (
	"errors"
	"time"

	"github.com/Shiftuia/faro/contract"
)

func applyEnded(s State, in Input, inTS time.Time, p contract.EventPayloadStageRunEnded, env Env, ids IDSource) (Output, error) {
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
	if err := validateEndedPayload(p); err != nil {
		return Output{}, err
	}
	r := &s.Runs[rIdx]
	switch r.Record.State {
	case contract.StageRunStateStarting, contract.StageRunStateRunning, contract.StageRunStateStopping:
	case contract.StageRunStateWaiting, contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return reject(s, in, ids, contract.RejectReasonStaleRun, "run does not accept stage_run.ended"), nil
	default:
		return Output{}, errors.New("task: unknown run state " + string(r.Record.State))
	}
	if p.State == contract.TerminalStageRunStateStopped &&
		(r.Record.StopCause == nil || *r.Record.StopCause != contract.StopCauseCancel) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "stopped requires stop_cause cancel"), nil
	}

	recordRunEnded(&r.Record, in.Event.Ts, p)
	closeRun := buildCloseRun(in, r.Record.ID)

	// V-11 / ADR-0002 §3: a recorded cancel always wins whatever the run reports.
	recordedCancel := (r.Record.StopCause != nil && *r.Record.StopCause == contract.StopCauseCancel) ||
		(s.Task.Record.PendingIntent != nil && *s.Task.Record.PendingIntent == contract.PendingIntentCancel)
	if recordedCancel {
		ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	}

	switch p.State {
	case contract.TerminalStageRunStateSucceeded:
		return followSuccessEdge(s, in, inTS, r.Record, *p.Result, env, ids, closeRun)
	case contract.TerminalStageRunStateFailed:
		return applyRetryLadder(s, in, inTS, rIdx, *p.Failure, env, ids, closeRun)
	case contract.TerminalStageRunStateStopped:
		ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	default:
		return Output{}, errors.New("task: unknown terminal run state " + string(p.State))
	}
}

func validateEndedPayload(p contract.EventPayloadStageRunEnded) error {
	switch p.State {
	case contract.TerminalStageRunStateSucceeded:
		if p.Result == nil || p.Failure != nil {
			return errors.New("task: succeeded end requires result and nil failure")
		}
		if !validStageOutcome(p.Result.RoutingKey) {
			return errors.New("task: unknown routing_key " + string(p.Result.RoutingKey))
		}
	case contract.TerminalStageRunStateFailed:
		if p.Failure == nil || p.Result != nil {
			return errors.New("task: failed end requires failure and nil result")
		}
		if !validFailureClass(p.Failure.Class) {
			return errors.New("task: unknown failure class " + string(p.Failure.Class))
		}
	case contract.TerminalStageRunStateStopped:
		if p.Result != nil || p.Failure != nil {
			return errors.New("task: stopped end forbids result and failure")
		}
	default:
		return errors.New("task: unknown terminal stage run state " + string(p.State))
	}
	return nil
}

func recordRunEnded(rec *contract.StageRunRecord, ts contract.Timestamp, p contract.EventPayloadStageRunEnded) {
	rec.EndedAt = ptr(ts)
	rec.RunningS = p.RunningS
	rec.Invocations = cloneInvocations(p.Invocations)
	rec.Transcript = copyPtr(p.Transcript)
	switch p.State {
	case contract.TerminalStageRunStateSucceeded:
		rec.State = contract.StageRunStateSucceeded
		rec.ResultSchema = ptr(p.Result.Schema)
		body := contract.StageRunRecordResult(cloneMap(map[string]any(p.Result.Body)))
		rec.Result = &body
		rec.RoutingKey = ptr(p.Result.RoutingKey)
		rec.TreeSHA = copyPtr(p.Result.TreeSHA)
	case contract.TerminalStageRunStateFailed:
		rec.State = contract.StageRunStateFailed
		rec.FailureClass = ptr(p.Failure.Class)
		rec.FailureSignature = ptr(p.Failure.Signature)
	case contract.TerminalStageRunStateStopped:
		rec.State = contract.StageRunStateStopped
	}
}

func buildCloseRun(in Input, runID contract.UUID) *CloseRun {
	cr := &CloseRun{StageRunID: runID}
	if in.Event.CausationKind != nil && *in.Event.CausationKind == contract.EventRecordCausationKindCommand && in.Event.CausationID != nil {
		cr.ReportingCommandID = copyPtr(in.Event.CausationID)
	}
	return cr
}

func followSuccessEdge(
	s State,
	in Input,
	inTS time.Time,
	ended contract.StageRunRecord,
	res contract.EventPayloadStageRunEndedResult,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	to, ok := env.Graph.Next(ended.Stage, res.RoutingKey)
	if !ok {
		return Output{}, errors.New("task: no graph edge for " + string(ended.Stage) + "/" + string(res.RoutingKey))
	}
	if to.Stage != nil {
		stageDef, ok := env.Graph.Stage(*to.Stage)
		if !ok {
			return Output{}, errors.New("task: target stage " + string(*to.Stage) + " not in graph")
		}
		s.Task.Record.CurrentStage = copyPtr(to.Stage)
		s.Task.Record.UpdatedAt = in.Event.Ts
		run, ev := newStageRun(&s, in, stageDef, contract.EventPayloadStageRunCreatedInputs{}, nil, nil, ids)
		s.Runs = append(s.Runs, run)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	}
	if to.End != nil {
		from := s.Task.Record.State
		outcome := &contract.Outcome{
			Code:        *to.End,
			DeliveryRef: deliveryRefFromResult(res),
		}
		s.Task.Record.State = contract.TaskStateDone
		s.Task.Record.Outcome = outcome
		s.Task.Record.ClosedAt = ptr(in.Event.Ts)
		s.Task.Record.UpdatedAt = in.Event.Ts
		ev := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
			From:    &from,
			To:      contract.TaskStateDone,
			Cause:   contract.StateCauseGraphEnd,
			Outcome: cloneOutcome(outcome),
		})
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	}
	if to.Gate != nil {
		return openGateFromResult(s, in, inTS, ended.ID, *to.Gate, res, env, ids, closeRun)
	}
	return Output{}, errors.New("task: edge has no target")
}

func deliveryRefFromResult(res contract.EventPayloadStageRunEndedResult) *string {
	if res.Schema != contract.OutputContractFaroDeliveryV1 {
		return nil
	}
	ref, ok1 := res.Body["ref"].(string)
	commit, ok2 := res.Body["commit"].(string)
	if !ok1 || !ok2 || ref == "" || commit == "" || len(ref)+1+len(commit) > 512 {
		return nil
	}
	v := ref + "@" + commit
	return &v
}

func openGateFromResult(
	s State,
	in Input,
	inTS time.Time,
	runID contract.UUID,
	kind contract.GateKind,
	res contract.EventPayloadStageRunEndedResult,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	switch kind {
	case contract.GateKindDecision:
		return openDecisionGate(s, in, inTS, runID, res.Body, env, ids, closeRun)
	case contract.GateKindFailure:
		rejStr, _ := res.Body["rejection"].(string)
		rej := contract.DeliveryRejection(rejStr)
		if !validDeliveryRejection(rej) {
			return Output{}, errors.New("task: invalid delivery rejection " + rejStr)
		}
		ctx := contract.Context{
			Source:            contract.ContextSourceDeliver,
			DeliveryRejection: &rej,
			StageRunID:        ptr(runID),
		}
		question := "deliver rejected: " + string(rej)
		return openFailureGate(s, in, inTS, runID, question, ctx, env, ids, closeRun), nil
	default:
		return Output{}, errors.New("task: unknown gate kind " + string(kind))
	}
}

func openDecisionGate(
	s State,
	in Input,
	inTS time.Time,
	runID contract.UUID,
	body contract.EventPayloadStageRunEndedResultBody,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	qMap, ok := body["question"].(map[string]any)
	if !ok {
		return Output{}, errors.New("task: blocked result missing question object")
	}
	qText, ok := qMap["text"].(string)
	if !ok || qText == "" {
		return Output{}, errors.New("task: decision question missing text")
	}
	defStr, ok := qMap["default_option"].(string)
	if !ok || defStr == "" {
		return Output{}, errors.New("task: decision question missing default_option")
	}
	rawOpts, ok := qMap["options"].([]any)
	if !ok || len(rawOpts) == 0 {
		return Output{}, errors.New("task: decision question missing options")
	}
	opts := make([]contract.Option, 0, len(rawOpts)+1)
	for _, item := range rawOpts {
		om, ok := item.(map[string]any)
		if !ok {
			return Output{}, errors.New("task: decision option is not an object")
		}
		id, ok1 := om["id"].(string)
		label, ok2 := om["label"].(string)
		if !ok1 || !ok2 || id == "" || label == "" {
			return Output{}, errors.New("task: decision option missing id or label")
		}
		if id == "cancel" {
			continue
		}
		opts = append(opts, contract.Option{
			ID:     contract.Key(id),
			Label:  contract.Label(label),
			Effect: contract.GateEffectResume,
		})
	}
	opts = append(opts, contract.Option{
		ID:     "cancel",
		Label:  "Cancel",
		Effect: contract.GateEffectCancel,
	})

	defOpt := contract.Key(defStr)
	var deadline *contract.Timestamp
	if env.Graph.DecisionAutoDefault() && defOpt == "cancel" {
		dl := formatUTC(inTS.Add(time.Duration(env.Config.Gates.DeadlineS.Decision) * time.Second))
		deadline = &dl
	}
	ctx := contract.Context{
		Source:     contract.ContextSourceAgentBlocked,
		StageRunID: ptr(runID),
	}
	return appendGate(s, in, runID, contract.GateKindDecision, qText, opts, defOpt, deadline, ctx, ids, closeRun), nil
}

func openFailureGate(
	s State,
	in Input,
	inTS time.Time,
	runID contract.UUID,
	question string,
	ctx contract.Context,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) Output {
	opts := []contract.Option{
		{ID: "cancel", Label: "Cancel the task", Effect: contract.GateEffectCancel},
		{ID: "retry", Label: "Retry the stage", Effect: contract.GateEffectResume},
		{ID: "extend_budget", Label: "Retry with more budget", Effect: contract.GateEffectResume},
	}
	dl := formatUTC(inTS.Add(time.Duration(env.Config.Gates.DeadlineS.Failure) * time.Second))
	return appendGate(s, in, runID, contract.GateKindFailure, question, opts, "cancel", &dl, ctx, ids, closeRun)
}

func appendGate(
	s State,
	in Input,
	runID contract.UUID,
	kind contract.GateKind,
	question string,
	opts []contract.Option,
	defaultOpt contract.Key,
	deadline *contract.Timestamp,
	ctx contract.Context,
	ids IDSource,
	closeRun *CloseRun,
) Output {
	gateID := ids.Next()
	gate := contract.GateRecord{
		ID:            gateID,
		TaskID:        s.Task.Record.ID,
		StageRunID:    ptr(runID),
		Kind:          kind,
		State:         contract.GateStateOpen,
		Question:      question,
		Options:       opts,
		DefaultOption: defaultOpt,
		Deadline:      copyPtr(deadline),
		AllowedActors: []contract.GateRecordAllowedActorsElem{
			contract.GateRecordAllowedActorsElemDima,
			contract.GateRecordAllowedActorsElemRandy,
		},
		OpenedAt: in.Event.Ts,
		Context:  cloneContext(ctx),
	}
	s.Gates = append(s.Gates, gate)

	from := s.Task.Record.State
	s.Task.Record.State = contract.TaskStateBlocked
	s.Task.Record.UpdatedAt = in.Event.Ts

	gateEv := makeDerived(in, ids, contract.EventKindGateOpened, nil, contract.EventPayloadGateOpened{
		GateID:        gateID,
		Kind:          kind,
		Question:      question,
		Options:       opts,
		DefaultOption: defaultOpt,
		Deadline:      copyPtr(deadline),
		AllowedActors: []contract.EventPayloadGateOpenedAllowedActorsElem{
			contract.EventPayloadGateOpenedAllowedActorsElemDima,
			contract.EventPayloadGateOpenedAllowedActorsElemRandy,
		},
		Context: cloneContext(ctx),
	})
	taskEv := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:   &from,
		To:     contract.TaskStateBlocked,
		Cause:  contract.StateCauseGateOpened,
		GateID: ptr(gateID),
	})
	return Output{State: s, Derived: []Derived{gateEv, taskEv}, CloseRun: closeRun}
}

func applyRetryLadder(
	s State,
	in Input,
	inTS time.Time,
	rIdx int,
	failure contract.EventPayloadStageRunEndedFailure,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	cur := s.Runs[rIdx].Record
	streak := consecutiveFailures(s.Runs[:rIdx+1], s.Gates, cur.Stage)
	gateOut := func() Output {
		ctx := contract.Context{
			Source:           contract.ContextSourceRetryLadder,
			FailureClass:     ptr(failure.Class),
			FailureSignature: ptr(failure.Signature),
			StageRunID:       ptr(cur.ID),
		}
		return openFailureGate(s, in, inTS, cur.ID, string(cur.Stage)+" failed with "+string(failure.Class), ctx, env, ids, closeRun)
	}
	if breakerTripped(streak, failure) {
		return gateOut(), nil
	}
	stageDef, ok := env.Graph.Stage(cur.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(cur.Stage) + " not in graph")
	}
	retry := func(retryAfter *contract.Timestamp, resumedFrom *contract.UUID) Output {
		inputs := contract.EventPayloadStageRunCreatedInputs{PreviousFailure: ptr(failure.Class)}
		s.Task.Record.UpdatedAt = in.Event.Ts
		run, ev := newStageRun(&s, in, stageDef, inputs, retryAfter, resumedFrom, ids)
		s.Runs = append(s.Runs, run)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}
	}

	switch failure.Class {
	case contract.FailureClassLimit:
		return retry(copyPtr(failure.ResetsAt), ptr(cur.ID)), nil
	case contract.FailureClassTransient:
		n := countLeadingClass(streak, contract.FailureClassTransient)
		if n > len(env.Config.Retry.TransientBackoffS) {
			return gateOut(), nil
		}
		ra := formatUTC(inTS.Add(time.Duration(env.Config.Retry.TransientBackoffS[n-1]) * time.Second))
		return retry(&ra, nil), nil
	case contract.FailureClassStalled, contract.FailureClassLost, contract.FailureClassSpawnError, contract.FailureClassLeaseLost:
		doRetry, resume, err := sessionLossAction(cur.Kind, countLeadingSessionLoss(streak), env.Config.Retry.ResumeAttempts)
		if err != nil {
			return Output{}, err
		}
		if !doRetry {
			return gateOut(), nil
		}
		if resume {
			return retry(nil, ptr(cur.ID)), nil
		}
		return retry(nil, nil), nil
	case contract.FailureClassAuth, contract.FailureClassBudgetExhausted, contract.FailureClassInvalidOutput,
		contract.FailureClassProtocolError, contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled:
		return gateOut(), nil
	default:
		return Output{}, errors.New("task: unknown failure class " + string(failure.Class))
	}
}

func breakerTripped(streak []contract.StageRunRecord, failure contract.EventPayloadStageRunEndedFailure) bool {
	if failure.Class == contract.FailureClassLimit || failure.Class == contract.FailureClassAuth || len(streak) < 2 {
		return false
	}
	prev := streak[1]
	return prev.FailureClass != nil && *prev.FailureClass == failure.Class &&
		prev.FailureSignature != nil && *prev.FailureSignature == failure.Signature
}

func sessionLossAction(kind contract.StageKind, n, resumeAttempts int) (doRetry, resume bool, err error) {
	switch kind {
	case contract.StageKindExecute:
		if n <= resumeAttempts {
			return true, true, nil
		}
		if n == resumeAttempts+1 {
			return true, false, nil
		}
		return false, false, nil
	case contract.StageKindDeliver:
		return n == 1, false, nil
	default:
		return false, false, errors.New("task: unknown stage kind " + string(kind))
	}
}

// consecutiveFailures returns failed runs of stage ending at the newest run (most recent first),
// stopping at any run of another stage, non-failed run, or a run that opened a gate.
func consecutiveFailures(runs []Run, gates []contract.GateRecord, stage contract.Key) []contract.StageRunRecord {
	var out []contract.StageRunRecord
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.Stage != stage || rec.State != contract.StageRunStateFailed {
			break
		}
		if len(out) > 0 && hasGateForRun(gates, rec.ID) {
			break
		}
		out = append(out, rec)
	}
	return out
}

func hasGateForRun(gates []contract.GateRecord, runID contract.UUID) bool {
	for _, g := range gates {
		if g.StageRunID != nil && *g.StageRunID == runID {
			return true
		}
	}
	return false
}

func countLeadingClass(streak []contract.StageRunRecord, class contract.FailureClass) int {
	n := 0
	for _, r := range streak {
		if r.FailureClass == nil || *r.FailureClass != class {
			break
		}
		n++
	}
	return n
}

func countLeadingSessionLoss(streak []contract.StageRunRecord) int {
	n := 0
	for _, r := range streak {
		if r.FailureClass == nil || !isSessionLoss(*r.FailureClass) {
			break
		}
		n++
	}
	return n
}

func isSessionLoss(c contract.FailureClass) bool {
	switch c {
	case contract.FailureClassStalled, contract.FailureClassLost, contract.FailureClassSpawnError, contract.FailureClassLeaseLost:
		return true
	case contract.FailureClassLimit, contract.FailureClassAuth, contract.FailureClassTransient,
		contract.FailureClassBudgetExhausted, contract.FailureClassInvalidOutput, contract.FailureClassProtocolError,
		contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled:
		return false
	default:
		return false
	}
}

func applyLeaseObserved(s State, in Input, p contract.EventPayloadStageRunLeaseObserved, env Env, ids IDSource) (Output, error) {
	if !validLeaseState(p.Lease.State) {
		return Output{}, errors.New("task: unknown lease state " + string(p.Lease.State))
	}
	if s.Task == nil || in.Event.StageRunID == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown task or run"), nil
	}
	rIdx := findRunIndex(s.Runs, *in.Event.StageRunID)
	if rIdx < 0 {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown run"), nil
	}
	r := &s.Runs[rIdx]
	if !matchesRunLease(r.Record, p.Lease.LeaseID) {
		return reject(s, in, ids, contract.RejectReasonStaleRun, "lease does not match run"), nil
	}

	// R-9 9c: a terminal run whose stored lease view is already terminal keeps it.
	if isTerminalRun(r.Record.State) && r.Record.Lease != nil && isTerminalLeaseState(r.Record.Lease.State) {
		return Output{State: s}, nil
	}
	// G-10 / V-5: replace iff none stored or (history_gen, rev) strictly higher.
	if r.Record.Lease != nil && (p.HistoryGen < r.LeaseGen || (p.HistoryGen == r.LeaseGen && p.Lease.Rev <= r.Record.Lease.Rev)) {
		return Output{State: s}, nil
	}

	r.Record.Lease = cloneHostresLease(&p.Lease)
	r.LeaseGen = p.HistoryGen

	active := r.Record.State == contract.StageRunStateStarting || r.Record.State == contract.StageRunStateRunning
	stillHealthy := p.Lease.State == contract.HostresLeaseStateQueued || p.Lease.State == contract.HostresLeaseStateGranted
	if active && !stillHealthy {
		r.Record.State = contract.StageRunStateStopping
		r.Record.StopCause = ptr(contract.StopCauseLeaseLost)
		s.Task.Record.UpdatedAt = in.Event.Ts
		cmd := makeStopJobCommand(in, r.Record.ID, contract.StopCauseLeaseLost, env.Config.Limits.StopGraceS, ids)
		return Output{State: s, Commands: []Command{cmd}}, nil
	}
	return Output{State: s}, nil
}

func matchesRunLease(rec contract.StageRunRecord, leaseID contract.UUID) bool {
	if rec.HostresLease != nil {
		return rec.HostresLease.LeaseID == leaseID
	}
	if rec.Lease != nil {
		return rec.Lease.LeaseID == leaseID
	}
	return rec.State == contract.StageRunStateStarting || rec.State == contract.StageRunStateStopping
}
