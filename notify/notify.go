// Package notify builds pure notification outbox commands from committed events.
package notify

import "github.com/Shiftuia/faro/contract"

// For returns the send_notification commands triggered by an accepted input event and its derived events.
// An empty target disables notifications. Rejected inputs emit no notifications.
func For(
	in contract.EventRecord,
	derived []contract.EventRecord,
	target string,
	nextID func() contract.UUID,
) []contract.CommandRecord {
	if target == "" || nextID == nil {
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
		cmds = append(cmds, buildCommand(in, in.ID, copyPtr(in.TaskID), contract.NotificationTemplateAlert, target, nextID))
	case contract.EventKindBrokerEventImported:
		cmds = append(cmds, buildCommand(in, in.ID, copyPtr(in.TaskID), contract.NotificationTemplateBrokerEvent, target, nextID))
	case contract.EventKindSwitchSet:
		if isExpiredSwitch(in.Payload) {
			cmds = append(cmds, buildCommand(in, in.ID, nil, contract.NotificationTemplateSwitchExpired, target, nextID))
		}
	case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindGateAnswered,
		contract.EventKindTaskClaimed, contract.EventKindStageRunAdmitted, contract.EventKindStageRunStarted,
		contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved, contract.EventKindCommandFinished,
		contract.EventKindStageRunUnitQuiesced, contract.EventKindConfigApplied, contract.EventKindTaskStateChanged, contract.EventKindStageRunCreated,
		contract.EventKindGateOpened, contract.EventKindGateClosed, contract.EventKindEventRejected:
	}

	for _, ev := range derived {
		switch ev.Kind {
		case contract.EventKindGateOpened:
			cmds = append(cmds, buildCommand(in, ev.ID, copyPtr(ev.TaskID), contract.NotificationTemplateGateOpened, target, nextID))
		case contract.EventKindTaskSubmitted, contract.EventKindTaskCancelled, contract.EventKindGateAnswered,
			contract.EventKindSwitchSet, contract.EventKindTaskClaimed, contract.EventKindStageRunAdmitted,
			contract.EventKindStageRunStarted, contract.EventKindStageRunEnded, contract.EventKindStageRunCapacityObserved,
			contract.EventKindStageRunUnitQuiesced,
			contract.EventKindCommandFinished, contract.EventKindConfigApplied, contract.EventKindAlertRaised,
			contract.EventKindAlertCleared, contract.EventKindBrokerEventImported, contract.EventKindTaskStateChanged,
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

func buildCommand(
	in contract.EventRecord,
	aboutEventID contract.UUID,
	taskID *contract.UUID,
	template contract.NotificationTemplate,
	target string,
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
			"adapter":         string(contract.CommandPayloadSendNotificationAdapterDiscord),
			"target":          target,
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
