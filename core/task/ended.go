package task

import (
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

func applyEnded(s State, in Input, inTS time.Time, p contract.EventPayloadStageRunEnded, env Env, ids IDSource) (Output, error) {
	if err := validateEndedPayload(p); err != nil {
		return Output{}, err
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

	stageDef, ok := env.Graph.Stage(r.Record.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(r.Record.Stage) + " not in graph")
	}

	// A recorded cancel always wins whatever the run reports.
	recordedCancel := (r.Record.StopCause != nil && *r.Record.StopCause == contract.StopCauseCancel) ||
		(s.Task.Record.PendingIntent != nil && *s.Task.Record.PendingIntent == contract.PendingIntentCancel)
	closeRun := buildCloseRun(in, r.Record.ID)

	// Validate each metadata component independently so a bad
	// transcript or malformed invocation row never destroys independently valid accounting or metadata.
	keptInvs, keptTranscript, metaOK := sanitizeTerminalMetadata(p.Invocations, p.Transcript)
	if !metaOK {
		recordRunProtocolError(&r.Record, in.Event.Ts, p.RunningS, keptInvs, keptTranscript)
		if recordedCancel {
			ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
			return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
		}
		return applyRetryLadder(s, in, inTS, rIdx, contract.FailureClassProtocolError, nil, nil, env, ids, closeRun)
	}

	switch p.State {
	case contract.TerminalStageRunStateSucceeded:
		if !validateSucceededResult(stageDef, *p.Result, env) {
			// A report that does not fit its stage or gate.v1 takes the invalid_output path.
			recordRunInvalidOutput(&r.Record, in.Event.Ts, p)
			if recordedCancel {
				ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
				return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
			}
			return applyRetryLadder(s, in, inTS, rIdx, contract.FailureClassInvalidOutput, nil, nil, env, ids, closeRun)
		}
		recordRunSucceeded(&r.Record, in.Event.Ts, p)
		if recordedCancel {
			ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
			return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
		}
		return followSuccessEdge(s, in, inTS, r.Record, *p.Result, env, ids, closeRun)

	case contract.TerminalStageRunStateFailed:
		class := p.Failure.Class
		resetsAt := copyPtr(p.Failure.ResetsAt)
		// A limit failure counts as protocol_error unless resets_at > ts.
		if class == contract.FailureClassLimit {
			if resetsAt == nil {
				class = contract.FailureClassProtocolError
			} else {
				ra, err := parseUTC(*resetsAt)
				if err != nil {
					return Output{}, err
				}
				if !ra.After(inTS) {
					class = contract.FailureClassProtocolError
					resetsAt = nil
				} else {
					resetsAt = ptr(formatUTC(ra))
				}
			}
		}
		sig := ptr(p.Failure.Signature)
		if class != p.Failure.Class {
			// The signature names the worker's limit error, not the protocol error it became; drop it, as the
			// metadata protocol_error path does.
			sig = nil
		}
		recordRunFailed(&r.Record, in.Event.Ts, p, class, sig)
		if recordedCancel {
			ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
			return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
		}
		return applyRetryLadder(s, in, inTS, rIdx, class, sig, resetsAt, env, ids, closeRun)

	case contract.TerminalStageRunStateStopped:
		recordRunStopped(&r.Record, in.Event.Ts, p)
		ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil

	default:
		return Output{}, errors.New("task: unknown terminal run state " + string(p.State))
	}
}

func validateEndedPayload(p contract.EventPayloadStageRunEnded) error {
	if p.RunningS < 0 {
		return errors.New("task: negative running_s")
	}
	for _, inv := range p.Invocations {
		if !validInvocationKind(inv.Kind) {
			return errors.New("task: unknown invocation kind " + string(inv.Kind))
		}
	}
	switch p.State {
	case contract.TerminalStageRunStateSucceeded:
		if p.Result == nil || p.Failure != nil {
			return errors.New("task: succeeded end requires result and nil failure")
		}
		if !validOutputContract(p.Result.Schema) {
			return errors.New("task: unknown result schema " + string(p.Result.Schema))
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
		if p.Failure.ResetsAt != nil {
			if _, err := parseUTC(*p.Failure.ResetsAt); err != nil {
				return err
			}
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

// ResultFits reports whether a succeeded result is one its stage can follow: its
// contract, its routing and what a gate it leads to needs. The writer asks before
// it chooses what an end records.
func ResultFits(g *graph.Graph, stage contract.Key, res contract.EventPayloadStageRunEndedResult) (bool, error) {
	stageDef, ok := g.Stage(stage)
	if !ok {
		return false, errors.New("task: stage " + string(stage) + " not in graph")
	}
	return validateSucceededResult(stageDef, res, Env{Graph: g}), nil
}

func validateSucceededResult(stageDef contract.WorkTypeStage, res contract.EventPayloadStageRunEndedResult, env Env) bool {
	if res.Schema != stageDef.OutputContract {
		return false
	}
	to, ok := env.Graph.Next(stageDef.ID, res.RoutingKey)
	if !ok {
		return false
	}
	allowFixedAutoDefault := env.Graph.DecisionAutoDefault()
	if err := validateResultBody(res.Schema, map[string]any(res.Body), allowFixedAutoDefault); err != nil {
		return false
	}
	statusStr, ok := res.Body["status"].(string)
	if !ok || statusStr != string(res.RoutingKey) {
		return false
	}
	if stageDef.Kind == contract.StageKindDeliver {
		targetStr, ok := res.Body["target"].(string)
		if !ok || stageDef.Params.DeliverTarget == nil || targetStr != string(*stageDef.Params.DeliverTarget) {
			return false
		}
	}
	if to.Gate != nil {
		switch *to.Gate {
		case contract.GateKindDecision:
			_, _, _, ok := parseDecisionQuestion(res.Body, allowFixedAutoDefault)
			return ok
		case contract.GateKindFailure:
			rejStr, ok := res.Body["rejection"].(string)
			return ok && validDeliveryRejection(contract.DeliveryRejection(rejStr))
		default:
			return false
		}
	}
	return true
}

func recordRunCommon(rec *contract.StageRunRecord, ts contract.Timestamp, p contract.EventPayloadStageRunEnded) {
	rec.EndedAt = ptr(ts)
	rec.RunningS = p.RunningS
	rec.Invocations = canonicalizeInvocations(p.Invocations)
	confirmSession(rec)
	rec.Transcript = copyPtr(p.Transcript)
}

// confirmSession gives a run the handle of its last process that showed one,
// which commits with that evidence and is what a retry resumes.
func confirmSession(rec *contract.StageRunRecord) {
	for _, inv := range slices.Backward(rec.Invocations) {
		if inv.SessionID != nil && *inv.SessionID != "" {
			rec.SessionID = copyPtr(inv.SessionID)
			return
		}
	}
}

func recordRunSucceeded(rec *contract.StageRunRecord, ts contract.Timestamp, p contract.EventPayloadStageRunEnded) {
	recordRunCommon(rec, ts, p)
	rec.State = contract.StageRunStateSucceeded
	rec.ResultSchema = ptr(p.Result.Schema)
	body := contract.StageRunRecordResult(cloneMap(map[string]any(p.Result.Body)))
	rec.Result = &body
	rec.RoutingKey = ptr(p.Result.RoutingKey)
	rec.TreeSHA = copyPtr(p.Result.TreeSHA)
}

func recordRunFailed(
	rec *contract.StageRunRecord,
	ts contract.Timestamp,
	p contract.EventPayloadStageRunEnded,
	class contract.FailureClass,
	sig *contract.SHA256,
) {
	recordRunCommon(rec, ts, p)
	rec.State = contract.StageRunStateFailed
	rec.FailureClass = ptr(class)
	rec.FailureSignature = copyPtr(sig)
}

func recordRunInvalidOutput(rec *contract.StageRunRecord, ts contract.Timestamp, p contract.EventPayloadStageRunEnded) {
	recordRunCommon(rec, ts, p)
	rec.State = contract.StageRunStateFailed
	rec.FailureClass = ptr(contract.FailureClassInvalidOutput)
	rec.FailureSignature = nil
	rec.ResultSchema = nil
	rec.Result = nil
	rec.RoutingKey = nil
	rec.TreeSHA = nil
}

func recordRunProtocolError(
	rec *contract.StageRunRecord,
	ts contract.Timestamp,
	runningS int,
	invocations []contract.Invocation,
	transcript *contract.TranscriptRef,
) {
	rec.EndedAt = ptr(ts)
	rec.RunningS = runningS
	rec.Invocations = invocations
	confirmSession(rec)
	rec.Transcript = transcript
	rec.State = contract.StageRunStateFailed
	rec.FailureClass = ptr(contract.FailureClassProtocolError)
	rec.FailureSignature = nil
	rec.ResultSchema = nil
	rec.Result = nil
	rec.RoutingKey = nil
	rec.TreeSHA = nil
}

func recordRunStopped(rec *contract.StageRunRecord, ts contract.Timestamp, p contract.EventPayloadStageRunEnded) {
	recordRunCommon(rec, ts, p)
	rec.State = contract.StageRunStateStopped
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
		deliveryRef, err := deliveryRefFromResult(res)
		if err != nil {
			return Output{}, err
		}
		from := s.Task.Record.State
		outcome := &contract.Outcome{
			Code:        *to.End,
			DeliveryRef: deliveryRef,
		}
		s.Task.Record.State = contract.TaskStateDone
		s.Task.Record.PendingIntent = nil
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
	if to.Escalate != nil {
		return escalateTask(s, in, *to.Escalate, res, ids, closeRun), nil
	}
	return Output{}, errors.New("task: edge has no target")
}

// escalationKeyPrefix names the one task an escalating task can create.
const escalationKeyPrefix = "escalation:"

// escalateTask ends the task as escalated and describes the task that follows it:
// the same request under the target work type, carrying why it escalated and the
// result that led there. The ended task keeps its work type.
func escalateTask(
	s State,
	in Input,
	target contract.EscalateTarget,
	res contract.EventPayloadStageRunEndedResult,
	ids IDSource,
	closeRun *CloseRun,
) Output {
	from := s.Task.Record.State
	outcome := &contract.Outcome{Code: contract.OutcomeCodeEscalated}
	s.Task.Record.State = contract.TaskStateEscalated
	s.Task.Record.PendingIntent = nil
	s.Task.Record.Outcome = outcome
	s.Task.Record.ClosedAt = ptr(in.Event.Ts)
	s.Task.Record.UpdatedAt = in.Event.Ts
	ev := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:    &from,
		To:      contract.TaskStateEscalated,
		Cause:   contract.StateCauseGraphEnd,
		Outcome: cloneOutcome(outcome),
	})

	parent := s.Task.Record.ID
	spec := cloneTaskSpec(s.Task.Record.Spec)
	spec.WorkType = target.WorkType
	spec.IdempotencyKey = contract.IdempotencyKey(escalationKeyPrefix + string(parent))
	// The parent's role override and pause preference belong to its own intake.
	spec.Role = nil
	spec.RejectIfPaused = false
	spec.RerunOfTaskID = nil
	spec.ParentTaskID = ptr(parent)
	spec.Escalation = &contract.Escalation{
		Reason: target.Reason,
		LastResult: contract.EscalationLastResult{
			Schema:     res.Schema,
			Body:       contract.EscalationLastResultBody(cloneMap(map[string]any(res.Body))),
			RoutingKey: res.RoutingKey,
			TreeSHA:    copyPtr(res.TreeSHA),
		},
	}
	return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun, Escalate: &Escalate{Spec: spec}}
}

func deliveryRefFromResult(res contract.EventPayloadStageRunEndedResult) (*string, error) {
	if res.Schema != contract.OutputContractFaroDeliveryV1 {
		return nil, nil
	}
	ref, ok1 := res.Body["ref"].(string)
	commit, ok2 := res.Body["commit"].(string)
	if !ok1 || !ok2 || ref == "" || commit == "" {
		return nil, nil
	}
	v := ref + "@" + commit
	if utf8.RuneCountInString(v) > outcomeDeliveryRefMaxRunes {
		return nil, errors.New("task: delivery reference exceeds outcome.delivery_ref bound")
	}
	return &v, nil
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
		return openFailureGate(s, in, inTS, runID, question, ctx, env, ids, closeRun)
	default:
		return Output{}, errors.New("task: unknown gate kind " + string(kind))
	}
}

func isAutoApplicableDefault(kind contract.GateKind, opts []contract.Option, defOpt contract.Key) bool {
	if defOpt != contract.Key(contract.AutoDefaultOptionCancel) {
		return false
	}
	opt, ok := findGateOption(opts, defOpt)
	if !ok || opt.Effect != contract.GateEffectCancel {
		return false
	}
	needsExt, err := gateOptionNeedsExtendBudget(kind, defOpt)
	return err == nil && !needsExt
}

func parseDecisionQuestion(body contract.EventPayloadStageRunEndedResultBody, allowFixedAutoDefault bool) (string, []contract.Option, contract.Key, bool) {
	spec, ok := contract.GateKindTable(contract.GateKindDecision)
	if !ok {
		return "", nil, "", false
	}
	qMap, ok := body["question"].(map[string]any)
	if !ok || len(qMap) != 3 {
		return "", nil, "", false
	}
	qText, ok := qMap["text"].(string)
	if !ok || !validResearchQuestionText(qText) {
		return "", nil, "", false
	}
	defStr, ok := qMap["default_option"].(string)
	if !ok || !validResearchQuestionDefaultOption(defStr) {
		return "", nil, "", false
	}
	rawOpts, ok := extractObjectSlice(qMap["options"])
	if !ok || len(rawOpts) == 0 {
		return "", nil, "", false
	}
	optionIDs := make([]string, 0, len(rawOpts))
	agentOpts := make([]contract.Option, 0, len(rawOpts))
	for _, om := range rawOpts {
		if len(om) != 2 {
			return "", nil, "", false
		}
		id, ok1 := om["id"].(string)
		label, ok2 := om["label"].(string)
		if !ok1 || !ok2 || !validResearchQuestionOptionID(id) || !validResearchQuestionOptionLabel(label) {
			return "", nil, "", false
		}
		optionIDs = append(optionIDs, id)
		if spec.AgentDefault {
			agentOpts = append(agentOpts, contract.Option{
				ID:     contract.Key(id),
				Label:  contract.Label(label),
				Effect: spec.AgentOptionEffect,
			})
		}
	}
	if !validResearchQuestionOptions(optionIDs, defStr, allowFixedAutoDefault) {
		return "", nil, "", false
	}
	if !spec.AgentDefault {
		// Fixed-default mode supplies the entire option list and default from the generated table.
		opts := make([]contract.Option, 0, len(spec.FixedOptions))
		for _, fo := range spec.FixedOptions {
			opts = append(opts, contract.Option{
				ID:     fo.ID,
				Label:  fo.Label,
				Effect: fo.Effect,
			})
		}
		if _, found := findGateOption(opts, spec.DefaultOption); !found {
			return "", nil, "", false
		}
		return qText, opts, spec.DefaultOption, true
	}
	opts := make([]contract.Option, 0, len(agentOpts)+len(spec.FixedOptions))
	opts = append(opts, agentOpts...)
	for _, fo := range spec.FixedOptions {
		opts = append(opts, contract.Option{
			ID:     fo.ID,
			Label:  fo.Label,
			Effect: fo.Effect,
		})
	}
	return qText, opts, contract.Key(defStr), true
}

func runeLenInRange(s string, minRunes, maxRunes int) bool {
	n := utf8.RuneCountInString(s)
	return n >= minRunes && n <= maxRunes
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
	allowFixedAutoDefault := env.Graph.DecisionAutoDefault()
	qText, opts, defOpt, ok := parseDecisionQuestion(body, allowFixedAutoDefault)
	if !ok {
		return Output{}, errors.New("task: invalid decision question")
	}
	var deadline *contract.Timestamp
	if allowFixedAutoDefault && isAutoApplicableDefault(contract.GateKindDecision, opts, defOpt) {
		dl, err := addSecondsChecked(inTS, env.Config.Gates.DeadlineS.Decision)
		if err != nil {
			return Output{}, err
		}
		deadline = &dl
	}
	ctx := contract.Context{
		Source:     contract.ContextSourceAgentBlocked,
		StageRunID: ptr(runID),
	}
	return appendGate(s, in, runID, contract.GateKindDecision, qText, opts, defOpt, deadline, ctx, env, ids, closeRun)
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
) (Output, error) {
	spec, ok := contract.GateKindTable(contract.GateKindFailure)
	if !ok {
		return Output{}, errors.New("task: missing failure gate spec")
	}
	opts := make([]contract.Option, 0, len(spec.FixedOptions))
	for _, fo := range spec.FixedOptions {
		opts = append(opts, contract.Option{
			ID:     fo.ID,
			Label:  fo.Label,
			Effect: fo.Effect,
		})
	}
	if !isAutoApplicableDefault(contract.GateKindFailure, opts, spec.DefaultOption) {
		return Output{}, errors.New("task: failure gate default is not a stopping auto-default")
	}
	// R-8: a failure gate waits for an allowed actor; it never gets a
	// deadline, so neither the scheduler nor a system actor's answer can ever
	// apply its default by itself.
	return appendGate(s, in, runID, contract.GateKindFailure, question, opts, spec.DefaultOption, nil, ctx, env, ids, closeRun)
}

// gateAllowedActors is the configured list of actors who may answer a gate of
// this kind; the gate keeps it.
func gateAllowedActors(kind contract.GateKind, cfg contract.Config) ([]contract.ActorName, error) {
	var configured []contract.ActorName
	switch kind {
	case contract.GateKindDecision:
		configured = cfg.Gates.AllowedActors.Decision
	case contract.GateKindFailure:
		configured = cfg.Gates.AllowedActors.Failure
	default:
		return nil, errors.New("task: unknown gate kind " + string(kind))
	}
	if len(configured) == 0 {
		return nil, errors.New("task: no actor is configured for gate kind " + string(kind))
	}
	for _, a := range configured {
		if !validGateAllowedActor(a) {
			return nil, errors.New("task: invalid configured gate actor " + string(a))
		}
	}
	return slices.Clone(configured), nil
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
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	actors, err := gateAllowedActors(kind, env.Config)
	if err != nil {
		return Output{}, err
	}
	gateID := ids.Next()
	gate := contract.GateRecord{
		ID:            gateID,
		TaskID:        s.Task.Record.ID,
		StageRunID:    ptr(runID),
		Kind:          kind,
		State:         contract.GateStateOpen,
		Question:      question,
		Options:       slices.Clone(opts),
		DefaultOption: defaultOpt,
		Deadline:      copyPtr(deadline),
		AllowedActors: actors,
		OpenedAt:      in.Event.Ts,
		Context:       cloneContext(ctx),
	}
	s.Gates = append(s.Gates, gate)

	from := s.Task.Record.State
	s.Task.Record.State = contract.TaskStateBlocked
	s.Task.Record.UpdatedAt = in.Event.Ts

	gateEv := makeDerived(in, ids, contract.EventKindGateOpened, nil, contract.EventPayloadGateOpened{
		GateID:        gateID,
		Kind:          kind,
		Question:      question,
		Options:       slices.Clone(opts),
		DefaultOption: defaultOpt,
		Deadline:      copyPtr(deadline),
		AllowedActors: slices.Clone(actors),
		Context:       cloneContext(ctx),
	})
	taskEv := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:   &from,
		To:     contract.TaskStateBlocked,
		Cause:  contract.StateCauseGateOpened,
		GateID: ptr(gateID),
	})
	return Output{State: s, Derived: []Derived{gateEv, taskEv}, CloseRun: closeRun}, nil
}

