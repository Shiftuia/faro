package step3_test

// Input builders. Each returns a task.Input at the world's current time with the next seq. Payloads start from the
// contract examples where one exists, so they are schema-valid by construction (helpers check that too).

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

func (w *world) in(kind contract.EventKind, run *contract.UUID, actor contract.Actor, payload any) task.Input {
	return task.Input{Event: w.envelope(kind, run, actor), Payload: payload}
}

// byCommand sets the input's causation to a command attempt (a worker or dispatch result).
func byCommand(in task.Input, cmd contract.UUID) task.Input {
	in.Event.CausationID = ptr(cmd)
	in.Event.CausationKind = ptr(contract.EventRecordCausationKindCommand)
	in.Event.CausationAttempt = ptr(1)
	return in
}

func (w *world) submitted() task.Input {
	p := decodeAs[contract.EventPayloadTaskSubmitted](w.t, "faro/event.v1#/$defs/payload/task_submitted",
		mustJSON(w.t, decodeAs[contract.EventRecord](w.t, "faro/event.v1", exampleInstance(w.t, "event.task-submitted.json")).Payload))
	p.WorkType = loadResearch(w.t).Ref
	in := w.in(contract.EventKindTaskSubmitted, nil, randy, p)
	in.Event.IdempotencyKey = ptr(p.Spec.IdempotencyKey)
	return in
}

func (w *world) cancelled() task.Input {
	return w.in(contract.EventKindTaskCancelled, nil, randy, contract.EventPayloadTaskCancelled{Reason: "not needed any more"})
}

func (w *world) claimed(stage contract.Key) task.Input {
	return w.in(contract.EventKindTaskClaimed, nil, system, contract.EventPayloadTaskClaimed{
		Stage: stage, Wait: contract.WaitSplit{}, WaitedS: 0})
}

func (w *world) answered(gate contract.UUID, option contract.Key, actor contract.Actor) task.Input {
	return w.in(contract.EventKindGateAnswered, nil, actor, contract.EventPayloadGateAnswered{
		GateID: gate, Option: option, Reason: ptr(contract.ReasonText("answered in a test"))})
}

func (w *world) admitted(run contract.UUID, repoLease bool) task.Input {
	p := contract.EventPayloadStageRunAdmitted{Wait: contract.WaitSplit{}, WaitedS: 0}
	if repoLease {
		p.RepoLease = &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"}
	}
	if w.kindOf(run) == contract.StageKindExecute {
		p.Route = &contract.Route{CLI: contract.CLIClaude, Model: "claude-opus-5-5", Effort: contract.EffortHigh,
			AccountID: "claude-max", Source: contract.RouteSourceRoutingTable}
	}
	return w.in(contract.EventKindStageRunAdmitted, ptr(run), system, p)
}

// newLeaseRef is a lease ref for a run: a fresh lease id in a fixed session, request id = the run's start_job.
func (w *world) newLeaseRef(run contract.UUID) *contract.HostresLeaseRef {
	w.leases++
	return &contract.HostresLeaseRef{SessionID: uuid7(nsSession, 1), RequestID: string(w.startJob[run]),
		LeaseID: uuid7(nsLease, w.leases), Seq: contract.Seq(4000 + w.leases), Slice: nil}
}

func hex32(id contract.UUID) string { return strings.ReplaceAll(string(id), "-", "") }

// started reports what Prepare made; lease nil means "hostres answered that the request never landed" (V-4).
func (w *world) started(run contract.UUID, lease *contract.HostresLeaseRef) task.Input {
	p := contract.EventPayloadStageRunStarted{
		Unit: "faro-R" + hex32(run) + ".service", RunDir: contract.RelPath("runs/" + hex32(run)), Recovered: false,
		WorkspacePath: ptr(contract.AbsPath("/home/shiftuia/faro-ws/" + hex32(run))),
		TempDir:       ptr(contract.AbsPath("/var/tmp/faro/t3f9c0a1e")), HostresLease: lease,
		Process: &contract.EventPayloadStageRunStartedProcess{Pid: 81234, PidStartTime: 99887766,
			BootID: "0193a1b2-c3d4-7e5f-8a9b-000000000099"},
	}
	if w.kindOf(run) == contract.StageKindExecute {
		p.SessionID = ptr(string(uuid7(nsSession, 900)))
		p.CLIVersion = ptr("2.1.322")
		p.PromptSHA256 = ptr(contract.SHA256(strings.Repeat("b", 64)))
		p.AgentSkillsCommit = ptr(contract.GitSHA(strings.Repeat("a", 40)))
	}
	return byCommand(w.in(contract.EventKindStageRunStarted, ptr(run), worker, p), w.startJob[run])
}

