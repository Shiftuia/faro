package step3_test

// Input builders. Each returns a task.Input at the world's current time with the next seq. Payloads start from the
// contract examples where one exists, so they are schema-valid by construction (helpers check that too).

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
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
	in := w.in(contract.EventKindTaskSubmitted, nil, reviewer, p)
	in.Event.IdempotencyKey = ptr(p.Spec.IdempotencyKey)
	return in
}

// submittedHeld is the submitted spec asking not to be released: the task starts in backlog.
func (w *world) submittedHeld() task.Input {
	in := w.submitted()
	p := in.Payload.(contract.EventPayloadTaskSubmitted)
	p.Spec.Release = ptr(false)
	in.Payload = p
	return in
}

func (w *world) released() task.Input {
	return w.in(contract.EventKindTaskReleased, nil, reviewer, contract.EventPayloadTaskReleased{WorkType: loadResearch(w.t).Ref})
}

func (w *world) labelled(add, remove []contract.TaskLabel) task.Input {
	return w.in(contract.EventKindTaskLabelled, nil, reviewer, contract.EventPayloadTaskLabelled{Add: add, Remove: remove})
}

func (w *world) prioritySet(class contract.PriorityClass) task.Input {
	return w.in(contract.EventKindTaskPrioritySet, nil, reviewer, contract.EventPayloadTaskPrioritySet{PriorityClass: class})
}

func (w *world) archived() task.Input {
	return w.in(contract.EventKindTaskArchived, nil, reviewer, contract.EventPayloadTaskArchived{})
}

func (w *world) cancelled() task.Input {
	return w.in(contract.EventKindTaskCancelled, nil, reviewer, contract.EventPayloadTaskCancelled{Reason: "not needed any more"})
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
		p.Route = &contract.Route{CLI: "subscription", Model: "primary-model", Effort: contract.EffortHigh,
			AccountID: "primary-account", Source: contract.RouteSourceRoutingTable}
	}
	return w.in(contract.EventKindStageRunAdmitted, ptr(run), system, p)
}

// fixtureRef is the second broker's private format. The aggregate receives
// only its JSON bytes. These helpers know the layout to build test identities.
func fixtureRef(id contract.UUID, channel string) contract.BrokerRef {
	return contract.BrokerRef(fmt.Sprintf(`{"reservation":[%q,%q]}`, id, channel))
}

func fixtureRefID(t *testing.T, raw contract.BrokerRef) contract.UUID {
	t.Helper()
	var ref struct{ Reservation [2]string }
	if err := json.Unmarshal(raw, &ref); err != nil {
		t.Fatal(err)
	}
	return contract.UUID(ref.Reservation[0])
}

func (w *world) newLeaseRef(_ contract.UUID) *contract.BrokerRef {
	w.leases++
	return ptr(fixtureRef(uuid7(nsLease, w.leases), "primary"))
}

func hex32(id contract.UUID) string { return strings.ReplaceAll(string(id), "-", "") }

