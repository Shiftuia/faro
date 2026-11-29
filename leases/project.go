package leases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/hostres/contractv1"
)

// answer is one fetched lease view: faro's projection of it and what a lease
// reference needs besides.
type answer struct {
	lease     contract.HostresLease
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
		return answer{}, errors.New("leases: hostres instance: " + err.Error())
	}
	r.reply = "lease.schema.json"
	view, raw, err := send[contractv1.LeaseView](ctx, m, r)
	if err != nil {
		return answer{}, err
	}
	lease, err := project(view, raw)
	if err != nil {
		return answer{}, err
	}
	instance := contract.UUID(health.InstanceID)
	lease.InstanceID = &instance
	out := answer{lease: lease, requestID: string(view.Request.RequestID), seq: contract.Seq(view.Seq)}
	if view.Grant != nil {
		if slice, ok := view.Grant.Slice.(string); ok {
			out.slice = &slice
		}
	}
	return out, nil
}

// project keeps only the fields faro stores and maps every enum value this pin
// does not know to unknown (FR-104).
func project(view *contractv1.LeaseView, raw []byte) (contract.HostresLease, error) {
	waits, err := projectWaits(raw)
	if err != nil {
		return contract.HostresLease{}, err
	}
	out := contract.HostresLease{
		LeaseID:        contract.UUID(view.LeaseID),
		SessionID:      contract.UUID(view.SessionID),
		Rev:            view.Rev,
		State:          projectState(contract.HostresLeaseState(view.State)),
		Confirmed:      view.ConfirmedAt != nil,
		WaitedMs:       view.WaitedMs,
		WaitMsByReason: waits,
		Usage:          view.Usage,
	}
	if view.EndReason != nil {
		reason := projectEndReason(contract.HostresEndReason(*view.EndReason))
		out.EndReason = &reason
	}
	return out, nil
}

func projectState(state contract.HostresLeaseState) contract.HostresLeaseState {
	switch state {
	case contract.HostresLeaseStateQueued, contract.HostresLeaseStateGranted, contract.HostresLeaseStateDraining,
		contract.HostresLeaseStateReleased, contract.HostresLeaseStateExpired, contract.HostresLeaseStateCancelled,
		contract.HostresLeaseStateTimedOut, contract.HostresLeaseStateRejected, contract.HostresLeaseStateRevoked,
		contract.HostresLeaseStateUnknown:
		return state
	default:
		return contract.HostresLeaseStateUnknown
	}
}

func projectEndReason(reason contract.HostresEndReason) contract.HostresEndReason {
	switch reason {
	case contract.HostresEndReasonClientRelease, contract.HostresEndReasonClientCancel,
		contract.HostresEndReasonSessionClosed, contract.HostresEndReasonSessionExpired,
		contract.HostresEndReasonWaitTimeout, contract.HostresEndReasonHostReboot,
		contract.HostresEndReasonOperatorRevoke, contract.HostresEndReasonInfeasible,
		contract.HostresEndReasonClassNotAllowed, contract.HostresEndReasonUnknown:
		return reason
	default:
		return contract.HostresEndReasonUnknown
	}
}

// projectWaits reads the reply's own map, since the typed view drops unknown
// reasons and faro sums them into unknown.
func projectWaits(raw []byte) (contract.HostresWaitMsByReason, error) {
	var view struct {
		Waits map[string]int `json:"wait_ms_by_reason"`
	}
	var out contract.HostresWaitMsByReason
	if err := json.Unmarshal(raw, &view); err != nil {
		return out, fmt.Errorf("leases: wait_ms_by_reason: %w", err)
	}
	sums := map[string]int{}
	for reason, ms := range view.Waits {
		sums[string(projectWaitReason(contract.HostresWaitReason(reason)))] += ms
	}
	projected, err := json.Marshal(sums)
	if err != nil {
		return out, fmt.Errorf("leases: wait_ms_by_reason: %w", err)
	}
	if err := json.Unmarshal(projected, &out); err != nil {
		return out, fmt.Errorf("leases: wait_ms_by_reason: %w", err)
	}
	return out, nil
}

func projectWaitReason(reason contract.HostresWaitReason) contract.HostresWaitReason {
	switch reason {
	case contract.HostresWaitReasonDaemonRecovering, contract.HostresWaitReasonEnforcementUnavailable,
		contract.HostresWaitReasonClassPaused, contract.HostresWaitReasonInteractiveTenantLimit,
		contract.HostresWaitReasonReservedForEarlier, contract.HostresWaitReasonGPUHeld,
		contract.HostresWaitReasonGPULockDelay, contract.HostresWaitReasonCPUCapacity,
		contract.HostresWaitReasonMemCapacity, contract.HostresWaitReasonMemLiveFloor,
		contract.HostresWaitReasonGrantPreparing, contract.HostresWaitReasonUnknown:
		return reason
	default:
		return contract.HostresWaitReasonUnknown
	}
}

// waiting reports whether a lease can still become, or be, the run's grant.
func waiting(state contract.HostresLeaseState) bool {
	switch state {
	case contract.HostresLeaseStateQueued, contract.HostresLeaseStateGranted:
		return true
	case contract.HostresLeaseStateDraining, contract.HostresLeaseStateReleased, contract.HostresLeaseStateExpired,
		contract.HostresLeaseStateCancelled, contract.HostresLeaseStateTimedOut, contract.HostresLeaseStateRejected,
		contract.HostresLeaseStateRevoked, contract.HostresLeaseStateUnknown:
		return false
	default:
		return false
	}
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
func accepts(run contract.HostresRun) bool {
	starting := run.State == contract.StageRunStateStarting || run.State == contract.StageRunStateRunning
	return starting && !run.StopRequested
}