// startedByStop is stage_run.started sent by the stop handler for a prepared run (G-1): causation = the stop_job.
func (w *world) startedByStop(run contract.UUID, lease *contract.HostresLeaseRef) task.Input {
	in := w.started(run, lease)
	in.Event.CausationID = ptr(w.stopJob[run])
	p := in.Payload.(contract.EventPayloadStageRunStarted)
	p.Recovered, p.Process = true, nil
	in.Payload = p
	return in
}

func researchBody(blocked bool) map[string]any {
	var body map[string]any
	src := `{"status":"done","title":"hostres reclaim after restart","summary":"Two phases.","document_md":"# Reclaim",
"sources":[{"kind":"repo_path","ref":"docs/adr/0001.md","note":"§8"}],
"findings":[{"finding":"No grant before phase B.","evidence":"§8","confidence":"high"}],"open_questions":[],"question":null}`
	if err := json.Unmarshal([]byte(src), &body); err != nil {
		panic(err)
	}
	if blocked {
		body["status"] = "blocked"
		body["question"] = map[string]any{"text": "Which repo is meant?", "default_option": "theirs",
			"options": []any{map[string]any{"id": "ours", "label": "Ours"}, map[string]any{"id": "theirs", "label": "Theirs"}}}
	}
	return body
}

func deliveryBody(rejection contract.DeliveryRejection) map[string]any {
	body := map[string]any{"target": "vault", "status": "delivered", "ref": "notes/2026-11-26-how-does-hostres-reclaim-42.md",
		"commit": strings.Repeat("a", 40), "blob": strings.Repeat("c", 40), "recovered": false, "rejection": nil,
		"front_matter_errors": []any{}}
	if rejection != "" {
		body["status"], body["ref"], body["commit"], body["blob"] = "rejected", nil, nil, nil
		body["rejection"] = string(rejection)
	}
	return body
}

// endedOK is a successful end. The routing key follows the run's stage: execute done (or blocked), deliver delivered
// (or rejected with the given rejection).
func (w *world) endedOK(run contract.UUID, key contract.StageOutcome) task.Input {
	res := &contract.EventPayloadStageRunEndedResult{RoutingKey: key, TreeSHA: nil}
	switch key {
	case contract.StageOutcomeDone, contract.StageOutcomeBlocked:
		res.Schema = contract.OutputContractFaroResultResearchV1
		res.Body = researchBody(key == contract.StageOutcomeBlocked)
	case contract.StageOutcomeDelivered:
		res.Schema, res.Body = contract.OutputContractFaroDeliveryV1, deliveryBody("")
	case contract.StageOutcomeRejected:
		res.Schema, res.Body = contract.OutputContractFaroDeliveryV1, deliveryBody(contract.DeliveryRejectionPathExists)
	}
	p := contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateSucceeded, Result: res,
		RunningS: 300, Invocations: []contract.Invocation{}}
	return byCommand(w.in(contract.EventKindStageRunEnded, ptr(run), worker, p), w.startJob[run])
}

// okKey is the success routing key of a run's stage that leads forward (execute done, deliver delivered).
func (w *world) okKey(run contract.UUID) contract.StageOutcome {
	if w.kindOf(run) == contract.StageKindDeliver {
		return contract.StageOutcomeDelivered
	}
	return contract.StageOutcomeDone
}

// sig returns a fresh failure signature (64 hex) unless a fixed one is given.
func (w *world) sig() contract.SHA256 {
	w.sigs++
	return contract.SHA256(fmt.Sprintf("%064x", w.sigs))
}

func (w *world) endedFail(run contract.UUID, class contract.FailureClass, sig contract.SHA256, resetsAt *time.Time) task.Input {
	f := &contract.EventPayloadStageRunEndedFailure{Class: class, Signature: sig,
		ValidatorErrors: []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem{}}
	if resetsAt != nil {
		f.ResetsAt = ptr(ts(*resetsAt))
	}
	p := contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateFailed, Failure: f, RunningS: 120,
		Invocations: []contract.Invocation{}}
	return byCommand(w.in(contract.EventKindStageRunEnded, ptr(run), worker, p), w.startJob[run])
}

