package task

import (
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

const (
	outcomeDeliveryRefMaxRunes = 512
	deliveryRefPathMaxRunes    = outcomeDeliveryRefMaxRunes - 1 - 40 // path + "@" + 40-char git_sha <= 512
)

func validateState(s State, env Env) error {
	if s.Task != nil {
		if err := validateTaskRecord(s.Task.Record); err != nil {
			return err
		}
	}
	allowFixedAutoDefault := env.Graph != nil && env.Graph.DecisionAutoDefault()
	expectedAttempt := make(map[contract.Key]int)
	for _, r := range s.Runs {
		wantAttempt := expectedAttempt[r.Record.Stage] + 1
		if r.Record.Attempt != wantAttempt {
			return errors.New("task: corrupted attempt sequence for stage " + string(r.Record.Stage))
		}
		expectedAttempt[r.Record.Stage] = wantAttempt
		if err := validateStageRunRecord(r.Record, allowFixedAutoDefault); err != nil {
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

// ValidateSpec reports whether a task spec can enter the aggregate: known enums and
// bounded agent text. Intake rejects a spec here before anything is stored.
func ValidateSpec(spec contract.TaskSpec) error {
	return validateTaskSpecEnums(spec)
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
	if !validAgentText(spec.Title, false) || !runeLenInRange(spec.Title, 1, 200) {
		return errors.New("task: invalid task title")
	}
	if !validAgentText(spec.BriefMD, true) || !runeLenInRange(spec.BriefMD, 1, 65536) {
		return errors.New("task: invalid task brief_md")
	}
	for _, ac := range spec.Acceptance {
		if !validAgentText(ac.Text, true) || !runeLenInRange(ac.Text, 1, 2000) {
			return errors.New("task: invalid task acceptance text")
		}
	}
	return nil
}

func validateStageRunRecord(rec contract.StageRunRecord, allowFixedAutoDefault bool) error {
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
	if rec.Capacity != nil {
		if err := validateObservation(*rec.Capacity); err != nil {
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
		if err := validateResultBody(*rec.ResultSchema, map[string]any(*rec.Result), allowFixedAutoDefault); err != nil {
			return err
		}
		if rec.RoutingKey != nil {
			statusStr, ok := (*rec.Result)["status"].(string)
			if !ok || statusStr != string(*rec.RoutingKey) {
				return errors.New("task: stored result status does not match routing_key")
			}
		}
	}
	if rec.BrokerRef != nil && len(*rec.BrokerRef) == 0 {
		return errors.New("task: stored broker reference is empty")
	}
	if rec.BrokerRef != nil && rec.Capacity != nil && !sameRef(*rec.BrokerRef, rec.Capacity.Ref) {
		return errors.New("task: recorded broker reference and capacity observation disagree")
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
	seenInv := make(map[int]bool, len(rec.Invocations))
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
		if !validInvocation(inv) || seenInv[inv.N] {
			return errors.New("task: stored invocation metadata is not persistable")
		}
		seenInv[inv.N] = true
	}
	if rec.Transcript != nil && !validTranscriptRef(rec.Transcript) {
		return errors.New("task: stored transcript metadata is not persistable")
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

func validateObservation(o contract.BrokerObservation) error {
	if len(o.Ref) == 0 {
		return errors.New("task: capacity observation without a broker reference")
	}
	if !validBrokerStatus(o.Status) {
		return errors.New("task: unknown capacity status " + string(o.Status))
	}
	if o.Reason != nil && !validBrokerReason(*o.Reason) {
		return errors.New("task: unknown capacity reason " + string(*o.Reason))
	}
	if o.Version < 0 {
		return errors.New("task: negative capacity version")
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
	if !validAgentText(g.Question, true) {
		return errors.New("task: stored gate question contains invalid UTF-8 or disallowed control characters")
	}
	for _, o := range g.Options {
		if !validAgentText(string(o.Label), false) {
			return errors.New("task: stored gate option label contains invalid UTF-8 or disallowed control characters")
		}
	}
	return nil
}

func isTerminalTask(s contract.TaskState) bool {
	switch s {
	case contract.TaskStateDone, contract.TaskStateCancelled, contract.TaskStateEscalated:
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

func validTaskState(s contract.TaskState) bool {
	switch s {
	case contract.TaskStateQueued, contract.TaskStateRunning, contract.TaskStateBlocked,
		contract.TaskStateDone, contract.TaskStateCancelled, contract.TaskStateEscalated:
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
	case contract.OutcomeCodeDelivered, contract.OutcomeCodeCancelled, contract.OutcomeCodeEscalated:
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
	case contract.StopCauseCancel, contract.StopCauseCapacityLost:
		return true
	default:
		return false
	}
}

func validCLI(c contract.CLI) bool {
	switch c {
	case contract.CLISubscription:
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

func validGateAllowedActor(a contract.ActorName) bool {
	return contract.ValidActorName(string(a))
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
	case contract.ActorKindHuman, contract.ActorKindAgent,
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
		contract.FailureClassGitFetchTimeout, contract.FailureClassCapacityLost, contract.FailureClassBudgetExhausted, contract.FailureClassInvalidOutput,
		contract.FailureClassProtocolError, contract.FailureClassPermissionViolation, contract.FailureClassUnreconciled:
		return true
	default:
		return false
	}
}

func validBrokerStatus(s contract.BrokerStatus) bool {
	switch s {
	case contract.BrokerStatusWaiting, contract.BrokerStatusHeld, contract.BrokerStatusLost, contract.BrokerStatusEnded:
		return true
	default:
		return false
	}
}

func validBrokerReason(r contract.BrokerReason) bool {
	switch r {
	case contract.BrokerReasonReleased, contract.BrokerReasonCancelled, contract.BrokerReasonExpired,
		contract.BrokerReasonTimeout, contract.BrokerReasonRevoked, contract.BrokerReasonDenied,
		contract.BrokerReasonUnknown:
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

// validAgentText is the single boundary validator for every agent-supplied text string:
// valid UTF-8 with no NUL or disallowed control characters (C0 except \t/\n/\r when
// allowLineBreaks is true, DEL 0x7F, and C1 U+0080..U+009F).
func validAgentText(s string, allowLineBreaks bool) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return false
		}
		if r < 0x20 {
			if allowLineBreaks && (r == '\t' || r == '\n' || r == '\r') {
				continue
			}
			return false
		}
	}
	return true
}

func validNonNegativeDecimal(d contract.Decimal) bool {
	s := string(d)
	n := len(s)
	if n == 0 {
		return false
	}
	i := 0
	neg := false
	if s[i] == '-' {
		neg = true
		i++
		if i >= n {
			return false
		}
	}
	nonZero := false
	if s[i] == '0' {
		i++
	} else {
		if s[i] < '1' || s[i] > '9' {
			return false
		}
		nonZero = true
		i++
		for i < n && isASCIIDigit(s[i]) {
			i++
		}
	}
	if i < n && s[i] == '.' {
		i++
		start := i
		for i < n && isASCIIDigit(s[i]) {
			if s[i] != '0' {
				nonZero = true
			}
			i++
		}
		if i == start {
			return false
		}
	}
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < n && (s[i] == '+' || s[i] == '-') {
			i++
		}
		start := i
		for i < n && isASCIIDigit(s[i]) {
			i++
		}
		if i == start {
			return false
		}
	}
	if i != n {
		return false
	}
	return !neg || !nonZero
}

func validRelPath(p contract.RelPath) bool {
	s := string(p)
	if !validAgentText(s, false) || !runeLenInRange(s, 1, 1024) || s[0] == '/' {
		return false
	}
	return true
}

func validFileRef(fr contract.FileRef) bool {
	return validRelPath(fr.Path) && isLowerHexString(string(fr.SHA256), 64) && fr.Bytes >= 0
}

func validTranscriptRef(tr *contract.TranscriptRef) bool {
	if tr == nil {
		return false
	}
	p := string(tr.Path)
	if len(p) == 0 || p[0] != '/' || !validAgentText(p, false) || !runeLenInRange(p, 1, 4096) {
		return false
	}
	return isLowerHexString(string(tr.SHA256), 64) &&
		tr.Bytes >= 0 && tr.OffsetStart >= 0 && tr.OffsetEnd >= tr.OffsetStart
}

func validInvocation(inv contract.Invocation) bool {
	if inv.N < 1 || !validInvocationKind(inv.Kind) {
		return false
	}
	if _, err := parseUTC(inv.StartedAt); err != nil {
		return false
	}
	if inv.EndedAt != nil {
		if _, err := parseUTC(*inv.EndedAt); err != nil {
			return false
		}
	}
	if inv.SessionID != nil && (!validAgentText(*inv.SessionID, false) || !runeLenInRange(*inv.SessionID, 1, 128)) {
		return false
	}
	if inv.ModelReported != nil && !validKey(string(*inv.ModelReported)) {
		return false
	}
	u := inv.Usage
	if u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadTokens < 0 || u.CacheWriteTokens < 0 {
		return false
	}
	if u.ReasoningTokens != nil && *u.ReasoningTokens < 0 {
		return false
	}
	if !validCost(u.CostUSD) || !validCost(inv.ReportedTotalCostUSD) {
		return false
	}
	return validFileRef(inv.Stdout) && validFileRef(inv.Stderr)
}

// validCost reports an amount a cost column can hold; unknown is one.
func validCost(amount *contract.Decimal) bool {
	// 32 bytes is the column limit (K-5).
	return amount == nil || (len(*amount) <= 32 && validNonNegativeDecimal(*amount))
}

// sanitizeTerminalMetadata validates invocation rows and transcript independently so a malformed
// component never destroys an independently valid one (step 3j, review 0012). Valid unambiguous
// invocation rows and a valid transcript are preserved; allValid is false whenever any row or
// transcript is invalid or an invocation number is duplicated.
func sanitizeTerminalMetadata(
	invocations []contract.Invocation,
	transcript *contract.TranscriptRef,
) (keptInvs []contract.Invocation, keptTranscript *contract.TranscriptRef, allValid bool) {
	allValid = true
	validFlags := make([]bool, len(invocations))
	validCounts := make(map[int]int, len(invocations))
	for i, inv := range invocations {
		if validInvocation(inv) {
			validFlags[i] = true
			validCounts[inv.N]++
		} else {
			allValid = false
		}
	}
	kept := make([]contract.Invocation, 0, len(invocations))
	for i, inv := range invocations {
		if !validFlags[i] {
			continue
		}
		if validCounts[inv.N] > 1 {
			allValid = false
			continue
		}
		kept = append(kept, inv)
	}
	keptInvs = canonicalizeInvocations(kept)
	if transcript != nil {
		if validTranscriptRef(transcript) {
			keptTranscript = copyPtr(transcript)
		} else {
			allValid = false
		}
	}
	return keptInvs, keptTranscript, allValid
}

// validateResultBody enforces the declared output contract schema and semantic rules
// inside the pure core without encoding/json or reflect (review 0010 R5-1, review 0011 R5-1, review 0012).
func validateResultBody(schema contract.OutputContract, body map[string]any, allowFixedAutoDefault bool) error {
	if body == nil {
		return errors.New("task: nil result body")
	}
	switch schema {
	case contract.OutputContractFaroResultResearchV1:
		return validateResearchResultBody(body, allowFixedAutoDefault)
	case contract.OutputContractFaroDeliveryV1:
		return validateDeliveryResultBody(body)
	default:
		return errors.New("task: unknown result schema " + string(schema))
	}
}

func validateResearchResultBody(body map[string]any, allowFixedAutoDefault bool) error {
	if len(body) != 8 {
		return brokenResult("", "required", "task: result.research.v1 requires exactly 8 properties")
	}
	statusStr, ok := body["status"].(string)
	if !ok || !validResearchStatus(contract.ResultResearchStatus(statusStr)) {
		return brokenResult("/status", "enum", "task: invalid result.research.v1 status")
	}
	titleStr, ok := body["title"].(string)
	if !ok || !validResearchTitle(titleStr) {
		return brokenResult("/title", ruleText, "task: invalid result.research.v1 title")
	}
	summaryStr, ok := body["summary"].(string)
	if !ok || !validResearchSummary(summaryStr) {
		return brokenResult("/summary", ruleText, "task: invalid result.research.v1 summary")
	}
	docStr, ok := body["document_md"].(string)
	if !ok || !validResearchDocumentMD(docStr) {
		return brokenResult("/document_md", ruleText, "task: invalid result.research.v1 document_md")
	}
	sources, ok := extractObjectSlice(body["sources"])
	if !ok {
		return brokenResult("/sources", "type", "task: invalid result.research.v1 sources")
	}
	for i, src := range sources {
		if len(src) != 3 {
			return brokenResult(itemPath("/sources", i), "required", "task: invalid result.research.v1 source object")
		}
		kindStr, ok1 := src["kind"].(string)
		refStr, ok2 := src["ref"].(string)
		noteStr, ok3 := src["note"].(string)
		if !ok1 || !ok2 || !ok3 ||
			!validResearchSourceKind(contract.ResultResearchSourcesElemKind(kindStr)) ||
			!validResearchSourceRef(refStr) || !validResearchSourceNote(noteStr) {
			return brokenResult(itemPath("/sources", i), ruleText, "task: invalid result.research.v1 source entry")
		}
	}
	findings, ok := extractObjectSlice(body["findings"])
	if !ok {
		return brokenResult("/findings", "type", "task: invalid result.research.v1 findings")
	}
	for i, f := range findings {
		if len(f) != 3 {
			return brokenResult(itemPath("/findings", i), "required", "task: invalid result.research.v1 finding object")
		}
		findingStr, ok1 := f["finding"].(string)
		evidenceStr, ok2 := f["evidence"].(string)
		confStr, ok3 := f["confidence"].(string)
		if !ok1 || !ok2 || !ok3 ||
			!validResearchFinding(findingStr) || !validResearchFindingEvidence(evidenceStr) ||
			!validResearchConfidence(contract.ResultResearchFindingsElemConfidence(confStr)) {
			return brokenResult(itemPath("/findings", i), ruleText, "task: invalid result.research.v1 finding entry")
		}
	}
	openQs, ok := extractStringSlice(body["open_questions"])
	if !ok {
		return brokenResult("/open_questions", "type", "task: invalid result.research.v1 open_questions")
	}
	for i, oq := range openQs {
		if !validResearchOpenQuestion(oq) {
			return brokenResult(itemPath("/open_questions", i), ruleText, "task: invalid result.research.v1 open_questions entry")
		}
	}
	qVal, hasQuestion := body["question"]
	if !hasQuestion {
		return brokenResult("", "required", "task: missing result.research.v1 question")
	}
	switch contract.ResultResearchStatus(statusStr) {
	case contract.ResultResearchStatusDone:
		if qVal != nil {
			return brokenResult("/question", ruleQuestion, "task: result.research.v1 question must be null when status=done")
		}
	case contract.ResultResearchStatusBlocked:
		qMap, ok := qVal.(map[string]any)
		if !ok || qMap == nil || len(qMap) != 3 {
			return brokenResult("/question", ruleQuestion, "task: result.research.v1 question required when status=blocked")
		}
		qText, ok := qMap["text"].(string)
		if !ok || !validResearchQuestionText(qText) {
			return brokenResult("/question/text", ruleText, "task: invalid result.research.v1 question.text")
		}
		defOpt, ok := qMap["default_option"].(string)
		if !ok || !validResearchQuestionDefaultOption(defOpt) {
			return brokenResult("/question/default_option", ruleText, "task: invalid result.research.v1 question.default_option")
		}
		opts, ok := extractObjectSlice(qMap["options"])
		if !ok || len(opts) == 0 {
			return brokenResult("/question/options", "minItems", "task: invalid result.research.v1 question.options")
		}
		optionIDs := make([]string, 0, len(opts))
		for i, om := range opts {
			if len(om) != 2 {
				return brokenResult(itemPath("/question/options", i), "required", "task: invalid result.research.v1 question option object")
			}
			id, ok1 := om["id"].(string)
			label, ok2 := om["label"].(string)
			if !ok1 || !ok2 || !validResearchQuestionOptionID(id) || !validResearchQuestionOptionLabel(label) {
				return brokenResult(itemPath("/question/options", i), ruleText, "task: invalid result.research.v1 question option")
			}
			optionIDs = append(optionIDs, id)
		}
		if !validResearchQuestionOptions(optionIDs, defOpt, allowFixedAutoDefault) {
			path, rule := "/question/default_option", "enum"
			for i, id := range optionIDs {
				if slices.Contains(optionIDs[:i], id) {
					path, rule = itemPath("/question/options", i)+"/id", "uniqueItems"
					break
				}
			}
			return brokenResult(path, rule, "task: invalid result.research.v1 question option relationships")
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
		if !ok || !validAgentText(refStr, false) || !runeLenInRange(refStr, 1, deliveryRefPathMaxRunes) {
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