// started reports what Prepare made; a nil ref means no capacity could be reserved.
func (w *world) started(run contract.UUID, lease *contract.BrokerRef) task.Input {
	p := contract.EventPayloadStageRunStarted{
		Unit: "faro-R" + hex32(run) + ".service", RunDir: contract.RelPath("runs/" + hex32(run)), Recovered: false,
		WorkspacePath: ptr(contract.AbsPath("/home/shiftuia/faro-ws/" + hex32(run))),
		TempDir:       ptr(contract.AbsPath("/var/tmp/faro/t3f9c0a1e")), BrokerRef: lease,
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

// startedByStop is stage_run.started sent by the stop handler for a prepared run: causation = the stop_job.
func (w *world) startedByStop(run contract.UUID, lease *contract.BrokerRef) task.Input {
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

// deliveryBody is a delivery.v2 body from the shipped vault target: delivered, or rejected for the given key.
func deliveryBody(rejection contract.Key) map[string]any {
	body := map[string]any{"target": "vault", "status": "delivered", "ref": "notes/2026-11-26-how-does-hostres-reclaim-42.md",
		"commit": strings.Repeat("a", 40), "recovered": false, "rejection": nil, "detail": map[string]any{"blob": strings.Repeat("c", 40)}}
	if rejection != "" {
		body["status"], body["ref"], body["commit"], body["detail"] = "rejected", nil, nil, nil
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
		res.Schema = shipped.ResearchSchema
		res.Body = researchBody(key == contract.StageOutcomeBlocked)
	case contract.StageOutcomeDelivered:
		res.Schema, res.Body = contract.OutputContractFaroDeliveryV2, deliveryBody("")
	case contract.StageOutcomeRejected:
		res.Schema, res.Body = contract.OutputContractFaroDeliveryV2, deliveryBody("path_exists")
	case contract.StageOutcomePassed, contract.StageOutcomeFailed, contract.StageOutcomeLanded, contract.StageOutcomeSkipped,
		contract.StageOutcomeConflict, contract.StageOutcomeConflictProtected, contract.StageOutcomeUnchecked,
		contract.StageOutcomeProtectedEdit:
		w.t.Fatalf("no research stage routes %s", key)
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

type capacitySample struct {
	status  contract.BrokerStatus
	reason  contract.BrokerReason
	settled bool
}

var (
	capacityWaiting   = capacitySample{status: "waiting"}
	capacityHeld      = capacitySample{status: "held"}
	capacityLost      = capacitySample{status: "lost", reason: "revoked"}
	capacityUnknown   = capacitySample{status: "lost", reason: "unknown"}
	capacityExpired   = capacitySample{"lost", "expired", true}
	capacityRevoked   = capacitySample{"lost", "revoked", true}
	capacityReleased  = capacitySample{"ended", "released", true}
	capacityCancelled = capacitySample{"lost", "cancelled", true}
	capacityRejected  = capacitySample{"lost", "denied", true}
	capacityTimedOut  = capacitySample{"lost", "timeout", true}
)

func (w *world) leaseView(id contract.UUID, version int, sample capacitySample) contract.BrokerObservation {
	view := contract.BrokerObservation{
		Ref: fixtureRef(id, "primary"), Version: version,
		Status: sample.status, Settled: sample.settled,
	}
	if sample.reason != "" {
		view.Reason = ptr(sample.reason)
	}
	if sample.settled {
		view.Usage = &contract.BrokerUsage{CPUMs: 1200}
		view.WaitedMs = ptr(2300)
	}
	return view
}

// observed reports the latest capacity state for the run's opaque reference.
func (w *world) observed(run contract.UUID, gen, rev int, state capacitySample) task.Input {
	return w.observedLease(run, w.leaseOf(run), gen, rev, state)
}

func (w *world) observedLease(run, lease contract.UUID, gen, rev int, state capacitySample) task.Input {
	p := contract.EventPayloadStageRunCapacityObserved{Generation: gen, Capacity: w.leaseView(lease, rev, state)}
	in := w.in(contract.EventKindStageRunCapacityObserved, ptr(run), worker, p)
	in.Event.IdempotencyKey = ptr(contract.IdempotencyKey(fmt.Sprintf("capacity:%d:%s:%d", gen, lease, rev)))
	return in
}

func (w *world) leaseOf(run contract.UUID) contract.UUID {
	if r := w.find(run); r != nil {
		switch {
		case r.BrokerRef != nil:
			return fixtureRefID(w.t, *r.BrokerRef)
		case r.Capacity != nil:
			return fixtureRefID(w.t, r.Capacity.Ref)
		}
	}
	w.leases++
	return uuid7(nsLease, w.leases)
}

// nextRev is a (gen, rev) above the run's stored view.
func (w *world) nextRev(run contract.UUID) (int, int) {
	r := w.find(run)
	if r == nil || r.Capacity == nil {
		return 0, 1
	}
	return w.runGen(run), r.Capacity.Version + 1
}

// ---------------------------------------------------------------- paths to common states

// toRunning drives a new world to: task running, execute run R1 running under a recorded lease.
func (w *world) toRunning() contract.UUID {
	w.t.Helper()
	w.accept(w.submitted())
	return w.startExecute()
}

func (w *world) startExecute() contract.UUID {
	w.t.Helper()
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