func applyRetryLadder(
	s State,
	in Input,
	inTS time.Time,
	rIdx int,
	class contract.FailureClass,
	sig *contract.SHA256,
	resetsAt *contract.Timestamp,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	cur := s.Runs[rIdx].Record
	streak := consecutiveFailures(s.Runs[:rIdx+1], s.Gates, cur.Stage)
	gateOut := func() (Output, error) {
		ctx := contract.Context{
			Source:           contract.ContextSourceRetryLadder,
			FailureClass:     ptr(class),
			FailureSignature: copyPtr(sig),
			StageRunID:       ptr(cur.ID),
		}
		return openFailureGate(s, in, inTS, cur.ID, string(cur.Stage)+" failed with "+string(class), ctx, env, ids, closeRun)
	}
	if breakerTripped(streak, class, sig) {
		return gateOut()
	}
	stageDef, ok := env.Graph.Stage(cur.Stage)
	if !ok {
		return Output{}, errors.New("task: stage " + string(cur.Stage) + " not in graph")
	}
	retry := func(retryAfter *contract.Timestamp, resumedFrom *contract.UUID) Output {
		inputs := contract.EventPayloadStageRunCreatedInputs{PreviousFailure: ptr(class)}
		s.Task.Record.UpdatedAt = in.Event.Ts
		run, ev := newStageRun(&s, in, stageDef, inputs, retryAfter, resumedFrom, ids)
		s.Runs = append(s.Runs, run)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}
	}

	switch class {
	case contract.FailureClassLimit:
		if resetsAt == nil {
			return gateOut()
		}
		return retry(copyPtr(resetsAt), ptr(cur.ID)), nil
	case contract.FailureClassTransient:
		n := countLeadingClass(streak, contract.FailureClassTransient)
		if n > len(env.Config.Retry.TransientBackoffS) {
			return gateOut()
		}
		ra, err := addSecondsChecked(inTS, env.Config.Retry.TransientBackoffS[n-1])
		if err != nil {
			return Output{}, err
		}
		return retry(&ra, nil), nil
	case contract.FailureClassStalled, contract.FailureClassLost, contract.FailureClassSpawnError,
		contract.FailureClassGitFetchTimeout, contract.FailureClassCapacityLost:
		doRetry, resume, err := sessionLossAction(cur.Kind, countLeadingSessionLoss(streak), env.Config.Retry.ResumeAttempts)
		if err != nil {
			return Output{}, err
		}
		if !doRetry {
			return gateOut()
		}
		if resume {
			return retry(nil, ptr(cur.ID)), nil
		}
		return retry(nil, nil), nil
	case contract.FailureClassAuth, contract.FailureClassBudgetExhausted, contract.FailureClassInvalidOutput,
		contract.FailureClassProtocolError, contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled:
		return gateOut()
	default:
		return Output{}, errors.New("task: unknown failure class " + string(class))
	}
}

