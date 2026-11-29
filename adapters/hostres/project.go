package hostres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// answer is one fetched lease view: faro's projection of it and what a lease
// reference needs besides.
type answer struct {
	lease     LeaseView
	requestID string
	seq       contract.Seq
	slice     *string
}

// fetch performs a call that answers a lease view, and names in the projection
// the broker instance asked just before it.
func (m *Manager) fetch(ctx context.Context, r request) (answer, error) {
	// Asked first, the instance is never a later one than answered the view.
	health, err := m.health(ctx)
	if err != nil {
		// Not wrapped: a refused health call decides nothing about the lease.
		return answer{}, errors.New("hostres: broker instance: " + err.Error())
	}
	r.reply = "lease.schema.json"
	view, raw, err := send[wire.LeaseView](ctx, m, r)
	if err != nil {
		return answer{}, err
	}
	lease, err := project(view, raw)
	if err != nil {
		return answer{}, err
	}
	lease.InstanceID = contract.UUID(health.InstanceID)
	out := answer{lease: lease, requestID: string(view.Request.RequestID), seq: contract.Seq(view.Seq)}
	if view.Grant != nil {
		if slice, ok := view.Grant.Slice.(string); ok {
			out.slice = &slice
		}
	}
	return out, nil
}

// project keeps only the fields faro stores and maps every enum value this pin
// does not know to unknown.
func project(view *wire.LeaseView, raw []byte) (LeaseView, error) {
	waits, err := projectWaits(raw)
	if err != nil {
		return LeaseView{}, err
	}
	out := LeaseView{
		LeaseID:        contract.UUID(view.LeaseID),
		SessionID:      contract.UUID(view.SessionID),
		Rev:            view.Rev,
		State:          projectState(wire.LeaseState(view.State)),
		Confirmed:      view.ConfirmedAt != nil,
		WaitedMs:       view.WaitedMs,
		WaitMsByReason: waits,
		Usage:          view.Usage,
	}
	if view.EndReason != nil {
		reason := projectEndReason(wire.EndReason(*view.EndReason))
		out.EndReason = &reason
	}
	return out, nil
}

func projectState(state wire.LeaseState) wire.LeaseState {
	switch state {
	case wire.LeaseStateQueued, wire.LeaseStateGranted, wire.LeaseStateDraining, wire.LeaseStateReleased,
		wire.LeaseStateExpired, wire.LeaseStateCancelled, wire.LeaseStateTimedOut, wire.LeaseStateRejected,
		wire.LeaseStateRevoked, stateUnknown:
		return state
	default:
		return stateUnknown
	}
}

func projectEndReason(reason wire.EndReason) wire.EndReason {
	switch reason {
	case wire.EndReasonClientRelease, wire.EndReasonClientCancel, wire.EndReasonSessionClosed,
		wire.EndReasonSessionExpired, wire.EndReasonWaitTimeout, wire.EndReasonHostReboot,
		wire.EndReasonOperatorRevoke, wire.EndReasonInfeasible, wire.EndReasonClassNotAllowed, endUnknown:
		return reason
	default:
		return endUnknown
	}
}

// projectWaits reads the reply's own map, since the typed view drops unknown
// reasons and faro sums them into unknown.
func projectWaits(raw []byte) (map[string]int, error) {
	var view struct {
		Waits map[string]int `json:"wait_ms_by_reason"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		return nil, fmt.Errorf("hostres: wait_ms_by_reason: %w", err)
	}
	sums := map[string]int{}
	for reason, ms := range view.Waits {
		sums[string(projectWaitReason(wire.WaitReason(reason)))] += ms
	}
	return sums, nil
}

func projectWaitReason(reason wire.WaitReason) wire.WaitReason {
	switch reason {
	case wire.WaitReasonDaemonRecovering, wire.WaitReasonEnforcementUnavailable, wire.WaitReasonClassPaused,
		wire.WaitReasonInteractiveTenantLimit, wire.WaitReasonReservedForEarlier, wire.WaitReasonGPUHeld,
		wire.WaitReasonGPULockDelay, wire.WaitReasonCPUCapacity, wire.WaitReasonMemCapacity,
		wire.WaitReasonMemLiveFloor, wire.WaitReasonGrantPreparing, waitUnknown:
		return reason
	default:
		return waitUnknown
	}
}

// waiting reports whether a lease can still become, or be, the run's grant.
func waiting(state wire.LeaseState) bool {
	return state == wire.LeaseStateQueued || state == wire.LeaseStateGranted
}

// ended reports whether a stage run is over.
func ended(state contract.StageRunState) bool {
	switch state {
	case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return true
	case contract.StageRunStateWaiting, contract.StageRunStateStarting, contract.StageRunStateRunning,
		contract.StageRunStateStopping:
		return false
	default:
		return false
	}
}

// accepts reports whether a run may still submit or receive a grant.
func accepts(run Run) bool {
	starting := run.State == contract.StageRunStateStarting || run.State == contract.StageRunStateRunning
	return starting && !run.StopRequested
}
