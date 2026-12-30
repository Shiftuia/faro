// Package ops implements Faro's pure switches, alerts, and scheduled maintenance aggregate.
package ops

import (
	"errors"
	"slices"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

const (
	canonicalUTCLayout = "2006-01-02T15:04:05.000000000Z"
	maxDurationStepS   = 1_000_000_000
	switchSlotsMax     = 64
	reasonMaxRunes     = 2000
	subjectMaxRunes    = 256
	detailMaxRunes     = 1200
)

var (
	systemActor   = contract.Actor{Kind: contract.ActorKindSystem, ID: "faro"}
	minContractTS = time.Date(1, time.January, 1, 0, 0, 0, 0, time.UTC)
	maxContractTS = time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC)
)

// Switch mirrors one row of the switches table.
type Switch struct {
	ID           contract.UUID
	Kind         contract.SwitchKind
	Subject      string // the account id or cli of account_off and cli_off; empty for the global kinds
	Value        *int
	SetSeq       contract.Seq
	CreatedAt    contract.Timestamp
	ExpiresAt    *contract.Timestamp
	SupersededAt *contract.Timestamp
}

// State is the ops aggregate: switch history rows and currently open alerts keyed by alert ID.
type State struct {
	Switches []Switch
	Alerts   map[contract.UUID]contract.EventPayloadAlertRaised
}

// Output is the complete deterministic result of Apply.
type Output struct {
	State    State
	Derived  []task.Derived
	Commands []task.Command
}

// Apply applies one ops-owned input event purely and deterministically.
// The writer supplies the matched outbox row's command payload on command.finished
// (*contract.CommandPayloadRunMaintenance or *contract.CommandPayloadSendNotification) and nil for unrelated inputs.
func Apply(
	s State,
	in task.Input,
	matched any,
	cfg contract.Config,
	ids task.IDSource,
) (Output, error) {
	inTS, err := validateApplyArgs(s, in, ids)
	if err != nil {
		return Output{}, err
	}
	in.Event.Ts = formatUTC(inTS)
	next := cloneState(s)

	switch in.Event.Kind {
	case contract.EventKindSwitchSet:
		p, ok := in.Payload.(contract.EventPayloadSwitchSet)
		if !ok {
			return Output{}, errors.New("ops: payload type mismatch for switch.set")
		}
		return applySwitchSet(next, in, inTS, p, cfg, ids)
	case contract.EventKindAlertRaised:
		p, ok := in.Payload.(contract.EventPayloadAlertRaised)
		if !ok {
			return Output{}, errors.New("ops: payload type mismatch for alert.raised")
		}
		return applyAlertRaised(next, in, p, ids)
	case contract.EventKindAlertCleared:
		p, ok := in.Payload.(contract.EventPayloadAlertCleared)
		if !ok {
			return Output{}, errors.New("ops: payload type mismatch for alert.cleared")
		}
		return applyAlertCleared(next, in, p, ids)
	case contract.EventKindCommandFinished:
		p, ok := in.Payload.(contract.EventPayloadCommandFinished)
		if !ok {
			return Output{}, errors.New("ops: payload type mismatch for command.finished")
		}
		return applyCommandFinished(next, in, inTS, p, matched, cfg, ids)
	case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindGateAnswered,
		contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet, contract.EventKindTaskArchived,
		contract.EventKindTaskClaimed, contract.EventKindStageRunAdmitted, contract.EventKindStageRunStarted,
		contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved, contract.EventKindConfigApplied,
		contract.EventKindStageRunUnitQuiesced, contract.EventKindStageRunBatched,
		contract.EventKindBrokerEventImported, contract.EventKindDigestComposed, contract.EventKindQuotaProbed, contract.EventKindTaskStateChanged, contract.EventKindStageRunCreated,
		contract.EventKindGateOpened, contract.EventKindGateClosed, contract.EventKindEventRejected:
		return Output{}, errors.New("ops: event kind " + string(in.Event.Kind) + " is not a core/ops input")
	default:
		return Output{}, errors.New("ops: unknown event kind " + string(in.Event.Kind))
	}
}

