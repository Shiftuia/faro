package task

import (
	"errors"

	"github.com/Shiftuia/faro/contract"
)

func validateState(s State) error {
	if s.Task != nil {
		if !validTaskState(s.Task.Record.State) {
			return errors.New("task: unknown task state " + string(s.Task.Record.State))
		}
		if s.Task.Record.PendingIntent != nil && !validPendingIntent(*s.Task.Record.PendingIntent) {
			return errors.New("task: unknown pending_intent " + string(*s.Task.Record.PendingIntent))
		}
	}
	for _, r := range s.Runs {
		if !validRunState(r.Record.State) {
			return errors.New("task: unknown run state " + string(r.Record.State))
		}
		if !validStageKind(r.Record.Kind) {
			return errors.New("task: unknown stage kind " + string(r.Record.Kind))
		}
		if r.Record.StopCause != nil && !validStopCause(*r.Record.StopCause) {
			return errors.New("task: unknown stop_cause " + string(*r.Record.StopCause))
		}
		if r.Record.Lease != nil && !validLeaseState(r.Record.Lease.State) {
			return errors.New("task: unknown stored lease state " + string(r.Record.Lease.State))
		}
	}
	for _, g := range s.Gates {
		if !validGateState(g.State) {
			return errors.New("task: unknown gate state " + string(g.State))
		}
		if !validGateKind(g.Kind) {
			return errors.New("task: unknown gate kind " + string(g.Kind))
		}
	}
	return nil
}

func isTerminalTask(s contract.TaskState) bool {
	switch s {
	case contract.TaskStateDone, contract.TaskStateCancelled:
		return true
	case contract.TaskStateQueued, contract.TaskStateRunning, contract.TaskStateBlocked:
		return false
	default:
		return false
	}
}

func isTerminalRun(s contract.StageRunState) bool {
	switch s {
	case contract.StageRunStateSucceeded, contract.StageRunStateFailed, contract.StageRunStateStopped:
		return true
	case contract.StageRunStateWaiting, contract.StageRunStateStarting, contract.StageRunStateRunning, contract.StageRunStateStopping:
		return false
	default:
		return false
	}
}

func isTerminalLeaseState(s contract.HostresLeaseState) bool {
	switch s {
	case contract.HostresLeaseStateReleased, contract.HostresLeaseStateExpired, contract.HostresLeaseStateRevoked,
		contract.HostresLeaseStateCancelled, contract.HostresLeaseStateRejected, contract.HostresLeaseStateTimedOut:
		return true
	case contract.HostresLeaseStateQueued, contract.HostresLeaseStateGranted, contract.HostresLeaseStateDraining,
		contract.HostresLeaseStateUnknown:
		return false
	default:
		return false
	}
}

func validTaskState(s contract.TaskState) bool {
	switch s {
	case contract.TaskStateQueued, contract.TaskStateRunning, contract.TaskStateBlocked,
		contract.TaskStateDone, contract.TaskStateCancelled:
		return true
	default:
		return false
	}
}

func validPendingIntent(p contract.PendingIntent) bool {
	switch p {
	case contract.PendingIntentCancel:
		return true
	default:
		return false
	}
}

func validRunState(s contract.StageRunState) bool {
	switch s {
	case contract.StageRunStateWaiting, contract.StageRunStateStarting, contract.StageRunStateRunning,
		contract.StageRunStateStopping, contract.StageRunStateSucceeded, contract.StageRunStateFailed,
		contract.StageRunStateStopped:
		return true
	default:
		return false
	}
}

func validStageKind(k contract.StageKind) bool {
	switch k {
	case contract.StageKindExecute, contract.StageKindDeliver:
		return true
	default:
		return false
	}
}

func validStopCause(c contract.StopCause) bool {
	switch c {
	case contract.StopCauseCancel, contract.StopCauseLeaseLost:
		return true
	default:
		return false
	}
}

func validGateState(s contract.GateState) bool {
	switch s {
	case contract.GateStateOpen, contract.GateStateResolved, contract.GateStateCancelled:
		return true
	default:
		return false
	}
}

func validGateKind(k contract.GateKind) bool {
	switch k {
	case contract.GateKindDecision, contract.GateKindFailure:
		return true
	default:
		return false
	}
}

func validActorKind(k contract.ActorKind) bool {
	switch k {
	case contract.ActorKindDima, contract.ActorKindRandy, contract.ActorKindAgent,
		contract.ActorKindSystem, contract.ActorKindExternal:
		return true
	default:
		return false
	}
}

func validFailureClass(c contract.FailureClass) bool {
	switch c {
	case contract.FailureClassLimit, contract.FailureClassAuth, contract.FailureClassTransient,
		contract.FailureClassStalled, contract.FailureClassLost, contract.FailureClassSpawnError,
		contract.FailureClassLeaseLost, contract.FailureClassBudgetExhausted, contract.FailureClassInvalidOutput,
		contract.FailureClassProtocolError, contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled:
		return true
	default:
		return false
	}
}

func validLeaseState(s contract.HostresLeaseState) bool {
	switch s {
	case contract.HostresLeaseStateQueued, contract.HostresLeaseStateGranted, contract.HostresLeaseStateDraining,
		contract.HostresLeaseStateReleased, contract.HostresLeaseStateExpired, contract.HostresLeaseStateRevoked,
		contract.HostresLeaseStateCancelled, contract.HostresLeaseStateRejected, contract.HostresLeaseStateTimedOut,
		contract.HostresLeaseStateUnknown:
		return true
	default:
		return false
	}
}

func validStageOutcome(o contract.StageOutcome) bool {
	switch o {
	case contract.StageOutcomeDone, contract.StageOutcomeBlocked,
		contract.StageOutcomeDelivered, contract.StageOutcomeRejected:
		return true
	default:
		return false
	}
}

func validDeliveryRejection(r contract.DeliveryRejection) bool {
	switch r {
	case contract.DeliveryRejectionFrontMatterInvalid, contract.DeliveryRejectionPathExists,
		contract.DeliveryRejectionPushRaced, contract.DeliveryRejectionPushRefused:
		return true
	default:
		return false
	}
}

func findRunIndex(runs []Run, id contract.UUID) int {
	for i := range runs {
		if runs[i].Record.ID == id {
			return i
		}
	}
	return -1
}

func findActiveRunIndex(runs []Run) int {
	for i := len(runs) - 1; i >= 0; i-- {
		if !isTerminalRun(runs[i].Record.State) {
			return i
		}
	}
	return -1
}

func findGateIndex(gates []contract.GateRecord, id contract.UUID) int {
	for i := range gates {
		if gates[i].ID == id {
			return i
		}
	}
	return -1
}

func findOpenGateIndex(gates []contract.GateRecord) int {
	for i := len(gates) - 1; i >= 0; i-- {
		if gates[i].State == contract.GateStateOpen {
			return i
		}
	}
	return -1
}

func findGateOption(opts []contract.Option, id contract.Key) (contract.Option, bool) {
	for _, o := range opts {
		if o.ID == id {
			return o, true
		}
	}
	return contract.Option{}, false
}

func nextAttempt(runs []Run, stage contract.Key) int {
	n := 0
	for _, r := range runs {
		if r.Record.Stage == stage {
			n++
		}
	}
	return n + 1
}
