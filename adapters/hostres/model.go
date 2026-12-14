package hostres

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// The values an enum of a later hostres minor is stored as.
const (
	stateUnknown = wire.LeaseState("unknown")
	endUnknown   = wire.EndReason("unknown")
	waitUnknown  = wire.WaitReason("unknown")
)

// Cursor is the resume point of one hostres broker's event stream.
type Cursor struct {
	HostID     string
	InstanceID contract.UUID
	Seq        contract.Seq
	HistoryGen int
}

// Run is what faro durably knows about one stage run's hostres lease. An empty
// identifier means there is none.
type Run struct {
	StageRunID    contract.UUID
	State         contract.StageRunState
	StopRequested bool
	SessionID     contract.UUID
	RequestID     string
	LeaseID       contract.UUID
	Lease         *LeaseView
	// LeaseGen is the history generation Lease was observed in.
	LeaseGen int
	// CommandID is the run's start command, which names its request, and Job what
	// it carries; both are empty for a run without one.
	CommandID contract.UUID
	Job       *contract.Job
	TaskSeq   contract.Seq
	// stored is the request kept with the intent, capacity the port's view.
	stored   *wire.LeaseRequest
	capacity *broker.Observation
	ref      contract.BrokerRef
}

// IntentChange binds, rebinds or clears a run's submit intent. It applies only
// while the run still holds From (empty: no intent yet) and the history is still
// HistoryGen. An empty To clears the intent; otherwise the run must still accept
// a submit.
type IntentChange struct {
	HostID     string
	StageRunID contract.UUID
	RequestID  string
	From       contract.UUID
	To         contract.UUID
	HistoryGen int
}

// Observed is one lease view hostres answered, with what a lease reference needs
// besides.
type Observed struct {
	Lease LeaseView
	Seq   contract.Seq
	Slice *string
}

// LeaseView is the projection of a hostres lease view that faro keeps.
type LeaseView struct {
	LeaseID   contract.UUID   `json:"lease_id"`
	SessionID contract.UUID   `json:"session_id"`
	Rev       int             `json:"rev"`
	State     wire.LeaseState `json:"state"`
	// InstanceID is the broker start asked just before the view was read, so never
	// a later one than answered it. A lower rev from another is a rollback.
	InstanceID     contract.UUID      `json:"instance_id,omitempty"`
	EndReason      *wire.EndReason    `json:"end_reason"`
	Confirmed      bool               `json:"confirmed"`
	WaitedMs       *int               `json:"waited_ms"`
	WaitMsByReason map[string]int     `json:"wait_ms_by_reason"`
	Wait           *LeaseWait         `json:"wait,omitempty"`
	Usage          *wire.UsageSummary `json:"usage"`
}

// LeaseWait is why a lease waits, or last waited: every reason that applied, the
// primary one first.
type LeaseWait struct {
	Reasons []LeaseWaitReason `json:"reasons"`
}

// LeaseWaitReason is one of those reasons.
type LeaseWaitReason struct {
	Reason wire.WaitReason `json:"reason"`
}

// LeaseRef is the lease.json a worker places its unit from.
type LeaseRef struct {
	SessionID contract.UUID `json:"session_id"`
	// RequestID means nothing in another session.
	RequestID string        `json:"request_id"`
	LeaseID   contract.UUID `json:"lease_id"`
	// Seq is hostres's fencing token.
	Seq contract.Seq `json:"seq"`
	// Slice is null in slots mode.
	Slice *string `json:"slice"`
}

// reference is what this adapter keeps in a run's broker reference: the submit
// intent, committed before the first submit, then the lease and its latest view.
type reference struct {
	RequestID string             `json:"request_id"`
	SessionID contract.UUID      `json:"session_id"`
	Request   *wire.LeaseRequest `json:"request,omitempty"`
	LeaseID   contract.UUID      `json:"lease_id,omitempty"`
	Seq       contract.Seq       `json:"seq,omitempty"`
	Slice     *string            `json:"slice,omitempty"`
	View      *LeaseView         `json:"view,omitempty"`
}

