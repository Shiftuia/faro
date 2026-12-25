package task

import (
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

const (
	outcomeDeliveryRefMaxRunes = 512
	deliveryRefPathMaxRunes    = outcomeDeliveryRefMaxRunes - 1 - 40 // path + "@" + 40-char git_sha <= 512
)

// needsGraph is false for the inputs that never read the stage graph, so a task whose old pin no longer builds one
// can still be labelled, prioritised, cancelled before it starts and archived. A release of a backlog task enters its
// entry stage on the graph of the pin it takes; any other release only reports why it is refused.
func needsGraph(s State, kind contract.EventKind) bool {
	if kind == contract.EventKindTaskCancelled {
		return len(s.Runs) > 0
	}
	if kind == contract.EventKindTaskReleased {
		return s.Task != nil && s.Task.Record.State == contract.TaskStateBacklog
	}
	return !slices.Contains(backlogInputs, kind)
}

// backlogInputs are the inputs applyBacklogInput takes.
var backlogInputs = []contract.EventKind{
	contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet,
	contract.EventKindTaskArchived,
}

func validateState(s State, env Env) error {
	if s.Task != nil {
		if err := validateTaskRecord(s.Task.Record); err != nil {
			return err
		}
	}
	expectedAttempt := make(map[contract.Key]int)
	for _, r := range s.Runs {
		wantAttempt := expectedAttempt[r.Record.Stage] + 1
		if r.Record.Attempt != wantAttempt {
			return errors.New("task: corrupted attempt sequence for stage " + string(r.Record.Stage))
		}
		expectedAttempt[r.Record.Stage] = wantAttempt
		if err := validateStageRunRecord(r.Record, env.Graph); err != nil {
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
	for _, label := range rec.Labels {
		if !validKey(string(label)) {
			return errors.New("task: invalid task label")
		}
	}
	if rec.ArchivedAt != nil {
		if _, err := parseUTC(*rec.ArchivedAt); err != nil {
			return err
		}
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
	if err := validateTaskSpecEnums(spec); err != nil {
		return err
	}
	if spec.Model != nil {
		return validateModelRequest(*spec.Model)
	}
	return nil
}

// ValidNotifyRef is the one rule of a notify_ref, on a spec and on the events filter: 1 to 256 printable characters.
// Faro reads no meaning into it.
func ValidNotifyRef(ref contract.NotifyRef) bool {
	return validAgentText(string(ref), false) && runeLenInRange(string(ref), 1, 256)
}

func validateTaskSpecEnums(spec contract.TaskSpec) error {
	if !validTier(spec.Tier) {
		return errors.New("task: unknown tier " + string(spec.Tier))
	}
	if !validPriorityClass(spec.PriorityClass) {
		return errors.New("task: unknown priority_class " + string(spec.PriorityClass))
	}
	for _, label := range spec.Labels {
		if !validKey(string(label)) {
			return errors.New("task: invalid task label " + string(label))
		}
	}
	if spec.NotifyRef != nil && !ValidNotifyRef(*spec.NotifyRef) {
		return errors.New("task: invalid notify_ref")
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

func validateStageRunRecord(rec contract.StageRunRecord, g *graph.Graph) error {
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
		// An agent result's fields are the worker's to check, once; core re-checks only the
		// envelope it reads, below. A deliver run's result is faro's own and stays fully checked
		// here by its stage kind, never by its schema id, so a stored delivery.v1 record (X-57)
		// validates exactly as a delivery.v2 one does.
		if rec.Kind == contract.StageKindDeliver {
			if err := validateDeliveryResultBody(map[string]any(*rec.Result)); err != nil {
				return err
			}
		}
		if rec.RoutingKey != nil {
			statusStr, ok := (*rec.Result)["status"].(string)
			if !ok || statusStr != string(*rec.RoutingKey) {
				return errors.New("task: stored result status does not match routing_key")
			}
			// Only an agent's own result carries the envelope question: faro's protected-edit result goes to a
			// decision gate with a question core builds.
			if rec.Kind == contract.StageKindExecute && *rec.ResultSchema != contract.OutputContractFaroResultProtectedEditV1 && g != nil {
				if to, ok := g.Next(rec.Stage, *rec.RoutingKey); ok {
					body := contract.EventPayloadStageRunEndedResultBody(*rec.Result)
					if !validEnvelopeQuestion(body, to.Gate, g.DecisionAutoDefault()) {
						return errors.New("task: stored result question does not fit its edge")
					}
				}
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
	if g.Context.DeliveryRejection != nil && !validKey(string(*g.Context.DeliveryRejection)) {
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
	case contract.TaskStateDone, contract.TaskStateCancelled:
		return true
	case contract.TaskStateBacklog, contract.TaskStateQueued, contract.TaskStateRunning, contract.TaskStateBlocked:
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
	case contract.TaskStateBacklog, contract.TaskStateQueued, contract.TaskStateRunning, contract.TaskStateBlocked,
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

// validOutcomeCode enforces common.v1 $defs/outcome_code: open, the key rule
// applies. Whether c is actually registered is the store's job (INV-23).
func validOutcomeCode(c contract.OutcomeCode) bool {
	return validKey(string(c))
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
	case contract.StageKindExecute, contract.StageKindDeliver, contract.StageKindCheck, contract.StageKindIntegrate:
		return true
	case contract.StageKindHuman:
		return false // a human stage has no run
	default:
		return false
	}
}

func validStopCause(c contract.StopCause) bool {
	switch c {
	case contract.StopCauseCancel, contract.StopCauseCapacityLost, contract.StopCauseHalted, contract.StopCauseNotPlaced:
		return true
	default:
		return false
	}
}

// validCLI enforces common.v1 $defs/cli: open, the key rule applies. Whether c
// has a runner is config's job.
func validCLI(c contract.CLI) bool {
	return validKey(string(c))
}

// validEffort enforces common.v1 $defs/effort: open, the key rule applies.
// Whether e is one this build knows is config's job.
func validEffort(e contract.Effort) bool {
	return validKey(string(e))
}

func validRouteSource(s contract.RouteSource) bool {
	switch s {
	case contract.RouteSourceRoleDefault, contract.RouteSourceRoutingTable, contract.RouteSourceResume:
		return true
	default:
		return false
	}
}

// validOutputContract enforces common.v1 $defs/output_contract: open, the key
// rule applies. Whether c is a registered result schema id is the store's job.
func validOutputContract(c contract.OutputContract) bool {
	return validKey(string(c))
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
	case contract.GateKindDecision, contract.GateKindFailure, contract.GateKindAction:
		return true
	default:
		return false
	}
}

func validGateEffect(e contract.GateEffect) bool {
	switch e {
	case contract.GateEffectResume, contract.GateEffectCancel, contract.GateEffectRebaseResume, contract.GateEffectEdgeResume,
		contract.GateEffectAdvance, contract.GateEffectNote:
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
	case contract.ContextSourceAgentBlocked, contract.ContextSourceRetryLadder, contract.ContextSourceDeliver,
		contract.ContextSourceCheck, contract.ContextSourceEdgeBound, contract.ContextSourceProtectedEdit,
		contract.ContextSourceProtectedPartial, contract.ContextSourceHumanStage:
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

// validFailureClass enforces common.v1 $defs/failure_class: open, the key
// rule applies. Whether c is registered is the store's job.
func validFailureClass(c contract.FailureClass) bool {
	return validKey(string(c))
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

// validStageOutcome enforces common.v1 $defs/stage_outcome: open, the key
// rule applies. Whether o is a routing key registered for its result schema
// is the store's job.
func validStageOutcome(o contract.StageOutcome) bool {
	return validKey(string(o))
}

func validDeliveryStatus(s contract.DeliveryStatus) bool {
	switch s {
	case contract.DeliveryStatusDelivered, contract.DeliveryStatusRejected:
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
	// 32 bytes is the column limit.
	return amount == nil || (len(*amount) <= 32 && validNonNegativeDecimal(*amount))
}

// sanitizeTerminalMetadata validates invocation rows and transcript independently so a malformed
// component never destroys an independently valid one. Valid unambiguous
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

// validateDeliveryResultBody is core's delivery.v2 envelope check (X-55): target is a non-empty
// key, status is open, and the status decides what else must be present: ref and commit on
// delivered, a rejection under the key rule on rejected. detail, recovered and anything else a
// stored delivery.v1 record still carries (its own blob, front_matter_errors) are the adapter's
// words and are never read here, so a v1 record validates exactly as a v2 one does (X-57).
func validateDeliveryResultBody(body map[string]any) error {
	targetStr, ok := body["target"].(string)
	if !ok || targetStr == "" {
		return errors.New("task: invalid delivery target")
	}
	statusStr, ok := body["status"].(string)
	if !ok || !validDeliveryStatus(contract.DeliveryStatus(statusStr)) {
		return errors.New("task: invalid delivery status")
	}
	switch contract.DeliveryStatus(statusStr) {
	case contract.DeliveryStatusDelivered:
		refStr, ok := body["ref"].(string)
		if !ok || !validAgentText(refStr, false) || !runeLenInRange(refStr, 1, deliveryRefPathMaxRunes) {
			return errors.New("task: invalid delivery ref")
		}
		commitStr, ok := body["commit"].(string)
		if !ok || !isLowerHexString(commitStr, 40) {
			return errors.New("task: invalid delivery commit")
		}
	case contract.DeliveryStatusRejected:
		rejStr, ok := body["rejection"].(string)
		if !ok || !validKey(rejStr) {
			return errors.New("task: invalid delivery rejection")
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