func applySwitchSet(s State, in task.Input, inTS time.Time, p contract.EventPayloadSwitchSet, cfg contract.Config, ids task.IDSource) (Output, error) {
	if !validSwitchKind(p.Kind) {
		return Output{}, errors.New("ops: unknown switch kind " + string(p.Kind))
	}
	if !validSwitchCause(p.Cause) {
		return Output{}, errors.New("ops: unknown switch cause " + string(p.Cause))
	}
	expiresAt, rejectDetail := validateSwitchPayload(p)
	if rejectDetail == "" && !knownSwitchSubject(p, cfg) {
		rejectDetail = "unknown switch subject"
	}
	if rejectDetail != "" {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, rejectDetail), nil
	}
	for _, sw := range s.Switches {
		if sw.ID == p.SwitchID {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "duplicate switch id"), nil
		}
	}

	subject := subjectOf(p.Subject)
	activeIdx := findActiveSwitchIndex(s.Switches, p.Kind, subject)
	if p.Cause == contract.EventPayloadSwitchSetCauseExpired {
		reason, detail, err := checkSwitchExpiry(s.Switches, activeIdx, in, inTS, p)
		if err != nil {
			return Output{}, err
		}
		if reason != "" {
			return reject(s, in, ids, reason, detail), nil
		}
	}

	if activeIdx >= 0 {
		activeCreatedTS, err := parseUTC(s.Switches[activeIdx].CreatedAt)
		if err != nil {
			return Output{}, err
		}
		if inTS.Before(activeCreatedTS) {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "switch replacement predates active switch creation"), nil
		}
		s.Switches[activeIdx].SupersededAt = ptr(in.Event.Ts)
	}
	s.Switches = append(s.Switches, Switch{
		ID:        p.SwitchID,
		Kind:      p.Kind,
		Subject:   subject,
		Value:     copyPtr(p.Value),
		SetSeq:    in.Event.Seq,
		CreatedAt: in.Event.Ts,
		ExpiresAt: expiresAt,
	})
	return Output{State: s}, nil
}

// knownSwitchSubject checks that an operator turning an account or cli off names one the config has;
// switching back on and expiries never need the subject to exist, so a removed account can be cleared.
func knownSwitchSubject(p contract.EventPayloadSwitchSet, cfg contract.Config) bool {
	if p.Cause != contract.EventPayloadSwitchSetCauseOperator || p.Value == nil || *p.Value != 1 {
		return true
	}
	subject := subjectOf(p.Subject)
	switch p.Kind {
	case contract.SwitchKindAccountOff:
		return slices.ContainsFunc(cfg.Routing.Accounts, func(a contract.Account) bool { return string(a.ID) == subject })
	case contract.SwitchKindCLIOff:
		return slices.ContainsFunc(cfg.Routing.Accounts, func(a contract.Account) bool { return string(a.CLI) == subject })
	case contract.SwitchKindPause, contract.SwitchKindAgentSlots:
		return true
	default:
		return false
	}
}

func validateSwitchPayload(p contract.EventPayloadSwitchSet) (*contract.Timestamp, string) {
	if p.SwitchID == "" {
		return nil, "missing switch_id"
	}
	if !ValidSwitch(p.Kind, subjectOf(p.Subject), p.Value) {
		return nil, "switch value or subject out of range"
	}
	if !validText(string(p.Reason), true, 1, reasonMaxRunes) {
		return nil, "invalid switch reason"
	}
	switch p.Cause {
	case contract.EventPayloadSwitchSetCauseOperator:
		if p.ExpiresSetSeq != nil {
			return nil, "operator switch.set forbids expires_set_seq"
		}
	case contract.EventPayloadSwitchSetCauseExpired:
		if p.ExpiresSetSeq == nil || *p.ExpiresSetSeq < 1 {
			return nil, "expired switch.set requires expires_set_seq"
		}
	}
	if p.ExpiresAt != nil {
		expTS, err := parseUTC(*p.ExpiresAt)
		if err != nil {
			return nil, "invalid expires_at timestamp"
		}
		c := formatUTC(expTS)
		return &c, ""
	}
	return nil, ""
}

func checkSwitchExpiry(
	switches []Switch,
	activeIdx int,
	in task.Input,
	inTS time.Time,
	p contract.EventPayloadSwitchSet,
) (contract.RejectReason, string, error) {
	if in.Event.Actor.Kind != contract.ActorKindSystem {
		return contract.RejectReasonNotAllowedActor, "switch expiry requires system actor", nil
	}
	if activeIdx < 0 {
		return contract.RejectReasonInvalidTransition, "no active switch to expire", nil
	}
	active := switches[activeIdx]
	if active.SetSeq != *p.ExpiresSetSeq {
		return contract.RejectReasonInvalidTransition, "stale expires_set_seq", nil
	}
	if active.ExpiresAt == nil {
		return contract.RejectReasonInvalidTransition, "active switch has no expires_at", nil
	}
	expTS, err := parseUTC(*active.ExpiresAt)
	if err != nil {
		return "", "", err
	}
	if inTS.Before(expTS) {
		return contract.RejectReasonInvalidTransition, "switch expiry is not yet due", nil
	}
	if p.ExpiresAt != nil || !isSwitchDefault(p.Kind, p.Value) {
		return contract.RejectReasonInvalidTransition, "switch expiry must restore default without expiry", nil
	}
	return "", "", nil
}