// parseReference reads a stored reference, the zero value for none. One this
// adapter did not write fails closed.
func parseReference(ref contract.BrokerRef) (reference, error) {
	var out reference
	if len(ref) == 0 {
		return out, nil
	}
	dec := json.NewDecoder(bytes.NewReader(ref))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return reference{}, fmt.Errorf("hostres: unreadable broker reference: %w", err)
	}
	if out.SessionID == "" || out.RequestID == "" {
		return reference{}, errors.New("hostres: a broker reference names no session or request")
	}
	if v := out.View; v != nil && (v.LeaseID != out.LeaseID || projectState(v.State) != v.State ||
		(v.EndReason != nil && projectEndReason(*v.EndReason) != *v.EndReason)) {
		return reference{}, errors.New("hostres: a broker reference holds an unreadable lease view")
	}
	return out, nil
}

func (r reference) encode() (contract.BrokerRef, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("hostres: encode broker reference: %w", err)
	}
	return contract.BrokerRef(raw), nil
}

// watched reports whether a lease is still polled: one not terminal.
func watched(view *LeaseView) bool { return view == nil || !terminal(view.State) }

// needed reports whether faro still has to ask hostres about the reference: an
// unresolved intent or a watched lease. Its session's secret is kept meanwhile.
func (r reference) needed() bool {
	if r.RequestID != "" && r.LeaseID == "" {
		return true
	}
	return r.LeaseID != "" && watched(r.View)
}

func fromBroker(run broker.Run) (Run, error) {
	kept, err := parseReference(run.Ref)
	if err != nil {
		return Run{}, fmt.Errorf("hostres: run %s: %w", run.ID, err)
	}
	return Run{
		StageRunID: run.ID, State: run.State, StopRequested: run.StopRequested,
		SessionID: kept.SessionID, RequestID: kept.RequestID, LeaseID: kept.LeaseID, Lease: kept.View,
		LeaseGen: run.Generation, CommandID: run.RequestID, Job: run.Job, TaskSeq: run.TaskSeq,
		stored: kept.Request, capacity: run.Capacity, ref: run.Ref,
	}, nil
}

// request is the lease request of the run's intent: the one stored with it, so a
// replay sends the same bytes.
func (r Run) request() (*wire.LeaseRequest, error) {
	if r.stored != nil {
		return r.stored, nil
	}
	return leaseRequest(broker.Run{ID: r.StageRunID, TaskSeq: r.TaskSeq, Job: r.Job}, r.RequestID)
}

// leaseRequest builds the request of a run: class work without a GPU, holding at most the run's wall budget. It
// waits without bound, except a check placed on the host, which asks to be granted now or declined so it never
// waits here while a node may free (placement leaves it unplaced when no node could take it). A check placed on a node asks for the host's share of it, not its whole need.
func leaseRequest(run broker.Run, requestID string) (*wire.LeaseRequest, error) {
	if run.Job == nil {
		return nil, errors.New("hostres: run " + string(run.ID) + " has no start_job")
	}
	cpuTokens, memMiB := run.Job.Capacity.CPUTokens, run.Job.Capacity.MemMiB
	if share := run.Job.Capacity.Host; share != nil {
		cpuTokens, memMiB = share.CPUTokens, share.MemMiB
	}
	var wait wire.LeaseRequestWaitTimeoutS
	if run.Job.Placement != nil && *run.Job.Placement == node.Host {
		tryNow := 0
		wait = &tryNow
	}
	hold := run.Job.Timeouts.WallS
	label := wire.Label("faro task " + strconv.Itoa(int(run.TaskSeq)) + " " + string(run.Job.Stage))
	return &wire.LeaseRequest{
		RequestID: wire.RequestID(requestID), Class: wire.ClassWork, CPUTokens: cpuTokens, MemMiB: memMiB,
		GPU: wire.GPUNone, WaitTimeoutS: wait, MaxHoldS: &hold, HolderLabel: &label,
	}, nil
}

