// Package notify builds pure notification outbox commands from committed events.
package notify

import (
	"slices"

	"github.com/Shiftuia/faro/contract"
)

// Sink is one notification destination and the templates it takes; a nil
// Templates takes every template. Kind alone picks the Notifier that sends
// a built command and every retry of it.
//
// AlertKinds, when not nil, narrows the alert template to those alert kinds;
// GateKinds likewise narrows gate_opened to those gate kinds.
type Sink struct {
	Kind       contract.NotificationSink
	Target     string
	Templates  []contract.NotificationTemplate
	AlertKinds []contract.AlertKind
	GateKinds  []contract.GateKind
}

// Takes reports whether the sink takes a notification of template; for an
// opened gate, of the gate's kind, and for an alert, of the alert's kind.
func (s Sink) Takes(template contract.NotificationTemplate, gate contract.GateKind, alert contract.AlertKind) bool {
	if s.Templates != nil && !slices.Contains(s.Templates, template) {
		return false
	}
	if template == contract.NotificationTemplateGateOpened && s.GateKinds != nil && !slices.Contains(s.GateKinds, gate) {
		return false
	}
	return template != contract.NotificationTemplateAlert || s.AlertKinds == nil || slices.Contains(s.AlertKinds, alert)
}

// Routes is what For needs beyond the input and its derived events: the
// configured sinks, in order, whether the input's task notifies on its
// end, and whether the input is the switch.set that started or ended a halt
// (the event alone does not say what it replaced, so a repeated halt on is no start).
type Routes struct {
	Sinks       []Sink
	NotifyOnEnd bool
	HaltStarted bool
	HaltEnded   bool
	// AlertKind is the kind of the alert an alert.raised or alert.cleared input raises or clears: a clear
	// carries only the alert's id, so the writer, which reads the row, names it.
	AlertKind contract.AlertKind
}

// Sinks lists the chat sink, when notify.target is set, then the agent sink
// with its own template filter; with neither set, no sink. The chat takes only
// an opened action gate (the owner's own task), the daily digest and the start
// and clear of no_runnable_account; the agent sink alone gets every event.
func Sinks(n contract.ConfigNotify) []Sink {
	var sinks []Sink
	if n.Target != nil {
		sinks = append(sinks, Sink{
			Kind: contract.NotificationSinkChat, Target: *n.Target,
			Templates: []contract.NotificationTemplate{
				contract.NotificationTemplateGateOpened, contract.NotificationTemplateAlert, contract.NotificationTemplateDigest,
			},
			AlertKinds: []contract.AlertKind{contract.AlertKindNoRunnableAccount},
			GateKinds:  []contract.GateKind{contract.GateKindAction},
		})
	}
	if n.Agent != nil {
		sinks = append(sinks, Sink{Kind: contract.NotificationSinkAgent, Target: n.Agent.Target, Templates: n.Agent.Templates})
	}
	return sinks
}

