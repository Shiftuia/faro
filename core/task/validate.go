package task

import (
	"errors"

	"github.com/Shiftuia/faro/contract"
)

func validateState(s State) error {
	if s.Task != nil {
		if err := validateTaskRecord(s.Task.Record); err != nil {
			return err
		}
	}
	for _, r := range s.Runs {
		if err := validateStageRunRecord(r.Record); err != nil {
			return err
		}
	}
	for _, g := range s.Gates {
		if err := validateGateRecord(g); err != nil {
			return err
		}
	}
	return nil
}

func validateTaskRecord(rec contract.TaskRecord) error {
	if !validTaskState(rec.State) {
		return errors.New("task: unknown task state " + string(rec.State))
	}
	if !validPriorityClass(rec.EffectivePriorityClass) {
		return errors.New("task: unknown effective_priority_class " + string(rec.EffectivePriorityClass))
	}
	if rec.PendingIntent != nil && !validPendingIntent(*rec.PendingIntent) {
		return errors.New("task: unknown pending_intent " + string(*rec.PendingIntent))
	}
	if !validActorKind(rec.Source.Kind) {
		return errors.New("task: unknown task source actor kind " + string(rec.Source.Kind))
	}
	if rec.Outcome != nil && !validOutcomeCode(rec.Outcome.Code) {
		return errors.New("task: unknown outcome code " + string(rec.Outcome.Code))
	}
	return validateTaskSpecEnums(rec.Spec)
}

func validateTaskSpecEnums(spec contract.TaskSpec) error {
	if !validTier(spec.Tier) {
		return errors.New("task: unknown tier " + string(spec.Tier))
	}
	if !validPriorityClass(spec.PriorityClass) {
		return errors.New("task: unknown priority_class " + string(spec.PriorityClass))
	}
	for _, repo := range spec.Repos {
		if !validRepoKind(repo.Kind) {
			return errors.New("task: unknown repo kind " + string(repo.Kind))
		}
	}
	return nil
}

func validateStageRunRecord(rec contract.StageRunRecord) error {
	if !validRunState(rec.State) {
		return errors.New("task: unknown run state " + string(rec.State))
	}
	if !validStageKind(rec.Kind) {
		return errors.New("task: unknown stage kind " + string(rec.Kind))
	}
	if rec.FailureClass != nil && !validFailureClass(*rec.FailureClass) {
		return errors.New("task: unknown failure_class " + string(*rec.FailureClass))
	}
	if rec.StopCause != nil && !validStopCause(*rec.StopCause) {
		return errors.New("task: unknown stop_cause " + string(*rec.StopCause))
	}
	if rec.Route != nil {
		if err := validateRouteEnums(*rec.Route); err != nil {
			return err
		}
	}
	if rec.Lease != nil {
		if err := validateLeaseEnums(*rec.Lease); err != nil {
			return err
		}
	}
	if rec.ResultSchema != nil && !validOutputContract(*rec.ResultSchema) {
		return errors.New("task: unknown result_schema " + string(*rec.ResultSchema))
	}
	if rec.RoutingKey != nil && !validStageOutcome(*rec.RoutingKey) {
		return errors.New("task: unknown routing_key " + string(*rec.RoutingKey))
	}
	for _, inv := range rec.Invocations {
		if !validInvocationKind(inv.Kind) {
			return errors.New("task: unknown invocation kind " + string(inv.Kind))
		}
	}
	return nil
}

func validateRouteEnums(r contract.Route) error {
	if !validCLI(r.CLI) {
		return errors.New("task: unknown route cli " + string(r.CLI))
	}
	if !validEffort(r.Effort) {
		return errors.New("task: unknown route effort " + string(r.Effort))
	}
	if !validRouteSource(r.Source) {
		return errors.New("task: unknown route source " + string(r.Source))
	}
	return nil
}

func validateLeaseEnums(l contract.HostresLease) error {
	if !validLeaseState(l.State) {
		return errors.New("task: unknown lease state " + string(l.State))
	}
	if l.EndReason != nil && !validHostresEndReason(*l.EndReason) {
		return errors.New("task: unknown lease end_reason " + string(*l.EndReason))
	}
	return nil
}