func breakerTripped(streak []contract.StageRunRecord, class contract.FailureClass, sig *contract.SHA256) bool {
	if class == contract.FailureClassLimit || class == contract.FailureClassAuth || sig == nil || len(streak) < 2 {
		return false
	}
	prev := streak[1]
	return prev.FailureClass != nil && *prev.FailureClass == class &&
		prev.FailureSignature != nil && *prev.FailureSignature == *sig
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
	case contract.FailureClassStalled, contract.FailureClassLost, contract.FailureClassSpawnError,
		contract.FailureClassGitFetchTimeout, contract.FailureClassCapacityLost:
		return true
	case contract.FailureClassLimit, contract.FailureClassAuth, contract.FailureClassTransient,
		contract.FailureClassBudgetExhausted, contract.FailureClassInvalidOutput, contract.FailureClassProtocolError,
		contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled:
		return false
	default:
		return false
	}
}

func applyCapacityObserved(s State, in Input, p contract.EventPayloadStageRunCapacityObserved, env Env, ids IDSource) (Output, error) {
	if err := validateObservation(p.Capacity); err != nil {
		return Output{}, err
	}
	if s.Task == nil || in.Event.StageRunID == nil {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown task or run"), nil
	}
	rIdx := findRunIndex(s.Runs, *in.Event.StageRunID)
	if rIdx < 0 {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown run"), nil
	}
	r := &s.Runs[rIdx]
	if !matchesRunRef(r.Record, p.Capacity.Ref) {
		return reject(s, in, ids, contract.RejectReasonStaleRun, "broker reference does not match run"), nil
	}

	// A terminal run whose stored observation is settled keeps it.
	stored := r.Record.Capacity
	if isTerminalRun(r.Record.State) && stored != nil && stored.Settled {
		return Output{State: s}, nil
	}
	// Replace iff none stored or (generation, version) strictly higher.
	if stored != nil && (p.Generation < r.CapacityGen || (p.Generation == r.CapacityGen && p.Capacity.Version <= stored.Version)) {
		return Output{State: s}, nil
	}

	r.Record.Capacity = cloneObservation(&p.Capacity)
	r.CapacityGen = p.Generation

	if isCapacityLost(r.Record.State, p.Capacity) {
		cmd, err := makeStopJobCommand(in, r.Record.ID, contract.StopCauseCapacityLost, env.Config.Limits.StopGraceS, ids)
		if err != nil {
			return Output{}, err
		}
		r.Record.State = contract.StageRunStateStopping
		r.Record.StopCause = ptr(contract.StopCauseCapacityLost)
		s.Task.Record.UpdatedAt = in.Event.Ts
		return Output{State: s, Commands: []Command{cmd}}, nil
	}
	return Output{State: s}, nil
}

// isCapacityLost is the loss rule of event.v1: in starting or running, a lost
// reservation stops the run unless faro released it itself.
func isCapacityLost(state contract.StageRunState, v contract.BrokerObservation) bool {
	if state != contract.StageRunStateStarting && state != contract.StageRunStateRunning {
		return false
	}
	switch v.Status {
	case contract.BrokerStatusWaiting, contract.BrokerStatusHeld, contract.BrokerStatusEnded:
		return false
	case contract.BrokerStatusLost:
		return v.Reason == nil || *v.Reason != contract.BrokerReasonReleased
	default:
		return true
	}
}

func matchesRunRef(rec contract.StageRunRecord, ref contract.BrokerRef) bool {
	if known, ok := knownRunRef(rec); ok {
		return sameRef(known, ref)
	}
	// A first observation is allowed only while the request is still unresolved
	// (started_at is null) and the run is starting or stopping.
	return rec.StartedAt == nil && (rec.State == contract.StageRunStateStarting || rec.State == contract.StageRunStateStopping)
}