// observation maps a lease view to the broker port. This is the one place hostres
// states and end reasons become faro's status and reason.
func observation(ref contract.BrokerRef, view LeaseView) broker.Observation {
	out := broker.Observation{Ref: ref, Version: view.Rev, WaitedMs: view.WaitedMs, Settled: !watched(&view)}
	if view.Usage != nil && view.Usage.CPUUsec != nil {
		out.Usage = &contract.BrokerUsage{CPUMs: *view.Usage.CPUUsec / 1000}
	}
	var reason broker.Reason
	switch view.State {
	case wire.LeaseStateQueued:
		out.Status = contract.BrokerStatusWaiting
	case wire.LeaseStateGranted:
		out.Status = contract.BrokerStatusHeld
	case wire.LeaseStateDraining, wire.LeaseStateReleased, wire.LeaseStateExpired, wire.LeaseStateCancelled,
		wire.LeaseStateTimedOut, wire.LeaseStateRejected, wire.LeaseStateRevoked:
		reason = lossReason(view)
		out.Status = contract.BrokerStatusLost
		// faro's own release is an end, not a loss.
		if reason == contract.BrokerReasonReleased {
			out.Status = contract.BrokerStatusEnded
		}
	default:
		// An unknown state says nothing faro can rely on, and a later one may.
		out.Status, reason = contract.BrokerStatusLost, contract.BrokerReasonUnknown
		out.Settled = false
	}
	if reason != "" {
		out.Reason = &reason
	}
	return out
}

// lossReason is why a draining or terminal lease ended: its end reason, else what
// its state implies.
func lossReason(view LeaseView) broker.Reason {
	if view.EndReason != nil {
		switch *view.EndReason {
		case wire.EndReasonClientRelease:
			return contract.BrokerReasonReleased
		case wire.EndReasonClientCancel:
			return contract.BrokerReasonCancelled
		case wire.EndReasonSessionClosed, wire.EndReasonSessionExpired:
			return contract.BrokerReasonExpired
		case wire.EndReasonWaitTimeout:
			return contract.BrokerReasonTimeout
		case wire.EndReasonHostReboot, wire.EndReasonOperatorRevoke:
			return contract.BrokerReasonRevoked
		case wire.EndReasonInfeasible, wire.EndReasonClassNotAllowed:
			return contract.BrokerReasonDenied
		default:
			return contract.BrokerReasonUnknown
		}
	}
	switch view.State {
	case wire.LeaseStateExpired:
		return contract.BrokerReasonExpired
	case wire.LeaseStateCancelled:
		return contract.BrokerReasonCancelled
	case wire.LeaseStateTimedOut:
		return contract.BrokerReasonTimeout
	case wire.LeaseStateRejected:
		return contract.BrokerReasonDenied
	case wire.LeaseStateRevoked:
		return contract.BrokerReasonRevoked
	case wire.LeaseStateQueued, wire.LeaseStateGranted, wire.LeaseStateDraining, wire.LeaseStateReleased:
		// Not "released": a release faro did not ask for is a loss.
		return contract.BrokerReasonUnknown
	default:
		return contract.BrokerReasonUnknown
	}
}

// eventDetail is the broker detail of an imported event: hostres's own kind, and
// the lease it concerns, if any. Faro shows it and never reads it.
func eventDetail(kind wire.Kind, leaseID contract.UUID) (contract.BrokerRef, error) {
	raw, err := json.Marshal(struct {
		Kind    wire.Kind     `json:"kind"`
		LeaseID contract.UUID `json:"lease_id,omitempty"`
	}{kind, leaseID})
	if err != nil {
		return nil, fmt.Errorf("hostres: event detail: %w", err)
	}
	return contract.BrokerRef(raw), nil
}