func applyAlertRaised(s State, in task.Input, p contract.EventPayloadAlertRaised, ids task.IDSource) (Output, error) {
	if !validAlertKind(p.Kind) {
		return Output{}, errors.New("ops: unknown alert kind " + string(p.Kind))
	}
	if !validAlertSeverity(p.Severity) {
		return Output{}, errors.New("ops: unknown alert severity " + string(p.Severity))
	}
	if p.AlertID == "" {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "missing alert_id"), nil
	}
	if !validText(p.Subject, false, 1, subjectMaxRunes) {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "invalid alert subject"), nil
	}
	if p.Detail != nil && !validText(*p.Detail, false, 1, detailMaxRunes) {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "invalid alert detail"), nil
	}
	if _, exists := s.Alerts[p.AlertID]; exists {
		return reject(s, in, ids, contract.RejectReasonInvalidTransition, "alert id already open"), nil
	}
	for _, existing := range s.Alerts {
		if existing.Kind == p.Kind && existing.Subject == p.Subject {
			return reject(s, in, ids, contract.RejectReasonInvalidTransition, "alert already open for kind and subject"), nil
		}
	}
	if s.Alerts == nil {
		s.Alerts = make(map[contract.UUID]contract.EventPayloadAlertRaised, 1)
	}
	s.Alerts[p.AlertID] = p
	return Output{State: s}, nil
}

func applyAlertCleared(s State, in task.Input, p contract.EventPayloadAlertCleared, ids task.IDSource) (Output, error) {
	if p.AlertID == "" {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "missing alert_id"), nil
	}
	if _, exists := s.Alerts[p.AlertID]; !exists {
		return reject(s, in, ids, contract.RejectReasonUnknownEntity, "unknown or already cleared alert"), nil
	}
	delete(s.Alerts, p.AlertID)
	return Output{State: s}, nil
}

func applyCommandFinished(
	s State,
	in task.Input,
	inTS time.Time,
	p contract.EventPayloadCommandFinished,
	matched any,
	cfg contract.Config,
	ids task.IDSource,
) (Output, error) {
	if p.Error != nil && !validCommandErrorCode(p.Error.Code) {
		return Output{}, errors.New("ops: unknown command error code " + string(p.Error.Code))
	}
	if p.Ok && (p.Result == nil || p.Error != nil) {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "ok=true requires result and null error"), nil
	}
	if !p.Ok && p.Error == nil {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "ok=false requires a non-null error"), nil
	}
	// A failed run_maintenance may still carry the result its Runner built before
	// the path that stopped it; a failed send carries none.
	if !p.Ok && p.Result != nil && p.Kind != contract.EventPayloadCommandFinishedKindRunMaintenance {
		return reject(s, in, ids, contract.RejectReasonSchemaInvalid, "ok=false requires null result outside run_maintenance"), nil
	}
	switch p.Kind {
	case contract.EventPayloadCommandFinishedKindSendNotification:
		m, ok := matched.(*contract.CommandPayloadSendNotification)
		if !ok || m == nil {
			return Output{}, errors.New("ops: missing matched send_notification payload for command.finished")
		}
		return finishNotification(s, in, inTS, p, *m, cfg, ids)
	case contract.EventPayloadCommandFinishedKindRunMaintenance:
		m, ok := matched.(*contract.CommandPayloadRunMaintenance)
		if !ok || m == nil {
			return Output{}, errors.New("ops: missing matched maintenance payload for run_maintenance")
		}
		return finishMaintenance(s, *m)
	default:
		return Output{}, errors.New("ops: unknown command.finished kind " + string(p.Kind))
	}
}

