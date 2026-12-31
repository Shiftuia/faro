package task

import (
	"errors"
	"slices"
	"strconv"
	"strings"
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
		(r.Record.StopCause == nil || *r.Record.StopCause == contract.StopCauseCapacityLost) {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "stopped requires stop_cause cancel, halted or not_placed"), nil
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
	// A halt is no outcome of the run's own: whatever it reports, it ends stopped and its stage starts again.
	// A delivery that reports anything but stopped did reach its target: its own report stands (a push
	// is never replayed blind), and the next stage waits for the halt to clear.
	if r.Record.StopCause != nil && *r.Record.StopCause == contract.StopCauseHalted && !recordedCancel &&
		(r.Record.Kind != contract.StageKindDeliver || p.State == contract.TerminalStageRunStateStopped) {
		p.Invocations, p.Transcript = keptInvs, keptTranscript
		recordRunStopped(&r.Record, in.Event.Ts, p)
		return requeueHalted(s, in, r.Record.Stage, closeRun, ids), nil
	}
	// A declined check is no outcome either: it ends here whatever it reports, and a fresh run of the stage waits to be
	// placed, with no failure, retry or gate.
	if r.Record.StopCause != nil && *r.Record.StopCause == contract.StopCauseNotPlaced && !recordedCancel {
		p.Invocations, p.Transcript = keptInvs, keptTranscript
		recordRunStopped(&r.Record, in.Event.Ts, p)
		return requeueUnplaced(s, in, stageDef, closeRun, ids), nil
	}
	if !metaOK {
		recordRunProtocolError(&r.Record, in.Event.Ts, p.RunningS, keptInvs, keptTranscript,
			"the run's end reported a malformed invocation record or transcript pointer")
		if recordedCancel {
			ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
			return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
		}
		return applyRetryLadder(s, in, inTS, rIdx, contract.FailureClassProtocolError, nil, nil, env, ids, closeRun)
	}

	switch p.State {
	case contract.TerminalStageRunStateSucceeded:
		if !validateSucceededResult(stageDef, *p.Result, s.Gates, s.Runs, env) {
			// A report that does not fit its stage or gate.v1 takes the invalid_output path.
			recordRunInvalidOutput(&r.Record, in.Event.Ts, p, unfitReason(r.Record.Stage, *p.Result))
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
		if IsProbe(s.Task.Record.Spec) {
			// Whatever it answered, a probe has done its work: the stream's usage is on the account already.
			ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
			return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
		}
		return followSuccessEdge(s, in, inTS, r.Record, *p.Result, env, ids, closeRun)

	case contract.TerminalStageRunStateFailed:
		class := p.Failure.Class
		resetsAt := LimitResetsAt(env.Config, r.Record.Route, p.Failure, inTS)
		// A limit that leaves another account or candidate to try moves the stage on to it at
		// once, fresh, whatever it says about its reset; none left, the reset decides.
		failover := class == contract.FailureClassLimit && routeRemains(env, s, r.Record, avoidAfter(s.Runs[:rIdx], r.Record))
		if failover {
			resetsAt = nil
		}
		// A limit failure counts as protocol_error unless resets_at > ts.
		if class == contract.FailureClassLimit && !failover {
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

// requeueHalted returns the task of a halted run to the queue at that run's stage with its enqueue
// position kept. No failure, retry or gate is recorded (INV-14).
func requeueHalted(s State, in Input, stage contract.Key, closeRun *CloseRun, ids IDSource) Output {
	from := s.Task.Record.State
	s.Task.Record.State = contract.TaskStateQueued
	s.Task.Record.CurrentStage = ptr(stage)
	s.Task.Record.PendingIntent = nil
	s.Task.Record.UpdatedAt = in.Event.Ts
	ev := makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From: &from, To: contract.TaskStateQueued, Cause: contract.StateCauseHalted,
	})
	return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}
}

// requeueUnplaced derives the fresh run of a not_placed check's stage; the task stays running.
func requeueUnplaced(s State, in Input, stageDef contract.WorkTypeStage, closeRun *CloseRun, ids IDSource) Output {
	s.Task.Record.UpdatedAt = in.Event.Ts
	run, ev := newStageRun(&s, in, stageDef, gateResumeInputs(s, stageDef.ID), nil, nil, ids)
	s.Runs = append(s.Runs, run)
	return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}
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
		if po := p.Failure.PartialOutput; po != nil && po.ProtectedEdit != nil && p.Failure.Class != contract.FailureClassPermissionViolation {
			return errors.New("task: protected_edit on a partial_output of a " + string(p.Failure.Class) + " end")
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
//
// It reads the task's runs because a test return's answer is valid only while a return is outstanding:
// the writer and applyEnded must decide with the same history.
func ResultFits(g *graph.Graph, gates []contract.GateRecord, runs []Run, stage contract.Key, res contract.EventPayloadStageRunEndedResult) (bool, error) {
	stageDef, ok := g.Stage(stage)
	if !ok {
		return false, errors.New("task: stage " + string(stage) + " not in graph")
	}
	return validateSucceededResult(stageDef, res, gates, runs, Env{Graph: g}), nil
}

// validateSucceededResult is the envelope check (X-3): the stage's schema id, an edge for the
// routing key, a body status equal to it and, exactly on a decision edge, a valid envelope
// question. It reads nothing else of an agent's body; a fresh deliver result is always
// delivery.v2 and is checked in full, as before (a stored delivery.v1 result stays valid history
// under validateStageRunRecord, X-57).
func validateSucceededResult(stageDef contract.WorkTypeStage, res contract.EventPayloadStageRunEndedResult, gates []contract.GateRecord, runs []Run, env Env) bool {
	switch stageDef.Kind {
	case contract.StageKindExecute:
		if stageDef.Agent == nil ||
			(res.Schema != stageDef.Agent.ResultSchema && res.Schema != contract.OutputContractFaroResultProtectedEditV1) {
			return false
		}
	case contract.StageKindDeliver:
		if res.Schema != contract.OutputContractFaroDeliveryV2 {
			return false
		}
	case contract.StageKindCheck:
		if stageDef.Check == nil || res.Schema != contract.OutputContractFaroResultCheckV1 {
			return false
		}
	case contract.StageKindIntegrate:
		if stageDef.Integrate == nil || res.Schema != contract.OutputContractFaroResultIntegrateV5 {
			return false
		}
	case contract.StageKindHuman:
		return false // no run, so no result
	default:
		return false
	}
	to, ok := env.Graph.Next(stageDef.ID, res.RoutingKey)
	if !ok {
		return false
	}
	statusStr, ok := res.Body["status"].(string)
	if !ok || statusStr != string(res.RoutingKey) {
		return false
	}
	switch stageDef.Kind {
	case contract.StageKindExecute:
		if res.Schema == contract.OutputContractFaroResultProtectedEditV1 {
			return handedEditFits(env.Graph, stageDef, runs, res)
		}
		return outcomeFits(env.Graph, stageDef, runs, res) &&
			validEnvelopeQuestion(res.Body, to.Gate, env.Graph.DecisionAutoDefault())
	case contract.StageKindDeliver:
		targetStr, ok := res.Body["target"].(string)
		if !ok || stageDef.Deliver == nil || targetStr != string(stageDef.Deliver.Target) {
			return false
		}
		if err := validateDeliveryResultBody(map[string]any(res.Body)); err != nil {
			return false
		}
		if to.Gate != nil {
			switch *to.Gate {
			case contract.GateKindFailure:
				rejStr, ok := res.Body["rejection"].(string)
				return ok && validKey(rejStr)
			case contract.GateKindDecision, contract.GateKindAction:
				return false
			default:
				return false
			}
		}
		return true
	case contract.StageKindCheck:
		// The body is faro's own, built by the worker, never an agent's or a Deliverer's: no
		// decision edge is possible, and the edge/status check above already covers it.
		return true
	case contract.StageKindIntegrate:
		// Faro's own body as well; what core routes on beyond status is that a conflict names its paths, a landing
		// names the commit it landed and the check it reuses (the one its job named: no other check passed that
		// tree), and an unchecked run records the tip it names as its output for the merged check.
		switch contract.IntegrateStatus(statusStr) {
		case contract.IntegrateStatusConflict, contract.IntegrateStatusConflictProtected:
			paths, _ := res.Body["paths"].([]any)
			return len(paths) > 0
		case contract.IntegrateStatusLanded:
			checked := latestPassedAmong(runs, stageDef.InputFrom)
			return res.Body["commit"] != nil && checked != nil && stringField(res.Body, "checked_by") == string(checked.ID)
		case contract.IntegrateStatusUnchecked:
			tip := stringField(res.Body, "tip")
			return stringField(res.Body, "commit") != "" && tip != "" && res.Output != nil && string(res.Output.Commit) == tip
		case contract.IntegrateStatusSkipped:
			return true
		default:
			return false
		}
	case contract.StageKindHuman:
		return false
	default:
		return false
	}
}

// validEnvelopeQuestion requires the envelope question to be present and valid exactly on an edge
// to a decision gate, and absent (null, or the member missing) on every other edge.
func validEnvelopeQuestion(body contract.EventPayloadStageRunEndedResultBody, gate *contract.GateKind, allowFixedAutoDefault bool) bool {
	isDecision := gate != nil && *gate == contract.GateKindDecision
	if !isDecision {
		return body["question"] == nil
	}
	_, _, _, ok := parseEnvelopeQuestion(body, allowFixedAutoDefault)
	return ok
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
	rec.Output = cloneOutput(p.Result.Output)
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
	rec.FailureDetail = nil
	// The worker sets it on the ends that keep a tree (limit, budget_exhausted, a size-refused harvest, a protected
	// refusal); the class this
	// run ends as may differ (a limit with no route or reset left counts as protocol_error), and the stage's work is
	// still its partial.
	if p.Failure != nil {
		rec.PartialOutput = clonePartial(p.Failure.PartialOutput)
		rec.FailureDetail = failureDetail(class, p.Failure)
	}
}

// recordRunInvalidOutput records an unfit result as the run's end; reason is core's own account of why it did not fit,
// as the worker named no validator error.
func recordRunInvalidOutput(rec *contract.StageRunRecord, ts contract.Timestamp, p contract.EventPayloadStageRunEnded, reason string) {
	recordRunCommon(rec, ts, p)
	rec.State = contract.StageRunStateFailed
	rec.FailureClass = ptr(contract.FailureClassInvalidOutput)
	rec.FailureSignature = nil
	rec.FailureDetail = cutDetail(reason)
	rec.ResultSchema = nil
	rec.Result = nil
	rec.RoutingKey = nil
	rec.TreeSHA = nil
	rec.Output = nil
}

func recordRunProtocolError(
	rec *contract.StageRunRecord,
	ts contract.Timestamp,
	runningS int,
	invocations []contract.Invocation,
	transcript *contract.TranscriptRef,
	reason string,
) {
	rec.EndedAt = ptr(ts)
	rec.RunningS = runningS
	rec.Invocations = invocations
	confirmSession(rec)
	rec.Transcript = transcript
	rec.State = contract.StageRunStateFailed
	rec.FailureClass = ptr(contract.FailureClassProtocolError)
	rec.FailureSignature = nil
	rec.FailureDetail = cutDetail(reason)
	rec.ResultSchema = nil
	rec.Result = nil
	rec.RoutingKey = nil
	rec.TreeSHA = nil
	rec.Output = nil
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
	rIdx := findRunIndex(s.Runs, ended.ID)
	if integrate, shared := redSharedTip(env.Graph, s.Runs, rIdx); shared {
		return splitBatch(s, in, integrate, env, ids, closeRun)
	}
	if maxTraversals, exhausted, bounded := env.Graph.Bound(ended.Stage, res.RoutingKey); bounded {
		if n := countSucceededOnOutcome(env.Graph, s.Runs, ended.Stage, res.RoutingKey); n > maxTraversals {
			return followExhaustedEdge(s, in, inTS, ended, res.RoutingKey, maxTraversals, exhausted, env, ids, closeRun)
		}
	}
	if to.Stage != nil {
		stageDef, ok := env.Graph.Stage(*to.Stage)
		if !ok {
			return Output{}, errors.New("task: target stage " + string(*to.Stage) + " not in graph")
		}
		s.Task.Record.CurrentStage = copyPtr(to.Stage)
		s.Task.Record.UpdatedAt = in.Event.Ts
		run, ev := newStageRun(&s, in, stageDef, contract.EventPayloadStageRunCreatedInputs{}, nil, nil, ids)
		if isLandingStage(env.Graph, stageDef) {
			run.Batch = s.Runs[rIdx].Batch
		}
		s.Runs = append(s.Runs, run)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	}
	if to.End != nil {
		deliveryRef, err := deliveryRefFromResult(s, res, env)
		if err != nil {
			return Output{}, err
		}
		ev := endTask(&s, in, *to.End, deliveryRef, ids)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	}
	if to.Gate != nil {
		return openGateFromResult(s, in, inTS, ended.ID, ended.Stage, *to.Gate, res, env, ids, closeRun)
	}
	return Output{}, errors.New("task: edge has no target")
}

// endTask closes the task done with outcome code, the one state change a graph end and a declared failure end share.
func endTask(s *State, in Input, code contract.OutcomeCode, deliveryRef *string, ids IDSource) Derived {
	from := s.Task.Record.State
	outcome := &contract.Outcome{Code: code, DeliveryRef: deliveryRef}
	s.Task.Record.State = contract.TaskStateDone
	s.Task.Record.PendingIntent = nil
	s.Task.Record.Outcome = outcome
	s.Task.Record.ClosedAt = ptr(in.Event.Ts)
	s.Task.Record.UpdatedAt = in.Event.Ts
	return makeDerived(in, ids, contract.EventKindTaskStateChanged, nil, contract.EventPayloadTaskStateChanged{
		From:    &from,
		To:      contract.TaskStateDone,
		Cause:   contract.StateCauseGraphEnd,
		Outcome: cloneOutcome(outcome),
	})
}

// questionMaxRunes is gate.v1's question bound (gates-and-owner-controls: "A failed check").
const questionMaxRunes = 4000

// checkFailureQuestion names stage and its check's own exit, then as many of tail's trailing
// lines as fit the question's bound.
func checkFailureQuestion(stage contract.Key, body contract.EventPayloadStageRunEndedResultBody, tail string) string {
	head := string(stage) + " failed its check (" + checkExitDescription(body) + "):\n\n"
	return head + trailingLines(tail, questionMaxRunes-utf8.RuneCountInString(head))
}

// checkExitDescription reads a stored check result's own exit facts: a timeout, else a signal's
// name, else the command's exit code.
func checkExitDescription(body contract.EventPayloadStageRunEndedResultBody) string {
	if timedOut, _ := body["timed_out"].(bool); timedOut {
		return "timeout"
	}
	if sig, ok := body["signal"].(string); ok && sig != "" {
		return "signal " + sig
	}
	// A stored result's exit_code decodes as encoding/json.Number (core imports neither, INV-1),
	// whose own String is its literal decimal text; a plain float64 stays read too.
	if n, ok := body["exit_code"].(interface{ String() string }); ok {
		return "exit " + n.String()
	}
	if code, ok := body["exit_code"].(float64); ok {
		return "exit " + strconv.Itoa(int(code))
	}
	return "no exit code"
}

// trailingLines is text's own trailing lines that together fit maxRunes, whole wherever they can
// be, cut to a rune boundary from its very end when even the last line alone does not fit.
func trailingLines(text string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	// A log's own trailing newline splits into a final empty line, which would otherwise consume
	// the kept budget and crowd out the real last line's own fallback trim.
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	kept, used := 0, 0
	for i := len(lines) - 1; i >= 0; i-- {
		add := utf8.RuneCountInString(lines[i])
		if kept > 0 {
			add++ // the newline joining it to what is already kept
		}
		if used+add > maxRunes {
			break
		}
		used += add
		kept++
	}
	if kept == 0 {
		runes := []rune(lines[len(lines)-1])
		if len(runes) > maxRunes {
			runes = runes[len(runes)-maxRunes:]
		}
		return string(runes)
	}
	return strings.Join(lines[len(lines)-kept:], "\n")
}

// deliveryRefFromResult names what an ending task delivered: a delivery.v2 result's own branch at its
// commit; for an integrate result, the branch the owner still has to merge when it was skipped (the newest
// delivered run's) and the main branch at the landed commit when it landed.
func deliveryRefFromResult(s State, res contract.EventPayloadStageRunEndedResult, env Env) (*string, error) {
	ref, commit := "", ""
	if res.Schema == contract.OutputContractFaroDeliveryV2 {
		ref, commit = stringField(res.Body, "ref"), stringField(res.Body, "commit")
	}
	if res.Schema == contract.OutputContractFaroResultIntegrateV5 {
		switch res.Body["status"] {
		case "landed":
			ref, commit = mainBranchOf(s, env), stringField(res.Body, "commit")
		case "skipped":
			ref, commit = deliveredRef(s.Runs)
		}
	}
	if ref == "" || commit == "" {
		return nil, nil
	}
	v := ref + "@" + commit
	if utf8.RuneCountInString(v) > outcomeDeliveryRefMaxRunes {
		return nil, errors.New("task: delivery reference exceeds outcome.delivery_ref bound")
	}
	return &v, nil
}

func stringField(body map[string]any, key string) string {
	v, _ := body[key].(string)
	return v
}

// mainBranchOf is the main branch of the task's first repo in the config; empty when it names none.
func mainBranchOf(s State, env Env) string {
	if len(s.Task.Record.Spec.Repos) == 0 {
		return ""
	}
	for _, r := range env.Config.Repos {
		if r.ID == s.Task.Record.Spec.Repos[0].RepoID {
			return string(r.MainBranch)
		}
	}
	return ""
}

func openGateFromResult(
	s State,
	in Input,
	inTS time.Time,
	runID contract.UUID,
	stage contract.Key,
	kind contract.GateKind,
	res contract.EventPayloadStageRunEndedResult,
	env Env,
	ids IDSource,
	closeRun *CloseRun,
) (Output, error) {
	switch kind {
	case contract.GateKindAction:
		return Output{}, errors.New("task: an action gate comes from entering a human stage, never from a result")
	case contract.GateKindDecision:
		if graph.IsProtectedHandoff(res.RoutingKey) {
			return openProtectedEditGate(s, in, inTS, runID, stage, res, env, ids, closeRun)
		}
		return openDecisionGate(s, in, inTS, runID, res.Body, env, ids, closeRun)
	case contract.GateKindFailure:
		switch res.Schema {
		case contract.OutputContractFaroDeliveryV2:
			rejStr, _ := res.Body["rejection"].(string)
			rej := contract.Key(rejStr)
			if !validKey(rejStr) {
				return Output{}, errors.New("task: invalid delivery rejection " + rejStr)
			}
			ctx := contract.Context{
				Source:            contract.ContextSourceDeliver,
				DeliveryRejection: &rej,
				StageRunID:        ptr(runID),
			}
			question := "deliver rejected: " + string(rej)
			return openFailureGate(s, in, inTS, runID, question, ctx, env, ids, closeRun)
		case contract.OutputContractFaroResultCheckV1:
			tail, _ := res.Body["log_tail"].(string)
			ctx := contract.Context{
				Source:     contract.ContextSourceCheck,
				LogTail:    &tail,
				StageRunID: ptr(runID),
			}
			return openFailureGate(s, in, inTS, runID, checkFailureQuestion(stage, res.Body, tail), ctx, env, ids, closeRun)
		case contract.OutputContractFaroResultIntegrateV5, contract.OutputContractFaroResultProtectedEditV1:
			// Their failure gate comes from an exhausted edge bound, never from a gate edge.
			return Output{}, errors.New("task: an integrate or protected-edit result opens no failure gate of its own")
		default:
			return Output{}, errors.New("task: gate kind failure names an unsupported result schema " + string(res.Schema))
		}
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
	fixed, err := fixedGateOption(kind, defOpt)
	return err == nil && !fixed.NeedsExtendBudgetS
}

// parseEnvelopeQuestion decodes and validates the envelope question of an agent body (the
// generated envelope-question validator), returning its text, resolved options (agent-supplied
// when the decision gate's table says agent_default, else the gate's own fixed table) and default
// option.
func parseEnvelopeQuestion(body contract.EventPayloadStageRunEndedResultBody, allowFixedAutoDefault bool) (string, []contract.Option, contract.Key, bool) {
	spec, ok := gateKindTable(contract.GateKindDecision)
	if !ok {
		return "", nil, "", false
	}
	qMap, ok := body["question"].(map[string]any)
	if !ok || len(qMap) != 3 {
		return "", nil, "", false
	}
	qText, ok := qMap["text"].(string)
	if !ok || !validQuestionText(qText) {
		return "", nil, "", false
	}
	defStr, ok := qMap["default_option"].(string)
	if !ok || !validQuestionDefaultOption(defStr) {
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
		if !ok1 || !ok2 || !validQuestionOptionID(id) || !validQuestionOptionLabel(label) {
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
	if !validQuestionOptions(optionIDs, defStr, allowFixedAutoDefault) {
		return "", nil, "", false
	}
	if !spec.AgentDefault {
		// Fixed-default mode supplies the entire option list and default from the generated table.
		opts := decisionOptions(spec, contract.ContextSourceAgentBlocked)
		if _, found := findGateOption(opts, spec.DefaultOption); !found {
			return "", nil, "", false
		}
		return qText, opts, spec.DefaultOption, true
	}
	opts := append(agentOpts, decisionOptions(spec, contract.ContextSourceAgentBlocked)...)
	return qText, opts, contract.Key(defStr), true
}

// decisionOptions are the fixed options of the decision gate kind a gate opened from source offers: every decision
// gate offers the table's stopping option, and a protected_edit gate offers the owner's resume option beside it, which
// gate.v1 offers on no other (the generated table names no source, so the effect tells them apart).
func decisionOptions(spec contract.GateKindSpec, source contract.ContextSource) []contract.Option {
	opts := make([]contract.Option, 0, len(spec.FixedOptions))
	for _, fo := range spec.FixedOptions {
		if source == contract.ContextSourceProtectedEdit || fo.Effect == contract.GateEffectCancel {
			opts = append(opts, contract.Option{ID: fo.ID, Label: fo.Label, Effect: fo.Effect})
		}
	}
	return opts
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
	qText, opts, defOpt, ok := parseEnvelopeQuestion(body, allowFixedAutoDefault)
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
	return appendGate(s, in, &runID, contract.GateKindDecision, qText, opts, defOpt, deadline, ctx, env, ids, closeRun)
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
	spec, ok := gateKindTable(contract.GateKindFailure)
	if !ok {
		return Output{}, errors.New("task: missing failure gate spec")
	}
	// A rebase offers itself only on a check run's gate: the other stages have no recorded tree to rebase.
	onCheck := false
	if idx := findRunIndex(s.Runs, runID); idx >= 0 {
		onCheck = s.Runs[idx].Record.Kind == contract.StageKindCheck
	}
	opts := make([]contract.Option, 0, len(spec.FixedOptions))
	for _, fo := range failureOptionOrder(spec.FixedOptions, ctx.Source) {
		if fo.Effect == contract.GateEffectRebaseResume && !onCheck {
			continue
		}
		// One more traversal exists only where an exhausted edge opened the gate.
		if fo.Effect == contract.GateEffectEdgeResume && ctx.Source != contract.ContextSourceEdgeBound {
			continue
		}
		if !optionOfSource(fo.ID, ctx.Source) {
			continue
		}
		opts = append(opts, contract.Option{
			ID:     fo.ID,
			Label:  fo.Label,
			Effect: fo.Effect,
		})
	}
	// R-8: a failure gate waits for an allowed actor; it never gets a deadline, so neither the scheduler nor a system
	// actor's answer can ever apply its default by itself. The default every gate shows but a protected partial's is
	// the stopping one; reject_protected is only shown, because Deadline answers lets cancel alone apply itself.
	def := spec.DefaultOption
	if ctx.Source == contract.ContextSourceProtectedPartial {
		def = contract.Key(contract.OptionsFailureRejectProtected)
	} else if !isAutoApplicableDefault(contract.GateKindFailure, opts, def) {
		return Output{}, errors.New("task: failure gate default is not a stopping auto-default")
	}
	return appendGate(s, in, &runID, contract.GateKindFailure, question, opts, def, nil, ctx, env, ids, closeRun)
}

// optionOfSource is whether a failure gate of source offers option id: the two protected answers exist only on a
// protected_partial gate, which offers nothing else but cancel.
func optionOfSource(id contract.Key, source contract.ContextSource) bool {
	protectedAnswer := id == contract.Key(contract.OptionsFailureApproveProtected) || id == contract.Key(contract.OptionsFailureRejectProtected)
	if source == contract.ContextSourceProtectedPartial {
		return protectedAnswer || id == contract.Key(contract.OptionsFailureCancel)
	}
	return !protectedAnswer
}

// failureOptionOrder is the failure gate's fixed options in the order a gate of source offers them: the contract's,
// except that a protected_partial gate offers its answers before cancel.
func failureOptionOrder(fixed []contract.GateKindOptionSpec, source contract.ContextSource) []contract.GateKindOptionSpec {
	if source != contract.ContextSourceProtectedPartial {
		return fixed
	}
	ordered := slices.Clone(fixed)
	slices.SortStableFunc(ordered, func(a, b contract.GateKindOptionSpec) int {
		return rankCancelLast(a) - rankCancelLast(b)
	})
	return ordered
}

func rankCancelLast(o contract.GateKindOptionSpec) int {
	if o.Effect == contract.GateEffectCancel {
		return 1
	}
	return 0
}

// gateAllowedActors is the configured list of actors who may answer a gate of
// this kind; the gate keeps it.
func gateAllowedActors(kind contract.GateKind, cfg contract.Config) ([]contract.ActorName, error) {
	var configured []contract.ActorName
	switch kind {
	case contract.GateKindDecision, contract.GateKindAction:
		// Both are the owner's say, so action gates take the decision actors.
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

// appendGate opens a gate and blocks the task on it; runID is nil for a gate no stage run opened.
func appendGate(
	s State,
	in Input,
	runID *contract.UUID,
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
		StageRunID:    copyPtr(runID),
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

// maxSecretFindings is gate.v1's secret_findings bound.
const maxSecretFindings = 50

// secretFindings is the first maxSecretFindings findings the validator errors of a secret_in_output end carry, in
// its order: an error without start_line and rule_id (a verdict from before findings) is no finding.
func secretFindings(in Input, class contract.FailureClass) []contract.SecretFinding {
	p, ok := in.Payload.(contract.EventPayloadStageRunEnded)
	if !ok || class != contract.FailureClassSecretInOutput || p.Failure == nil {
		return nil
	}
	var out []contract.SecretFinding
	for _, e := range p.Failure.ValidatorErrors {
		if e.StartLine == nil || e.RuleID == nil || len(out) == maxSecretFindings {
			continue
		}
		out = append(out, contract.SecretFinding{File: e.Path, StartLine: *e.StartLine, RuleID: *e.RuleID})
	}
	return out
}

// secretQuestion is head then one line per finding (file:line and rule, "commit message" for the empty file) while
// the question's bound holds, then how many it left out.
func secretQuestion(head string, findings []contract.SecretFinding) string {
	// reserve fits the "... and N more" line, whatever N.
	const reserve = 32
	var b strings.Builder
	b.WriteString(head)
	used := utf8.RuneCountInString(head)
	for i, f := range findings {
		file := f.File
		if file == "" {
			file = "commit message"
		}
		line := "\n" + file + ":" + strconv.Itoa(f.StartLine) + " (" + f.RuleID + ")"
		used += utf8.RuneCountInString(line)
		if i > 0 && used+reserve > questionMaxRunes {
			b.WriteString("\n... and " + strconv.Itoa(len(findings)-i) + " more")
			break
		}
		b.WriteString(line)
	}
	return b.String()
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
	// A probe is one attempt: a second one would only spend the account's quota, and the next window retries it.
	if IsProbe(s.Task.Record.Spec) {
		ev := cancelTask(&s, in, contract.StateCauseCancelled, nil, ids)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	}
	// A task spec that lists the class in gate_on_failure keeps the owner's say, as a declaration without the end does.
	if env.Graph.EndsOnFailure(class) && !slices.Contains(s.Task.Record.Spec.GateOnFailure, class) {
		ev := endTask(&s, in, graph.FailedOutcome, nil, ids)
		return Output{State: s, Derived: []Derived{ev}, CloseRun: closeRun}, nil
	}
	// A protected refusal that kept its tree asks the owner at once, ahead of the breaker: it is no failure the agent
	// can correct by itself, and its answer, not a retry, decides the next attempt (task 70469).
	if class == contract.FailureClassPermissionViolation && cur.PartialOutput != nil && cur.PartialOutput.ProtectedEdit != nil {
		return openProtectedPartialGate(s, in, inTS, cur, env, ids, closeRun)
	}
	streak := consecutiveFailures(s.Runs[:rIdx+1], s.Gates, cur.Stage)
	gateOut := func() (Output, error) {
		ctx := contract.Context{
			Source:           contract.ContextSourceRetryLadder,
			FailureClass:     ptr(class),
			FailureSignature: copyPtr(sig),
			StageRunID:       ptr(cur.ID),
		}
		question := string(cur.Stage) + " failed with " + string(class)
		// What the refusal named (the count or bytes that tripped and the limit) is what the owner acts on.
		if class == contract.FailureClassHarvestRefused && cur.FailureDetail != nil {
			question += ": " + *cur.FailureDetail
		}
		// The owner extends a budget only knowing what the run spent of it.
		if class == contract.FailureClassBudgetExhausted {
			wallS, err := wallBudgetForTier(env.Config.Limits.WallBudgetS, s.Task.Record.Spec.Tier)
			if err != nil {
				return Output{}, err
			}
			question += " after " + strconv.Itoa(cur.RunningS) + " s of its " + strconv.Itoa(wallS+extendedBudgetS(s, rIdx)) + " s budget"
		}
		if findings := secretFindings(in, class); len(findings) > 0 {
			ctx.SecretFindings = findings
			question = secretQuestion(question, findings)
		}
		return openFailureGate(s, in, inTS, cur.ID, question, ctx, env, ids, closeRun)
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
	if breakerTripped(streak, class, sig) {
		return gateOut()
	}

	// A retry that waits or resumes is pinned to the account the run held; a reload may have removed or
	// disabled it, and admission cannot route a pin to an account that is gone (a scheduler error that ends
	// the daemon and refuses its restart). A fresh retry needs no account, so only a pin gates.
	pinGone := cur.Kind == contract.StageKindExecute && cur.Route != nil && !accountEnabled(env.Config, *cur.Route)

	switch class {
	case contract.FailureClassLimit:
		// No reset is a failover: the caller only leaves it so when another route remains.
		if resetsAt == nil {
			return retry(nil, nil), nil
		}
		if pinGone {
			return gateOut()
		}
		return retry(copyPtr(resetsAt), ptr(cur.ID)), nil
	case contract.FailureClassRouteIncompatible:
		// Another candidate on a switched-off or signed-out account is a wait, so any enabled account counts.
		if !candidateRemains(env, s, cur, refusedCandidates(s.Runs[:rIdx+1], s.Gates, cur.Stage),
			func(contract.Account) bool { return true }) {
			return gateOut()
		}
		return retry(nil, nil), nil
	case contract.FailureClassTransient:
		if pinGone {
			return gateOut()
		}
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
		if resume && !pinGone {
			return retry(nil, ptr(cur.ID)), nil
		}
		return retry(nil, nil), nil
	case contract.FailureClassInvalidOutput, contract.FailureClassPermissionViolation, contract.FailureClassHarvestRefused:
		// The agent can correct what the end named: one retry carries it, a second end of the class asks the owner.
		if countLeadingClass(streak, class) > 1 {
			return gateOut()
		}
		return retry(nil, nil), nil
	case contract.FailureClassAuth, contract.FailureClassBudgetExhausted, contract.FailureClassProtocolError,
		contract.FailureClassUnreconciled, contract.FailureClassToolchainMissing, contract.FailureClassSecretInOutput,
		contract.FailureClassRebaseConflict, contract.FailureClassMcpSignedOut:
		return gateOut()
	default:
		return Output{}, errors.New("task: unknown failure class " + string(class))
	}
}

// accountEnabled reports whether cfg configures route's account as enabled and of route's CLI, the
// pair admission requires of a pin.
func accountEnabled(cfg contract.Config, route contract.Route) bool {
	return slices.ContainsFunc(cfg.Routing.Accounts, func(a contract.Account) bool {
		return a.ID == route.AccountID && a.Enabled && a.CLI == route.CLI
	})
}

// maxFailureDetail is the longest previous_failure_detail, in characters (job.v1).
const maxFailureDetail = 1000

// agentCorrectable reports the classes whose end names what the agent can fix: the ladder retries them once and the
// retry's job carries the run's failure_detail. No other class hands its detail, a CLI's error text, to a prompt.
func agentCorrectable(class contract.FailureClass) bool {
	return class == contract.FailureClassInvalidOutput || class == contract.FailureClassPermissionViolation ||
		class == contract.FailureClassHarvestRefused
}

// failureDetail is why a run that ends as class failed, never empty: what the end named, one line per validator error
// (its path and keyword), else the end's own detail, else its typed facts; cut to the bound. A limit that ends as
// another class says so.
func failureDetail(class contract.FailureClass, f *contract.EventPayloadStageRunEndedFailure) *string {
	lines := make([]string, len(f.ValidatorErrors))
	for i, e := range f.ValidatorErrors {
		lines[i] = e.Keyword
		if e.Path != "" {
			lines[i] = e.Path + ": " + e.Keyword
		}
	}
	text := strings.Join(lines, "\n")
	if text == "" && f.Detail != nil {
		text = *f.Detail
	}
	if text == "" {
		text = failureFacts(f)
	}
	if f.Class == contract.FailureClassLimit && class != contract.FailureClassLimit {
		text = "limit with no reset ahead: " + text
	}
	return cutDetail(text)
}

// failureFacts is what an end that gave no reason still typed.
func failureFacts(f *contract.EventPayloadStageRunEndedFailure) string {
	facts := string(f.Class)
	if f.ErrorCode != nil {
		facts += ", error code " + *f.ErrorCode
	}
	if f.HTTPStatus != nil {
		facts += ", HTTP " + strconv.Itoa(*f.HTTPStatus)
	}
	if f.ExitCode != nil {
		facts += ", exit " + strconv.FormatInt(int64(*f.ExitCode), 10)
	}
	return facts
}

// cutDetail keeps the first maxFailureDetail characters of text, nil when none remain.
func cutDetail(text string) *string {
	if r := []rune(text); len(r) > maxFailureDetail {
		text = string(r[:maxFailureDetail])
	}
	if text == "" {
		return nil
	}
	return &text
}

// unfitReason is core's own account of a result its stage cannot follow: the facts it judged by, no part of the
// agent's body.
func unfitReason(stage contract.Key, res contract.EventPayloadStageRunEndedResult) string {
	return "the result of stage " + string(stage) + " does not fit it: schema " + string(res.Schema) + ", routing key " +
		string(res.RoutingKey) + ". It needs the stage's result schema, a routing key with an edge, a body status equal to it, " +
		"a question exactly on a decision edge, and the members its outcome's rules require and forbid."
}

func breakerTripped(streak []contract.StageRunRecord, class contract.FailureClass, sig *contract.SHA256) bool {
	// Refusals need no breaker: each retry drops a candidate, and the ladder gates when none is left.
	if class == contract.FailureClassLimit || class == contract.FailureClassAuth ||
		class == contract.FailureClassRouteIncompatible || sig == nil || len(streak) < 2 {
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
	case contract.StageKindDeliver, contract.StageKindCheck, contract.StageKindIntegrate:
		return n == 1, false, nil
	case contract.StageKindHuman:
		return false, false, errors.New("task: a human stage has no session")
	default:
		return false, false, errors.New("task: unknown stage kind " + string(kind))
	}
}

// consecutiveFailures returns failed runs of stage ending at the newest run (most recent first),
// stopping at any run of another stage, non-failed run, or a run that opened a gate. A run without an outcome
// (noOutcome) neither counts nor breaks the streak.
func consecutiveFailures(runs []Run, gates []contract.GateRecord, stage contract.Key) []contract.StageRunRecord {
	var out []contract.StageRunRecord
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.Stage == stage && noOutcome(rec) {
			continue
		}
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
		contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled, contract.FailureClassToolchainMissing,
		contract.FailureClassHarvestRefused, contract.FailureClassSecretInOutput, contract.FailureClassRebaseConflict,
		contract.FailureClassMcpSignedOut, contract.FailureClassRouteIncompatible:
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
		cause := contract.StopCauseCapacityLost
		if declined(r.Record, stored, p.Capacity) {
			cause = contract.StopCauseNotPlaced
		}
		cmd, err := makeStopJobCommand(in, r.Record.ID, cause, env.Config.Limits.StopGraceS, ids)
		if err != nil {
			return Output{}, err
		}
		r.Record.State = contract.StageRunStateStopping
		r.Record.StopCause = ptr(cause)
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

// declined reports the broker's refusal to grant a check at once: a starting check's reservation that ended on its
// wait timeout and was never held, before being the observation it replaces.
func declined(rec contract.StageRunRecord, before *contract.BrokerObservation, v contract.BrokerObservation) bool {
	return rec.Kind == contract.StageKindCheck && rec.State == contract.StageRunStateStarting &&
		(before == nil || before.Status == contract.BrokerStatusWaiting) &&
		v.Reason != nil && *v.Reason == contract.BrokerReasonTimeout
}

func matchesRunRef(rec contract.StageRunRecord, ref contract.BrokerRef) bool {
	if known, ok := knownRunRef(rec); ok {
		return sameRef(known, ref)
	}
	// A first observation is allowed only while the request is still unresolved
	// (started_at is null) and the run is starting or stopping.
	return rec.StartedAt == nil && (rec.State == contract.StageRunStateStarting || rec.State == contract.StageRunStateStopping)
}