// For returns the send_notification commands triggered by an accepted input
// event and its derived events, one per sink whose templates take it. No
// sink disables notifications. Rejected inputs emit none.
func For(
	in contract.EventRecord,
	derived []contract.EventRecord,
	r Routes,
	nextID func() contract.UUID,
) []contract.CommandRecord {
	if len(r.Sinks) == 0 || nextID == nil {
		return nil
	}
	for _, ev := range derived {
		if ev.Kind == contract.EventKindEventRejected {
			return nil
		}
	}

	var cmds []contract.CommandRecord
	switch in.Kind {
	case contract.EventKindAlertRaised, contract.EventKindAlertCleared:
		sinks := slices.DeleteFunc(slices.Clone(r.Sinks), func(s Sink) bool {
			return !s.Takes(contract.NotificationTemplateAlert, "", r.AlertKind)
		})
		cmds = append(cmds, buildCommands(in, in.ID, copyPtr(in.TaskID), contract.NotificationTemplateAlert, sinks, nextID)...)
	case contract.EventKindDigestComposed:
		// The digest is the chat's alone: the agent sink has its own events and no use for the day's text.
		chat := slices.DeleteFunc(slices.Clone(r.Sinks), func(s Sink) bool { return s.Kind != contract.NotificationSinkChat })
		cmds = append(cmds, buildCommands(in, in.ID, nil, contract.NotificationTemplateDigest, chat, nextID)...)
	case contract.EventKindBrokerEventImported:
		cmds = append(cmds, buildCommands(in, in.ID, copyPtr(in.TaskID), contract.NotificationTemplateBrokerEvent, r.Sinks, nextID)...)
	case contract.EventKindSwitchSet:
		switch {
		case isExpiredSwitch(in.Payload):
			cmds = append(cmds, buildCommands(in, in.ID, nil, contract.NotificationTemplateSwitchExpired, r.Sinks, nextID)...)
		case r.HaltStarted || r.HaltEnded:
			cmds = append(cmds, buildCommands(in, in.ID, nil, contract.NotificationTemplateHalt, r.Sinks, nextID)...)
		}
	case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindGateAnswered,
		contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet, contract.EventKindTaskArchived,
		contract.EventKindTaskClaimed, contract.EventKindStageRunAdmitted, contract.EventKindStageRunStarted,
		contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved, contract.EventKindCommandFinished,
		contract.EventKindStageRunBatched,
		contract.EventKindStageRunUnitQuiesced, contract.EventKindConfigApplied, contract.EventKindQuotaProbed, contract.EventKindTaskStateChanged, contract.EventKindStageRunCreated,
		contract.EventKindGateOpened, contract.EventKindGateClosed, contract.EventKindEventRejected:
	}

	for _, ev := range derived {
		switch ev.Kind {
		case contract.EventKindGateOpened:
			kind, _ := ev.Payload["kind"].(string)
			sinks := slices.DeleteFunc(slices.Clone(r.Sinks), func(s Sink) bool {
				return !s.Takes(contract.NotificationTemplateGateOpened, contract.GateKind(kind), "")
			})
			cmds = append(cmds, buildCommands(in, ev.ID, copyPtr(ev.TaskID), contract.NotificationTemplateGateOpened, sinks, nextID)...)
		case contract.EventKindTaskStateChanged:
			if r.NotifyOnEnd && isTaskEnd(ev.Payload) {
				cmds = append(cmds, buildCommands(in, ev.ID, copyPtr(ev.TaskID), contract.NotificationTemplateTaskEnded, r.Sinks, nextID)...)
			}
		case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindGateAnswered,
			contract.EventKindTaskReleased, contract.EventKindTaskLabelled, contract.EventKindTaskPrioritySet, contract.EventKindTaskArchived,
			contract.EventKindSwitchSet, contract.EventKindTaskClaimed, contract.EventKindStageRunAdmitted,
			contract.EventKindStageRunStarted, contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved,
			contract.EventKindStageRunUnitQuiesced, contract.EventKindStageRunBatched,
			contract.EventKindCommandFinished, contract.EventKindConfigApplied, contract.EventKindAlertRaised,
			contract.EventKindAlertCleared, contract.EventKindBrokerEventImported, contract.EventKindDigestComposed, contract.EventKindQuotaProbed,
			contract.EventKindStageRunCreated, contract.EventKindGateClosed, contract.EventKindEventRejected:
		}
	}
	return cmds
}

func isExpiredSwitch(payload contract.EventRecordPayload) bool {
	if payload == nil {
		return false
	}
	cause, ok := payload["cause"].(string)
	return ok && cause == string(contract.EventPayloadSwitchSetCauseExpired)
}

// isTaskEnd reports whether a task.state_changed event's payload moved the
// task to one of its only two terminal states.
func isTaskEnd(payload contract.EventRecordPayload) bool {
	if payload == nil {
		return false
	}
	to, ok := payload["to"].(string)
	return ok && (to == string(contract.TaskStateDone) || to == string(contract.TaskStateCancelled))
}

// buildCommands returns one command per sink whose templates take template,
// each with its own command and notification id drawn from the shared
// cursor, in sink order.
func buildCommands(
	in contract.EventRecord,
	aboutEventID contract.UUID,
	taskID *contract.UUID,
	template contract.NotificationTemplate,
	sinks []Sink,
	nextID func() contract.UUID,
) []contract.CommandRecord {
	var cmds []contract.CommandRecord
	for _, sink := range sinks {
		if sink.Templates != nil && !slices.Contains(sink.Templates, template) {
			continue
		}
		cmds = append(cmds, buildCommand(in, aboutEventID, taskID, template, sink, nextID))
	}
	return cmds
}

func buildCommand(
	in contract.EventRecord,
	aboutEventID contract.UUID,
	taskID *contract.UUID,
	template contract.NotificationTemplate,
	sink Sink,
	nextID func() contract.UUID,
) contract.CommandRecord {
	cmdID := nextID()
	notifID := nextID()
	return contract.CommandRecord{
		Schema:        "faro.command.v1",
		ID:            cmdID,
		Seq:           0,
		Kind:          contract.CommandKindSendNotification,
		CreatedAt:     in.Ts,
		NotBefore:     nil,
		TaskID:        taskID,
		StageRunID:    nil,
		CausedByEvent: in.ID,
		Payload: contract.CommandRecordPayload{
			"notification_id": string(notifID),
			"target":          sink.Target,
			"sink":            string(sink.Kind),
			"template":        string(template),
			"about_event_id":  string(aboutEventID),
		},
	}
}

func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
