package task

import (
	"errors"
	"strings"
	"unicode/utf8"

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
	if _, err := parseUTC(rec.CreatedAt); err != nil {
		return err
	}
	if _, err := parseUTC(rec.UpdatedAt); err != nil {
		return err
	}
	if rec.ClosedAt != nil {
		if _, err := parseUTC(*rec.ClosedAt); err != nil {
			return err
		}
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
	if (rec.Result == nil) != (rec.ResultSchema == nil) {
		return errors.New("task: result and result_schema must both be set or both nil")
	}
	if rec.Result != nil {
		if err := validateResultBody(*rec.ResultSchema, map[string]any(*rec.Result)); err != nil {
			return err
		}
		if rec.RoutingKey != nil {
			statusStr, ok := (*rec.Result)["status"].(string)
			if !ok || statusStr != string(*rec.RoutingKey) {
				return errors.New("task: stored result status does not match routing_key")
			}
		}
	}
	if rec.HostresLease != nil && rec.Lease != nil {
		if rec.HostresLease.LeaseID != rec.Lease.LeaseID || rec.HostresLease.SessionID != rec.Lease.SessionID {
			return errors.New("task: stored hostres_lease ref and lease view disagree on identity")
		}
	}
	if _, err := parseUTC(rec.CreatedAt); err != nil {
		return err
	}
	if rec.StartedAt != nil {
		if _, err := parseUTC(*rec.StartedAt); err != nil {
			return err
		}
	}
	if rec.EndedAt != nil {
		if _, err := parseUTC(*rec.EndedAt); err != nil {
			return err
		}
	}
	if rec.RetryAfter != nil {
		if _, err := parseUTC(*rec.RetryAfter); err != nil {
			return err
		}
	}
	for _, inv := range rec.Invocations {
		if !validInvocationKind(inv.Kind) {
			return errors.New("task: unknown invocation kind " + string(inv.Kind))
		}
		if _, err := parseUTC(inv.StartedAt); err != nil {
			return err
		}
		if inv.EndedAt != nil {
			if _, err := parseUTC(*inv.EndedAt); err != nil {
				return err
			}
		}
	}
	if !persistableTerminalMetadata(rec.Invocations, rec.Transcript) {
		return errors.New("task: stored terminal metadata is not persistable")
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
	if g.Answer != nil {
		if !validActorKind(g.Answer.Actor.Kind) {
			return errors.New("task: unknown gate answer actor kind " + string(g.Answer.Actor.Kind))
		}
		if _, err := parseUTC(g.Answer.AnsweredAt); err != nil {
			return err
		}
	}
	if _, err := parseUTC(g.OpenedAt); err != nil {
		return err
	}
	if g.Deadline != nil {
		if _, err := parseUTC(*g.Deadline); err != nil {
			return err
		}
	}
	if g.ClosedAt != nil {
		if _, err := parseUTC(*g.ClosedAt); err != nil {
			return err
		}
	}
	if strings.IndexByte(g.Question, 0) >= 0 {
		return errors.New("task: stored gate question contains NUL")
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

func validResearchStatus(s contract.ResultResearchStatus) bool {
	switch s {
	case contract.ResultResearchStatusDone, contract.ResultResearchStatusBlocked:
		return true
	default:
		return false
	}
}

func validResearchSourceKind(k contract.ResultResearchSourcesElemKind) bool {
	switch k {
	case contract.ResultResearchSourcesElemKindAPI, contract.ResultResearchSourcesElemKindCommand,
		contract.ResultResearchSourcesElemKindRepoPath, contract.ResultResearchSourcesElemKindURL,
		contract.ResultResearchSourcesElemKindVaultNote:
		return true
	default:
		return false
	}
}

func validResearchConfidence(c contract.ResultResearchFindingsElemConfidence) bool {
	switch c {
	case contract.ResultResearchFindingsElemConfidenceHigh, contract.ResultResearchFindingsElemConfidenceMedium,
		contract.ResultResearchFindingsElemConfidenceLow:
		return true
	default:
		return false
	}
}

func validDeliverTarget(t contract.DeliverTarget) bool {
	switch t {
	case contract.DeliverTargetVault:
		return true
	default:
		return false
	}
}

func validDeliveryStatus(s contract.DeliveryStatus) bool {
	switch s {
	case contract.DeliveryStatusDelivered, contract.DeliveryStatusRejected:
		return true
	default:
		return false
	}
}

func validFrontMatterProblem(p contract.DeliveryResultFrontMatterErrorsElemProblem) bool {
	switch p {
	case contract.DeliveryResultFrontMatterErrorsElemProblemMissing,
		contract.DeliveryResultFrontMatterErrorsElemProblemInvalidValue:
		return true
	default:
		return false
	}
}

func isLowerHexString(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func extractObjectSlice(v any) ([]map[string]any, bool) {
	switch arr := v.(type) {
	case []any:
		if arr == nil {
			return nil, false
		}
		out := make([]map[string]any, len(arr))
		for i, item := range arr {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				return nil, false
			}
			out[i] = m
		}
		return out, true
	case []map[string]any:
		if arr == nil {
			return nil, false
		}
		for _, m := range arr {
			if m == nil {
				return nil, false
			}
		}
		return arr, true
	default:
		return nil, false
	}
}

func extractStringSlice(v any) ([]string, bool) {
	switch arr := v.(type) {
	case []any:
		if arr == nil {
			return nil, false
		}
		out := make([]string, len(arr))
		for i, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	case []string:
		if arr == nil {
			return nil, false
		}
		return arr, true
	default:
		return nil, false
	}
}

func persistableTerminalMetadata(invocations []contract.Invocation, transcript *contract.TranscriptRef) bool {
	seen := make(map[int]bool, len(invocations))
	for _, inv := range invocations {
		if inv.N < 1 || seen[inv.N] {
			return false
		}
		seen[inv.N] = true
	}
	if transcript != nil {
		if transcript.Bytes < 0 || transcript.OffsetStart < 0 || transcript.OffsetEnd < transcript.OffsetStart {
			return false
		}
	}
	return true
}

// validateResultBody enforces the declared output contract schema and semantic rules
// inside the pure core without encoding/json or reflect (review 0010 R5-1, review 0011 R5-1).
func validateResultBody(schema contract.OutputContract, body map[string]any) error {
	if body == nil {
		return errors.New("task: nil result body")
	}
	switch schema {
	case contract.OutputContractFaroResultResearchV1:
		return validateResearchResultBody(body)
	case contract.OutputContractFaroDeliveryV1:
		return validateDeliveryResultBody(body)
	default:
		return errors.New("task: unknown result schema " + string(schema))
	}
}

func validateResearchResultBody(body map[string]any) error {
	if len(body) != 8 {
		return errors.New("task: result.research.v1 requires exactly 8 properties")
	}
	statusStr, ok := body["status"].(string)
	if !ok || !validResearchStatus(contract.ResultResearchStatus(statusStr)) {
		return errors.New("task: invalid result.research.v1 status")
	}
	for _, key := range []string{"title", "summary", "document_md"} {
		if _, ok := body[key].(string); !ok {
			return errors.New("task: invalid result.research.v1 " + key)
		}
	}
	sources, ok := extractObjectSlice(body["sources"])
	if !ok {
		return errors.New("task: invalid result.research.v1 sources")
	}
	for _, src := range sources {
		if len(src) != 3 {
			return errors.New("task: invalid result.research.v1 source object")
		}
		kindStr, ok1 := src["kind"].(string)
		_, ok2 := src["ref"].(string)
		_, ok3 := src["note"].(string)
		if !ok1 || !ok2 || !ok3 || !validResearchSourceKind(contract.ResultResearchSourcesElemKind(kindStr)) {
			return errors.New("task: invalid result.research.v1 source entry")
		}
	}
	findings, ok := extractObjectSlice(body["findings"])
	if !ok {
		return errors.New("task: invalid result.research.v1 findings")
	}
	for _, f := range findings {
		if len(f) != 3 {
			return errors.New("task: invalid result.research.v1 finding object")
		}
		_, ok1 := f["finding"].(string)
		_, ok2 := f["evidence"].(string)
		confStr, ok3 := f["confidence"].(string)
		if !ok1 || !ok2 || !ok3 || !validResearchConfidence(contract.ResultResearchFindingsElemConfidence(confStr)) {
			return errors.New("task: invalid result.research.v1 finding entry")
		}
	}
	if _, ok := extractStringSlice(body["open_questions"]); !ok {
		return errors.New("task: invalid result.research.v1 open_questions")
	}
	qVal, hasQuestion := body["question"]
	if !hasQuestion {
		return errors.New("task: missing result.research.v1 question")
	}
	switch contract.ResultResearchStatus(statusStr) {
	case contract.ResultResearchStatusDone:
		if qVal != nil {
			return errors.New("task: result.research.v1 question must be null when status=done")
		}
	case contract.ResultResearchStatusBlocked:
		qMap, ok := qVal.(map[string]any)
		if !ok || qMap == nil || len(qMap) != 3 {
			return errors.New("task: result.research.v1 question required when status=blocked")
		}
		if _, ok := qMap["text"].(string); !ok {
			return errors.New("task: invalid result.research.v1 question.text")
		}
		defOpt, ok := qMap["default_option"].(string)
		if !ok {
			return errors.New("task: invalid result.research.v1 question.default_option")
		}
		opts, ok := extractObjectSlice(qMap["options"])
		if !ok || len(opts) == 0 {
			return errors.New("task: invalid result.research.v1 question.options")
		}
		seen := make(map[string]bool, len(opts))
		for _, om := range opts {
			if len(om) != 2 {
				return errors.New("task: invalid result.research.v1 question option object")
			}
			id, ok1 := om["id"].(string)
			_, ok2 := om["label"].(string)
			if !ok1 || !ok2 || seen[id] {
				return errors.New("task: invalid or duplicate result.research.v1 question option")
			}
			seen[id] = true
		}
		if !seen[defOpt] {
			return errors.New("task: result.research.v1 default_option not in options")
		}
	}
	return nil
}

func validateDeliveryResultBody(body map[string]any) error {
	if len(body) != 8 {
		return errors.New("task: delivery.v1 requires exactly 8 properties")
	}
	targetStr, ok := body["target"].(string)
	if !ok || !validDeliverTarget(contract.DeliverTarget(targetStr)) {
		return errors.New("task: invalid delivery.v1 target")
	}
	statusStr, ok := body["status"].(string)
	if !ok || !validDeliveryStatus(contract.DeliveryStatus(statusStr)) {
		return errors.New("task: invalid delivery.v1 status")
	}
	refVal, hasRef := body["ref"]
	if !hasRef {
		return errors.New("task: missing delivery.v1 ref")
	}
	if refVal != nil {
		refStr, ok := refVal.(string)
		if !ok || !utf8.ValidString(refStr) || !runeLenInRange(refStr, 1, 512) {
			return errors.New("task: invalid delivery.v1 ref")
		}
	}
	for _, shaKey := range []string{"commit", "blob"} {
		val, exists := body[shaKey]
		if !exists {
			return errors.New("task: missing delivery.v1 " + shaKey)
		}
		if val != nil {
			s, ok := val.(string)
			if !ok || !isLowerHexString(s, 40) {
				return errors.New("task: invalid delivery.v1 " + shaKey)
			}
		}
	}
	if _, ok := body["recovered"].(bool); !ok {
		return errors.New("task: invalid delivery.v1 recovered")
	}
	rejVal, hasRej := body["rejection"]
	if !hasRej {
		return errors.New("task: missing delivery.v1 rejection")
	}
	if rejVal != nil {
		rejStr, ok := rejVal.(string)
		if !ok || !validDeliveryRejection(contract.DeliveryRejection(rejStr)) {
			return errors.New("task: invalid delivery.v1 rejection")
		}
	} else if contract.DeliveryStatus(statusStr) == contract.DeliveryStatusRejected {
		return errors.New("task: delivery.v1 rejection required when status=rejected")
	}
	fmErrs, ok := extractObjectSlice(body["front_matter_errors"])
	if !ok {
		return errors.New("task: invalid delivery.v1 front_matter_errors")
	}
	for _, item := range fmErrs {
		if len(item) != 2 {
			return errors.New("task: invalid delivery.v1 front_matter_errors entry")
		}
		fieldStr, ok1 := item["field"].(string)
		probStr, ok2 := item["problem"].(string)
		if !ok1 || !ok2 || !validKey(fieldStr) || !validFrontMatterProblem(contract.DeliveryResultFrontMatterErrorsElemProblem(probStr)) {
			return errors.New("task: invalid delivery.v1 front_matter_errors item")
		}
	}
	return nil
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