func validateGateRecord(g contract.GateRecord) error {
	if !validGateState(g.State) {
		return errors.New("task: unknown gate state " + string(g.State))
	}
	if !validGateKind(g.Kind) {
		return errors.New("task: unknown gate kind " + string(g.Kind))
	}
	for _, o := range g.Options {
		if !validGateEffect(o.Effect) {
			return errors.New("task: unknown gate option effect " + string(o.Effect))
		}
	}
	for _, a := range g.AllowedActors {
		if !validGateAllowedActor(a) {
			return errors.New("task: unknown gate allowed actor " + string(a))
		}
	}
	if !validContextSource(g.Context.Source) {
		return errors.New("task: unknown gate context source " + string(g.Context.Source))
	}
	if g.Context.FailureClass != nil && !validFailureClass(*g.Context.FailureClass) {
		return errors.New("task: unknown gate context failure_class " + string(*g.Context.FailureClass))
	}
	if g.Context.DeliveryRejection != nil && !validDeliveryRejection(*g.Context.DeliveryRejection) {
		return errors.New("task: unknown gate context delivery_rejection " + string(*g.Context.DeliveryRejection))
	}
	if g.Answer != nil && !validActorKind(g.Answer.Actor.Kind) {
		return errors.New("task: unknown gate answer actor kind " + string(g.Answer.Actor.Kind))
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

func validTier(t contract.Tier) bool {
	switch t {
	case contract.TierS, contract.TierM, contract.TierL:
		return true
	default:
		return false
	}
}

func validPriorityClass(p contract.PriorityClass) bool {
	switch p {
	case contract.PriorityClassP1, contract.PriorityClassP2, contract.PriorityClassP3:
		return true
	default:
		return false
	}
}

func validRepoKind(k contract.RepoKind) bool {
	switch k {
	case contract.RepoKindPrimary, contract.RepoKindExtra:
		return true
	default:
		return false
	}
}

func validOutcomeCode(c contract.OutcomeCode) bool {
	switch c {
	case contract.OutcomeCodeDelivered, contract.OutcomeCodeCancelled:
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

func validCLI(c contract.CLI) bool {
	switch c {
	case contract.CLIClaude:
		return true
	default:
		return false
	}
}

func validEffort(e contract.Effort) bool {
	switch e {
	case contract.EffortLow, contract.EffortMedium, contract.EffortHigh, contract.EffortXhigh, contract.EffortMax:
		return true
	default:
		return false
	}
}

func validRouteSource(s contract.RouteSource) bool {
	switch s {
	case contract.RouteSourceRoleDefault, contract.RouteSourceRoutingTable, contract.RouteSourceResume:
		return true
	default:
		return false
	}
}

func validOutputContract(c contract.OutputContract) bool {
	switch c {
	case contract.OutputContractFaroResultResearchV1, contract.OutputContractFaroDeliveryV1:
		return true
	default:
		return false
	}
}

func validInvocationKind(k contract.InvocationKind) bool {
	switch k {
	case contract.InvocationKindInitial, contract.InvocationKindRepair, contract.InvocationKindResume:
		return true
	default:
		return false
	}
}

func validCausationKind(k contract.EventRecordCausationKind) bool {
	switch k {
	case contract.EventRecordCausationKindCommand, contract.EventRecordCausationKindEvent:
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

func validGateEffect(e contract.GateEffect) bool {
	switch e {
	case contract.GateEffectResume, contract.GateEffectCancel:
		return true
	default:
		return false
	}
}

func validGateAllowedActor(a contract.GateRecordAllowedActorsElem) bool {
	switch a {
	case contract.GateRecordAllowedActorsElemDima, contract.GateRecordAllowedActorsElemRandy:
		return true
	default:
		return false
	}
}

func validContextSource(s contract.ContextSource) bool {
	switch s {
	case contract.ContextSourceAgentBlocked, contract.ContextSourceRetryLadder, contract.ContextSourceDeliver:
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

func validHostresEndReason(r contract.HostresEndReason) bool {
	switch r {
	case contract.HostresEndReasonClassNotAllowed, contract.HostresEndReasonClientCancel,
		contract.HostresEndReasonClientRelease, contract.HostresEndReasonHostReboot,
		contract.HostresEndReasonInfeasible, contract.HostresEndReasonOperatorRevoke,
		contract.HostresEndReasonSessionClosed, contract.HostresEndReasonSessionExpired,
		contract.HostresEndReasonUnknown, contract.HostresEndReasonWaitTimeout:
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