func (w *world) endedStopped(run contract.UUID) task.Input {
	p := contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateStopped, Invocations: []contract.Invocation{}}
	cmd := w.stopJob[run]
	if cmd == "" {
		cmd = w.startJob[run]
	}
	return byCommand(w.in(contract.EventKindStageRunEnded, ptr(run), worker, p), cmd)
}

var terminalLeaseStates = map[contract.HostresLeaseState]bool{
	contract.HostresLeaseStateReleased: true, contract.HostresLeaseStateExpired: true, contract.HostresLeaseStateRevoked: true,
	contract.HostresLeaseStateCancelled: true, contract.HostresLeaseStateRejected: true, contract.HostresLeaseStateTimedOut: true,
}

// leaseView builds a projection; terminal views carry usage and an end reason (from the session-expired example).
func (w *world) leaseView(leaseID contract.UUID, rev int, state contract.HostresLeaseState) contract.HostresLease {
	v := decodeAs[contract.HostresLease](w.t, "faro/common.v1#/$defs/hostres_lease",
		exampleInstance(w.t, "hostres.lease.session-expired.json"))
	v.LeaseID, v.SessionID, v.Rev, v.State = leaseID, uuid7(nsSession, 1), rev, state
	if !terminalLeaseStates[state] {
		v.Usage, v.EndReason = nil, nil
	}
	if state == contract.HostresLeaseStateQueued {
		v.WaitedMs = nil
	}
	if state == contract.HostresLeaseStateUnknown {
		v.Confirmed = false
	}
	return v
}

// observed is stage_run.lease_observed for the run's own lease (its recorded ref, else its stored view, else a fresh id).
func (w *world) observed(run contract.UUID, gen, rev int, state contract.HostresLeaseState) task.Input {
	return w.observedLease(run, w.leaseOf(run), gen, rev, state)
}

func (w *world) observedLease(run, lease contract.UUID, gen, rev int, state contract.HostresLeaseState) task.Input {
	p := contract.EventPayloadStageRunLeaseObserved{HistoryGen: gen, Lease: w.leaseView(lease, rev, state)}
	in := w.in(contract.EventKindStageRunLeaseObserved, ptr(run), worker, p)
	in.Event.IdempotencyKey = ptr(contract.IdempotencyKey(fmt.Sprintf("lease:%d:%s:%d", gen, lease, rev)))
	return in
}

func (w *world) leaseOf(run contract.UUID) contract.UUID {
	if r := w.find(run); r != nil {
		switch {
		case r.HostresLease != nil:
			return r.HostresLease.LeaseID
		case r.Lease != nil:
			return r.Lease.LeaseID
		}
	}
	w.leases++
	return uuid7(nsLease, w.leases)
}

// nextRev is a (gen, rev) above the run's stored view.
func (w *world) nextRev(run contract.UUID) (int, int) {
	r := w.find(run)
	if r == nil || r.Lease == nil {
		return 0, 1
	}
	return w.runGen(run), r.Lease.Rev + 1
}

// ---------------------------------------------------------------- paths to common states

// toRunning drives a new world to: task running, execute run R1 running under a recorded lease.
func (w *world) toRunning() contract.UUID {
	w.t.Helper()
	w.accept(w.submitted())
	w.advance(time.Second)
	w.accept(w.claimed("execute"))
	r1 := w.last()
	w.advance(time.Second)
	w.accept(w.admitted(r1, false))
	w.advance(time.Second)
	w.accept(w.started(r1, w.newLeaseRef(r1)))
	w.advance(time.Minute)
	return r1
}

// toDeliverRunning continues from toRunning: R1 succeeded (done) → deliver D1 admitted (repo lease) and running.
func (w *world) toDeliverRunning() (r1, d1 contract.UUID) {
	w.t.Helper()
	r1 = w.toRunning()
	w.accept(w.endedOK(r1, contract.StageOutcomeDone))
	d1 = w.last()
	w.advance(time.Second)
	w.accept(w.admitted(d1, true))
	w.advance(time.Second)
	w.accept(w.started(d1, w.newLeaseRef(d1)))
	w.advance(time.Second)
	return r1, d1
}