// finishNotification queues the same notification again at the backoff step of
// its failure count, the last step repeating, unless the send succeeded or the
// adapter refused the message itself (no amount of retrying changes a refusal).
func finishNotification(
	s State,
	in task.Input,
	inTS time.Time,
	p contract.EventPayloadCommandFinished,
	matched contract.CommandPayloadSendNotification,
	cfg contract.Config,
	ids task.IDSource,
) (Output, error) {
	if p.Ok || p.Error.Code == contract.EventPayloadCommandFinishedErrorCodeRejected {
		return Output{State: s}, nil
	}
	steps := cfg.Retry.TransientBackoffS
	if len(steps) == 0 {
		return Output{}, errors.New("ops: retry.transient_backoff_s must not be empty")
	}
	step := steps[min(matched.FailedSends, len(steps)-1)]
	notBefore, err := addSecondsChecked(inTS, step)
	if err != nil {
		return Output{}, err
	}
	retry := matched
	retry.FailedSends++
	cmd := task.Command{
		Record: contract.CommandRecord{
			Schema:        "faro.command.v1",
			ID:            ids.Next(),
			Seq:           0,
			Kind:          contract.CommandKindSendNotification,
			CreatedAt:     in.Event.Ts,
			NotBefore:     &notBefore,
			TaskID:        copyPtr(in.Event.TaskID),
			CausedByEvent: in.Event.ID,
		},
		Payload: retry,
	}
	return Output{State: s, Commands: []task.Command{cmd}}, nil
}

// finishMaintenance schedules no successor: maintenance runs only on an
// operator-owned timer outside Faro.
func finishMaintenance(
	s State,
	matched contract.CommandPayloadRunMaintenance,
) (Output, error) {
	switch matched.Kind {
	case contract.MaintenanceKindGC, contract.MaintenanceKindBackup, contract.MaintenanceKindMigrateTranscripts,
		contract.MaintenanceKindNormalizeTranscripts:
	default:
		return Output{}, errors.New("ops: unknown maintenance kind " + string(matched.Kind))
	}
	switch matched.Trigger {
	case contract.CommandPayloadRunMaintenanceTriggerOperator:
	default:
		return Output{}, errors.New("ops: unknown maintenance trigger " + string(matched.Trigger))
	}
	return Output{State: s}, nil
}

func reject(s State, in task.Input, ids task.IDSource, reason contract.RejectReason, detail string) Output {
	ev := task.Derived{
		Event: contract.EventRecord{
			Schema:        "faro.event.v1",
			ID:            ids.Next(),
			Seq:           0,
			Ts:            in.Event.Ts,
			Kind:          contract.EventKindEventRejected,
			TaskID:        copyPtr(in.Event.TaskID),
			StageRunID:    copyPtr(in.Event.StageRunID),
			Actor:         systemActor,
			CausationID:   ptr(in.Event.ID),
			CausationKind: ptr(contract.EventRecordCausationKindEvent),
		},
		Payload: contract.EventPayloadEventRejected{
			RejectedKind: string(in.Event.Kind),
			ReasonCode:   reason,
			Detail:       ptr(contract.Label(detail)),
		},
	}
	return Output{State: s, Derived: []task.Derived{ev}}
}

func cloneState(s State) State {
	var out State
	if s.Switches != nil {
		out.Switches = make([]Switch, len(s.Switches))
		for i, sw := range s.Switches {
			out.Switches[i] = Switch{
				ID:           sw.ID,
				Kind:         sw.Kind,
				Subject:      sw.Subject,
				Value:        copyPtr(sw.Value),
				SetSeq:       sw.SetSeq,
				CreatedAt:    sw.CreatedAt,
				ExpiresAt:    copyPtr(sw.ExpiresAt),
				SupersededAt: copyPtr(sw.SupersededAt),
			}
		}
	}
	if s.Alerts != nil {
		out.Alerts = make(map[contract.UUID]contract.EventPayloadAlertRaised, len(s.Alerts))
		for k, v := range s.Alerts {
			out.Alerts[k] = v
		}
	}
	return out
}

func findActiveSwitchIndex(switches []Switch, kind contract.SwitchKind, subject string) int {
	for i, sw := range switches {
		if sw.Kind == kind && sw.Subject == subject && sw.SupersededAt == nil {
			return i
		}
	}
	return -1
}

func isSwitchDefault(kind contract.SwitchKind, value *int) bool {
	switch kind {
	case contract.SwitchKindPause:
		return value != nil && *value == 0
	case contract.SwitchKindAgentSlots:
		return value == nil
	case contract.SwitchKindAccountOff, contract.SwitchKindCLIOff:
		return value != nil && *value == 0
	default:
		return false
	}
}

func subjectOf(p *contract.Key) string {
	if p == nil {
		return ""
	}
	return string(*p)
}

func ptr[T any](v T) *T { return &v }

func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
